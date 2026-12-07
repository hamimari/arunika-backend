package petualangan

import (
	_ "embed"
	"encoding/json"
	"regexp"
	"strings"
)

// Filter reasons, in byte order.
const (
	ReasonAddress     = "ADDRESS"
	ReasonPhone       = "PHONE"
	ReasonRude        = "RUDE"
	ReasonUnsafePlace = "UNSAFE_PLACE"
)

//go:embed clue_filter_words.json
var filterWordsJSON []byte

type filterWords struct {
	Version      int      `json:"version"`
	UnsafePlaces []string `json:"unsafe_places"`
	Rude         []string `json:"rude"`
}

var (
	unsafePlaces [][]string
	rudeWords    [][]string
)

func init() {
	var w filterWords
	if err := json.Unmarshal(filterWordsJSON, &w); err != nil {
		panic("clue_filter_words.json: " + err.Error())
	}
	for _, e := range w.UnsafePlaces {
		unsafePlaces = append(unsafePlaces, strings.Fields(Normalise(e)))
	}
	for _, e := range w.Rude {
		rudeWords = append(rudeWords, strings.Fields(collapseLetters(Normalise(e))))
	}
}

// Normalise lowercases s, turns every character outside [a-z0-9] into a space
// and collapses spaces.
func Normalise(s string) string {
	s = strings.ToLower(s)
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte(' ')
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

var (
	phoneSeparators = strings.NewReplacer(" ", "", "-", "", ".", "", "(", "", ")", "", "/", "")
	mobilePattern   = regexp.MustCompile(`(^|[^0-9])(\+?62|0)8[0-9]{7,12}([^0-9]|$)`)
	digitRun        = regexp.MustCompile(`[0-9]{7,}`)
	addressPattern  = regexp.MustCompile(`(^| )(jl|jln|jalan|gg|gang|blok|no|nomor|rt|rw|kav|kavling|komplek|kompleks|perum|perumahan)( [a-z]+){0,3} [0-9]{1,4}( |$)`)
	postalCode      = regexp.MustCompile(`(^| )[1-9][0-9]{4}( |$)`)
	phoneWords      = map[string]bool{"wa": true, "whatsapp": true, "telp": true, "telepon": true, "hp": true, "nomor": true}
	longNumber      = regexp.MustCompile(`^[0-9]{4,}$`)
)

func hasPhone(raw, n string) bool {
	joined := phoneSeparators.Replace(raw)
	if mobilePattern.MatchString(joined) || digitRun.MatchString(joined) {
		return true
	}
	words := strings.Fields(n)
	for i, w := range words {
		if !phoneWords[w] {
			continue
		}
		for j := i + 1; j <= i+2 && j < len(words); j++ {
			if longNumber.MatchString(words[j]) {
				return true
			}
		}
	}
	return false
}

var suffixes = []string{"nya", "mu", "ku"}

// hasPhrase reports whether phrase appears as whole words. With suffix, the
// last word may carry "nya", "mu" or "ku".
func hasPhrase(words, phrase []string, suffix bool) bool {
	if len(phrase) == 0 {
		return false
	}
	for i := 0; i+len(phrase) <= len(words); i++ {
		match := true
		for j, p := range phrase {
			w := words[i+j]
			if w == p {
				continue
			}
			if suffix && j == len(phrase)-1 && hasSuffixed(w, p) {
				continue
			}
			match = false
			break
		}
		if match {
			return true
		}
	}
	return false
}

func hasSuffixed(w, base string) bool {
	for _, s := range suffixes {
		if w == base+s {
			return true
		}
	}
	return false
}

// collapseLetters turns every run of the same letter into one letter.
func collapseLetters(s string) string {
	var b strings.Builder
	var last rune
	for _, r := range s {
		if r == last && r >= 'a' && r <= 'z' {
			continue
		}
		b.WriteRune(r)
		last = r
	}
	return b.String()
}

var leet = map[rune]rune{'0': 'o', '1': 'i', '3': 'e', '4': 'a', '5': 's', '7': 't'}

// rudeForm undoes the usual disguises: leet digits, symbols, spaced and
// repeated letters.
func rudeForm(s string) string {
	s = strings.NewReplacer("@", "a", "$", "s").Replace(strings.ToLower(s))
	s = Normalise(s)
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			if l, ok := leet[r]; ok {
				r = l
			} else {
				r = ' '
			}
		}
		b.WriteRune(r)
	}
	words := strings.Fields(b.String())
	var out []string
	for i := 0; i < len(words); {
		j := i
		for j < len(words) && len(words[j]) == 1 {
			j++
		}
		if j-i >= 3 {
			out = append(out, strings.Join(words[i:j], ""))
			i = j
			continue
		}
		out = append(out, words[i])
		i++
	}
	return collapseLetters(strings.Join(out, " "))
}

// Filter reports why s should not reach another family: the sorted, unique
// reasons among ADDRESS, PHONE, RUDE and UNSAFE_PLACE. Empty means clean.
func Filter(s string) []string {
	out := []string{}
	n := Normalise(s)
	words := strings.Fields(n)
	if addressPattern.MatchString(n) || postalCode.MatchString(n) {
		out = append(out, ReasonAddress)
	}
	if hasPhone(s, n) {
		out = append(out, ReasonPhone)
	}
	rude := strings.Fields(rudeForm(s))
	for _, p := range rudeWords {
		if hasPhrase(rude, p, false) {
			out = append(out, ReasonRude)
			break
		}
	}
	for _, p := range unsafePlaces {
		if hasPhrase(words, p, true) {
			out = append(out, ReasonUnsafePlace)
			break
		}
	}
	return out
}
