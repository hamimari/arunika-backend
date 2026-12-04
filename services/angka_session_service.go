package services

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"sort"
	"time"

	"arunika_backend/angkagen"
	"arunika_backend/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// angkaSessionTTL is how long an untouched session can still be resumed.
const angkaSessionTTL = 7 * 24 * time.Hour

// maxAngkaAnswer bounds a typed answer (two digits on the number pad).
const maxAngkaAnswer = 99

// AngkaSessionView is a started or resumed session with everything the app
// needs to regenerate and play it, pinned to the version it started on.
// Objects holds the counted and the distractor objects.
type AngkaSessionView struct {
	ID            uuid.UUID                `json:"session_id"`
	LevelID       uuid.UUID                `json:"level_id"`
	LevelVersion  int                      `json:"level_version"`
	Seed          uint32                   `json:"seed"`
	Status        string                   `json:"status"`
	ObjectIDs     []uuid.UUID              `json:"object_ids"`
	DistractorIDs []uuid.UUID              `json:"distractor_ids"`
	WeakCounts    []int                    `json:"weak_counts"`
	Answers       []models.AngkaAnswer     `json:"answers"`
	Content       models.AngkaLevelContent `json:"content"`
	Objects       []AngkaObjectView        `json:"objects"`
	CountAudio    map[string]string        `json:"count_audio"`
}

func sessionAnswers(s *models.AngkaSession) []models.AngkaAnswer {
	out := []models.AngkaAnswer{}
	_ = json.Unmarshal(s.Answers, &out)
	return out
}

func jsonIDs(raw models.JSONB) []uuid.UUID {
	out := []uuid.UUID{}
	_ = json.Unmarshal(raw, &out)
	return out
}

// sessionInput is the snapshot a session's questions are generated from.
func sessionInput(s *models.AngkaSession) genInput {
	weak := []int{}
	_ = json.Unmarshal(s.WeakCounts, &weak)
	return genInput{
		objectIDs:     jsonIDs(s.ObjectIDs),
		distractorIDs: jsonIDs(s.DistractorIDs),
		weak:          weak,
		seed:          uint32(s.Seed),
	}
}

func randomSeed() (uint32, error) {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return 0, err
	}
	return binary.BigEndian.Uint32(b[:]), nil
}

// abandonStale marks a child's sessions untouched for angkaSessionTTL as
// abandoned and drops them as current (no cron: done when read).
func abandonStale(tx *gorm.DB, childID uuid.UUID) error {
	cutoff := time.Now().Add(-angkaSessionTTL)
	var stale []uuid.UUID
	if err := tx.Model(&models.AngkaSession{}).
		Where("child_id = ? AND status = ? AND updated_at < ?", childID, models.AngkaSessionInProgress, cutoff).
		Pluck("id", &stale).Error; err != nil {
		return err
	}
	if len(stale) == 0 {
		return nil
	}
	if err := tx.Model(&models.AngkaSession{}).Where("id IN ?", stale).
		Update("status", models.AngkaSessionAbandoned).Error; err != nil {
		return err
	}
	return tx.Model(&models.AngkaLevelProgress{}).Where("current_session_id IN ?", stale).
		Update("current_session_id", nil).Error
}

// loadSession loads the child's session (optionally FOR UPDATE) with the
// content and number of the version it is pinned to.
func loadSession(tx *gorm.DB, childID, id uuid.UUID, lock bool) (*models.AngkaSession, models.AngkaLevelContent, int, error) {
	var sess models.AngkaSession
	q := tx
	if lock {
		q = q.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	if err := q.Where("id = ? AND child_id = ?", id, childID).First(&sess).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, models.AngkaLevelContent{}, 0, ErrAngkaSessionNotFound
		}
		return nil, models.AngkaLevelContent{}, 0, err
	}
	var v models.AngkaLevelVersion
	if err := tx.Where("id = ?", sess.LevelVersionID).First(&v).Error; err != nil {
		return nil, models.AngkaLevelContent{}, 0, err
	}
	return &sess, parseLevel(v.Content), v.Version, nil
}

// finishedCount is how many questions are done: answered right, or out of
// tries.
func finishedCount(qs []angkagen.Question, answers []models.AngkaAnswer, maxWrong int) int {
	n := 0
	for _, a := range answers {
		if a.Q < 1 || a.Q > len(qs) {
			continue
		}
		if questionFinished(qs[a.Q-1].Count, a.Tries, maxWrong) {
			n++
		}
	}
	return n
}

// StartSession starts a level, or resumes the child's in-progress session on
// it. Checks run in order: the child (404), the level (404), access (402),
// then the level order (409).
func (s *AngkaService) StartSession(userID, childID, levelID uuid.UUID, restart bool) (*AngkaSessionView, error) {
	c, err := s.child(userID, childID)
	if err != nil {
		return nil, err
	}
	premium, err := s.entitlement.HasActiveSubscription(userID)
	if err != nil {
		return nil, err
	}
	l, err := loadLadder(s.db, startAge(c.DateOfBirth, s.now()), premium)
	if err != nil {
		return nil, err
	}
	i := l.index(levelID)
	if i < 0 {
		return nil, ErrAngkaLevelNotFound
	}
	if !l.accessible(i) {
		return nil, ErrPremiumRequired
	}
	if err := s.checkPrerequisite(childID, l.prerequisite(i)); err != nil {
		return nil, err
	}
	level := l.levels[i]
	content := level.content

	var sess *models.AngkaSession
	err = s.db.Transaction(func(tx *gorm.DB) error {
		if err := abandonStale(tx, childID); err != nil {
			return err
		}
		// The progress row serialises concurrent starts for one level.
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&models.AngkaLevelProgress{
			ChildID: childID, LevelID: levelID, UpdatedAt: time.Now(),
		}).Error; err != nil {
			return err
		}
		var prog models.AngkaLevelProgress
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("child_id = ? AND level_id = ?", childID, levelID).First(&prog).Error; err != nil {
			return err
		}
		if prog.CurrentSessionID != nil && !restart {
			var cur models.AngkaSession
			err := tx.Where("id = ? AND status = ?", *prog.CurrentSessionID, models.AngkaSessionInProgress).First(&cur).Error
			if err == nil {
				sess = &cur
				return nil
			}
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
		}
		if err := tx.Model(&models.AngkaSession{}).
			Where("child_id = ? AND level_id = ? AND status = ?", childID, levelID, models.AngkaSessionInProgress).
			Update("status", models.AngkaSessionAbandoned).Error; err != nil {
			return err
		}
		snapshot, err := s.objectSnapshot(tx, content.ObjectIDs)
		if err != nil {
			return err
		}
		distractors := []uuid.UUID{}
		if content.Layout == angkagen.LayoutMixed && content.Distractors.Enabled {
			if distractors, err = s.objectSnapshot(tx, content.Distractors.ObjectIDs); err != nil {
				return err
			}
		}
		weak := []int{}
		if content.WeakWeighting {
			if weak, err = weakCounts(tx, childID, content.Range.Min, content.Range.Max, time.Now().Add(-reportWindow), time.Time{}); err != nil {
				return err
			}
		}
		seed, err := randomSeed()
		if err != nil {
			return err
		}
		now := time.Now()
		created := models.AngkaSession{
			ChildID: childID, LevelID: levelID, LevelVersionID: level.VersionID,
			Seed: int64(seed), ObjectIDs: models.ToJSONB(snapshot), Answers: models.JSONB("[]"),
			DistractorIDs: models.ToJSONB(distractors), WeakCounts: models.ToJSONB(weak),
			Status: models.AngkaSessionInProgress, StartedAt: now, UpdatedAt: now,
		}
		if err := tx.Create(&created).Error; err != nil {
			return err
		}
		sess = &created
		return tx.Model(&prog).Updates(map[string]interface{}{
			"current_session_id": created.ID, "updated_at": now,
		}).Error
	})
	if err != nil {
		return nil, err
	}
	return s.sessionView(childID, sess.ID)
}

// checkPrerequisite answers ErrLevelLocked when the level that opens this
// one hasn't been completed by the child.
func (s *AngkaService) checkPrerequisite(childID uuid.UUID, prereq *uuid.UUID) error {
	if prereq == nil {
		return nil
	}
	var done int64
	if err := s.db.Model(&models.AngkaLevelProgress{}).
		Where("child_id = ? AND level_id = ? AND completed", childID, *prereq).
		Count(&done).Error; err != nil {
		return err
	}
	if done == 0 {
		return ErrLevelLocked
	}
	return nil
}

// objectSnapshot keeps the given objects that can be used in new
// questions; if every one was hidden, it keeps them all rather than fail.
func (s *AngkaService) objectSnapshot(tx *gorm.DB, ids []uuid.UUID) ([]uuid.UUID, error) {
	if len(ids) == 0 {
		return []uuid.UUID{}, nil
	}
	var objs []models.AngkaObject
	if err := tx.Where("id IN ?", ids).Find(&objs).Error; err != nil {
		return nil, err
	}
	usable := map[uuid.UUID]bool{}
	for _, o := range objs {
		usable[o.ID] = visibleObject(o)
	}
	out := []uuid.UUID{}
	for _, id := range ids {
		if usable[id] {
			out = append(out, id)
		}
	}
	if len(out) == 0 {
		return ids, nil
	}
	return out, nil
}

func (s *AngkaService) sessionView(childID, id uuid.UUID) (*AngkaSessionView, error) {
	sess, content, version, err := loadSession(s.db, childID, id, false)
	if err != nil {
		return nil, err
	}
	in := sessionInput(sess)
	lv, err := s.levelView(s.db, sess.LevelID, version, content, append(append([]uuid.UUID{}, in.objectIDs...), in.distractorIDs...))
	if err != nil {
		return nil, err
	}
	return &AngkaSessionView{
		ID: sess.ID, LevelID: sess.LevelID, LevelVersion: version, Seed: uint32(sess.Seed),
		Status: sess.Status, ObjectIDs: in.objectIDs, DistractorIDs: in.distractorIDs,
		WeakCounts: in.weak, Answers: sessionAnswers(sess),
		Content: content, Objects: lv.Objects, CountAudio: lv.CountAudio,
	}, nil
}

// TryResult is a recorded try and the server's verdict on it. Revealed is
// true when the question ran out of tries and the answer is shown.
type TryResult struct {
	Q        int                  `json:"q"`
	Try      int                  `json:"try"`
	Correct  bool                 `json:"correct"`
	Finished bool                 `json:"finished"`
	Revealed bool                 `json:"revealed"`
	Answers  []models.AngkaAnswer `json:"answers"`
}

// RecordTry appends try number try for question q. A repeat of a recorded
// try with the same answer is a no-op. Only ownership is checked, not
// access, so a level started before a subscription ended can be finished.
// The first try on a question is also stored as a question result.
func (s *AngkaService) RecordTry(userID, childID, sessionID uuid.UUID, q, try, answer int) (*TryResult, error) {
	if err := s.ownedChild(userID, childID); err != nil {
		return nil, err
	}
	var out *TryResult
	err := s.db.Transaction(func(tx *gorm.DB) error {
		sess, content, _, err := loadSession(tx, childID, sessionID, true)
		if err != nil {
			return err
		}
		qs := generate(content, sessionInput(sess))
		if q < 1 || q > len(qs) || try < 1 || answer < 0 || answer > maxAngkaAnswer {
			return ErrInvalidTry
		}
		question := qs[q-1]
		count := question.Count
		maxWrong := content.MaxWrongTries
		answers := sessionAnswers(sess)
		idx := -1
		for i, a := range answers {
			if a.Q == q {
				idx = i
			}
		}
		if idx < 0 {
			answers = append(answers, models.AngkaAnswer{Q: q, Tries: []int{}})
			idx = len(answers) - 1
		}
		tries := answers[idx].Tries
		switch {
		case try <= len(tries):
			if tries[try-1] != answer {
				return ErrInvalidTry
			}
		case sess.Status != models.AngkaSessionInProgress,
			try != len(tries)+1,
			maxWrong == 0 && try > angkaMaxWrongTries && answer != count,
			questionFinished(count, tries, maxWrong):
			return ErrInvalidTry
		default:
			answers[idx].Tries = append(tries, answer)
			sort.Slice(answers, func(i, j int) bool { return answers[i].Q < answers[j].Q })
			now := time.Now()
			if err := tx.Model(sess).Updates(map[string]interface{}{
				"answers": models.ToJSONB(answers), "updated_at": now,
			}).Error; err != nil {
				return err
			}
			if try == 1 {
				if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&models.AngkaQuestionResult{
					SessionID: sess.ID, Q: q, ChildID: childID, LevelID: sess.LevelID,
					Count: count, AnswerMode: content.AnswerMode, FirstCorrect: answer == count,
					Review: question.Review, AnsweredAt: now,
				}).Error; err != nil {
					return err
				}
			}
		}
		final := answersFor(answers, q)
		finished := questionFinished(count, final, maxWrong)
		correct := answer == count
		out = &TryResult{
			Q: q, Try: try, Correct: correct, Finished: finished,
			Revealed: finished && !questionFinished(count, final, 0), Answers: answers,
		}
		return nil
	})
	return out, err
}

func answersFor(answers []models.AngkaAnswer, q int) []int {
	for _, a := range answers {
		if a.Q == q {
			return a.Tries
		}
	}
	return nil
}

// CompleteResult is the server's scoring of a finished session.
// AgeGroupCompleted is set the first time finishing this level opens the
// next age group.
type CompleteResult struct {
	Stars             int         `json:"stars"`
	FirstCorrect      int         `json:"first_correct"`
	BestStars         int         `json:"best_stars"`
	UnlockedLevelIDs  []uuid.UUID `json:"unlocked_level_ids"`
	AgeGroupCompleted *int        `json:"age_group_completed"`
}

// CompleteSession regenerates the session's questions, scores the recorded
// tries and updates progress. Completing again returns the same result.
func (s *AngkaService) CompleteSession(userID, childID, sessionID uuid.UUID) (*CompleteResult, error) {
	c, err := s.child(userID, childID)
	if err != nil {
		return nil, err
	}
	premium, err := s.entitlement.HasActiveSubscription(userID)
	if err != nil {
		return nil, err
	}
	start := startAge(c.DateOfBirth, s.now())
	var out *CompleteResult
	err = s.db.Transaction(func(tx *gorm.DB) error {
		sess, content, _, err := loadSession(tx, childID, sessionID, true)
		if err != nil {
			return err
		}
		var prog models.AngkaLevelProgress
		progErr := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("child_id = ? AND level_id = ?", childID, sess.LevelID).First(&prog).Error
		if progErr != nil && !errors.Is(progErr, gorm.ErrRecordNotFound) {
			return progErr
		}
		if sess.Status == models.AngkaSessionCompleted {
			out = &CompleteResult{
				Stars: deInt(sess.Stars), FirstCorrect: deInt(sess.FirstCorrect),
				BestStars: prog.BestStars, UnlockedLevelIDs: jsonIDs(sess.Unlocked),
				AgeGroupCompleted: sess.AgeGroupCompleted,
			}
			return nil
		}
		qs := generate(content, sessionInput(sess))
		answers := sessionAnswers(sess)
		if finishedCount(qs, answers, content.MaxWrongTries) < len(qs) {
			return ErrSessionIncomplete
		}
		first := 0
		for _, a := range answers {
			if len(a.Tries) > 0 && a.Tries[0] == qs[a.Q-1].Count {
				first++
			}
		}
		stars := starsFor(first, content.Stars)
		unlocked := []uuid.UUID{}
		var groupDone *int
		if !prog.Completed {
			if unlocked, groupDone, err = s.unlockedBy(tx, sess.LevelID, start, premium); err != nil {
				return err
			}
		}
		now := time.Now()
		if err := tx.Model(sess).Updates(map[string]interface{}{
			"status": models.AngkaSessionCompleted, "stars": stars, "first_correct": first,
			"unlocked": models.ToJSONB(unlocked), "age_group_completed": groupDone,
			"completed_at": now, "updated_at": now,
		}).Error; err != nil {
			return err
		}
		best := stars
		if prog.BestStars > best {
			best = prog.BestStars
		}
		current := prog.CurrentSessionID
		if current != nil && *current == sess.ID {
			current = nil
		}
		if err := tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(&models.AngkaLevelProgress{
			ChildID: childID, LevelID: sess.LevelID, BestStars: best, Completed: true,
			CurrentSessionID: current, UpdatedAt: now,
		}).Error; err != nil {
			return err
		}
		out = &CompleteResult{
			Stars: stars, FirstCorrect: first, BestStars: best,
			UnlockedLevelIDs: unlocked, AgeGroupCompleted: groupDone,
		}
		return nil
	})
	return out, err
}

func deInt(p *int) int {
	if p == nil {
		return 0
	}
	return *p
}

// unlockedBy is the playable levels that completing levelID opens (those
// whose prerequisite it is in the caller's chain), and the age group finished when
// one of them starts a new group.
func (s *AngkaService) unlockedBy(tx *gorm.DB, levelID uuid.UUID, start int, premium bool) ([]uuid.UUID, *int, error) {
	l, err := loadLadder(tx, start, premium)
	if err != nil {
		return nil, nil, err
	}
	i := l.index(levelID)
	out := []uuid.UUID{}
	if i < 0 {
		return out, nil, nil
	}
	var group *int
	for j := i + 1; j < len(l.levels); j++ {
		p := l.prerequisite(j)
		if p == nil || *p != levelID || !l.accessible(j) {
			continue
		}
		out = append(out, l.levels[j].ID)
		if a := l.levels[i].content.Age; group == nil && l.levels[j].content.Age != a {
			group = &a
		}
	}
	return out, group, nil
}
