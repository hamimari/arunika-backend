package nature

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
)

// labelCache keeps the built label set between photos: building it is a query
// per photo otherwise, and the set only changes when a species goes live or
// comes down.
type labelCache struct {
	mu      sync.Mutex
	version string
	set     LabelSet
}

var liveLabels labelCache

// LabelSet builds what nature-clip classifies against from the live library.
//
// The whole live set is sent whatever the route group, for two reasons: the
// text embeddings are cached per set, so one set means one embedding pass; and
// a never-safe taxon stays classifiable even when the on-device hint was wrong,
// which is the case where guessing the group would hurt most. The group is
// passed to the service as a hint only.
func (s *DBStore) LabelSet(ctx context.Context, group string) (LabelSet, error) {
	version, err := s.labelVersion(ctx)
	if err != nil {
		return LabelSet{}, err
	}
	liveLabels.mu.Lock()
	if liveLabels.version == version && len(liveLabels.set.Labels) > 0 {
		set := liveLabels.set
		liveLabels.mu.Unlock()
		return set, nil
	}
	liveLabels.mu.Unlock()

	var rows []struct {
		ScientificName string
		GbifKey        *int64
		GroupCode      string
	}
	if err := s.DB.WithContext(ctx).Raw(`
		SELECT sp.scientific_name, sp.gbif_key, sp.group_code
		FROM nature_species sp WHERE sp.status = 'live'
		ORDER BY sp.scientific_name`).Scan(&rows).Error; err != nil {
		return LabelSet{}, err
	}

	set := LabelSet{Version: version, Labels: make([]Label, 0, len(rows)+len(groupPromptCodes))}
	for _, r := range rows {
		// The never-safe rules key on kingdom and class, and the library has
		// the reviewed entry for the rest, so a label carries the lineage its
		// group implies plus the genus its name starts with. Nothing here is
		// taken from a provider.
		l := Label{ScientificName: r.ScientificName, Group: r.GroupCode,
			Kingdom: groupKingdom[r.GroupCode], Class: groupClass[r.GroupCode], Genus: genusOf(r.ScientificName)}
		if r.GbifKey != nil {
			l.GbifKey = *r.GbifKey
			l.Key = "gbif:" + strconv.FormatInt(*r.GbifKey, 10)
		} else {
			l.Key = r.ScientificName
		}
		l.Prompt = GroupPrompt(r.GroupCode, r.ScientificName)
		set.Labels = append(set.Labels, l)
	}
	// Group prompts: a photo of something the library has no entry for should
	// land on its group rather than on the nearest species, so the answer is
	// the reviewed group template.
	for _, g := range groupPromptCodes {
		set.Labels = append(set.Labels, Label{Key: "group:" + g, Group: g,
			Prompt: GroupPrompt(g, ""), Kingdom: groupKingdom[g], Class: groupClass[g]})
	}

	liveLabels.mu.Lock()
	liveLabels.version, liveLabels.set = version, set
	liveLabels.mu.Unlock()
	return set, nil
}

// labelVersion changes whenever the live set changes: how many species are
// live and when one of them last changed.
func (s *DBStore) labelVersion(ctx context.Context) (string, error) {
	var row struct {
		N       int64
		Updated *time.Time
	}
	if err := s.DB.WithContext(ctx).Raw(
		`SELECT COUNT(*) AS n, MAX(updated_at) AS updated FROM nature_species WHERE status = 'live'`).Scan(&row).Error; err != nil {
		return "", err
	}
	var at int64
	if row.Updated != nil {
		at = row.Updated.UnixNano()
	}
	return fmt.Sprintf("v1-%d-%d-%d", labelSchema, row.N, at), nil
}

// labelSchema rises when the prompts or the fields of a label change, so a
// deployed service re-embeds rather than serving the old wording.
const labelSchema = 1

var groupPromptCodes = []string{"flower", "tree", "plant", "insect", "bird", "mammal",
	"reptile", "amphibian", "fish", "spider", "mushroom", "pet", "farm"}

// The lineage a group prompt stands for, so a group answer still goes through
// the never-safe rules (a mushroom answer is Fungi whatever else is known).
var groupKingdom = map[string]string{
	"flower": "Plantae", "tree": "Plantae", "plant": "Plantae", "mushroom": "Fungi",
	"insect": "Animalia", "bird": "Animalia", "mammal": "Animalia", "reptile": "Animalia",
	"amphibian": "Animalia", "fish": "Animalia", "spider": "Animalia", "pet": "Animalia", "farm": "Animalia",
}

var groupClass = map[string]string{
	"insect": "Insecta", "bird": "Aves", "mammal": "Mammalia", "reptile": "Reptilia",
	"amphibian": "Amphibia", "spider": "Arachnida",
}

// genusOf is the first word of a scientific name, which is the genus for a
// binomial and the name itself for a genus-rank entry.
func genusOf(name string) string {
	if i := strings.IndexByte(name, ' '); i > 0 {
		return name[:i]
	}
	return name
}

// ResetLabelCacheForTest clears the built label set between tests.
func ResetLabelCacheForTest() {
	liveLabels.mu.Lock()
	liveLabels.version, liveLabels.set = "", LabelSet{}
	liveLabels.mu.Unlock()
}
