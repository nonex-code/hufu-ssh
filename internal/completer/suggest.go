package completer

import (
	"math"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// Candidate is one suggestion in the bar.
type Candidate struct {
	// Text is the whole candidate: the complete command line, or the next
	// argument token.
	Text string
	// Insert is exactly what accepting the candidate sends to the shell: the
	// rest of the command for a prefix match, or backspaces plus the
	// replacement for an abbreviation / spelling suggestion.
	Insert string
	// Source says where the candidate came from: "host" for this host's own
	// history, "global" for another host open in this window.
	Source string
	// Uses is how many times the candidate was used (frecency breaks ties).
	Uses int
}

// KeyScore is one entry of TopKeys: an aggregation key with its usage.
type KeyScore struct {
	Key   string
	Uses  int
	Score float64
}

// maxCandidates bounds the bar: more than this is a list, not a hint.
const maxCandidates = 8

// activeWindowDays is the decay of the frecency score: a command used today
// counts 1, one from two weeks ago counts e^-1.
const activeWindowDays = 14.0

// frecency weights one use by how long ago it happened (plan §1 #19:
// sum of exp(-days/14)).
func frecency(t int64, now time.Time) float64 {
	if t <= 0 {
		return 0
	}
	days := now.Sub(time.UnixMilli(t)).Hours() / 24
	if days < 0 {
		days = 0
	}
	return math.Exp(-days / activeWindowDays)
}

// scoredCandidate is a candidate with the number it sorts by.
type scoredCandidate struct {
	cand   Candidate
	score  float64
	pinned bool
}

// Complete returns whole-line suggestions for what is typed so far: every
// recorded command that starts with prefix. When nothing starts with it and
// the prefix is a single word, near-miss spellings are offered instead (the
// insert then backs up over the word and writes the whole command).
func (s *FileStore) Complete(host, prefix string) []Candidate {
	if strings.TrimSpace(prefix) == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	hidden := s.hiddenSetLocked()
	pinned := s.pinnedSetLocked()

	hostAgg := map[string]*scoredCandidate{}
	agg := func(m map[string]*scoredCandidate, rec Record, source string) {
		sc := m[rec.Text]
		if sc == nil {
			sc = &scoredCandidate{
				cand:   Candidate{Text: rec.Text, Insert: rec.Text[len(prefix):], Source: source},
				pinned: pinned[strings.ToLower(firstWord(rec.Text))] || pinned[strings.ToLower(rec.Text)],
			}
			m[rec.Text] = sc
		}
		sc.cand.Uses++
		sc.score += frecency(rec.T, now)
	}

	h := s.loadLocked(host)
	for _, rec := range h.recs {
		if len(rec.Text) <= len(prefix) || !strings.HasPrefix(rec.Text, prefix) {
			continue
		}
		if hidden[strings.ToLower(firstWord(rec.Text))] || hidden[strings.ToLower(rec.Text)] {
			continue
		}
		agg(hostAgg, rec, "host")
	}

	// Other hosts that are open in this window can help a host with no history
	// of its own ("global"). Their files are only read if they are already
	// loaded, so completing never scans the disk for hosts nobody opened.
	if len(hostAgg) < maxCandidates {
		for name, other := range s.hosts {
			if name == host {
				continue
			}
			for _, rec := range other.recs {
				if len(rec.Text) <= len(prefix) || !strings.HasPrefix(rec.Text, prefix) {
					continue
				}
				if hidden[strings.ToLower(firstWord(rec.Text))] || hidden[strings.ToLower(rec.Text)] {
					continue
				}
				agg(hostAgg, rec, "global")
			}
		}
	}

	out := sortCandidates(mapValues(hostAgg))
	if len(out) > 0 {
		if len(out) > maxCandidates {
			out = out[:maxCandidates]
		}
		return out
	}

	// Nothing starts with the prefix: try a spelling near-miss, but only for a
	// single word (a line with arguments is completed by prefix, not guessed).
	if !strings.ContainsAny(prefix, " \t") {
		return s.typoCandidatesLocked(host, prefix, now, hidden, pinned)
	}
	return nil
}

// typoCandidatesLocked offers commands whose first word is one or two edits
// away from what was typed. Accepting one has to replace the word, so the
// insert starts with a backspace per typed character.
func (s *FileStore) typoCandidatesLocked(host, prefix string, now time.Time, hidden, pinned map[string]bool) []Candidate {
	if utf8.RuneCountInString(prefix) < 3 {
		return nil
	}
	backspaces := strings.Repeat("\x7f", utf8.RuneCountInString(prefix))
	agg := map[string]*scoredCandidate{}
	add := func(rec Record, source string) {
		word := firstWord(rec.Text)
		if word == "" || hidden[strings.ToLower(word)] || hidden[strings.ToLower(rec.Text)] {
			return
		}
		if !nearMiss(prefix, word) {
			return
		}
		sc := agg[rec.Text]
		if sc == nil {
			sc = &scoredCandidate{
				cand:   Candidate{Text: rec.Text, Insert: backspaces + rec.Text, Source: source},
				pinned: pinned[strings.ToLower(word)],
			}
			agg[rec.Text] = sc
		}
		sc.cand.Uses++
		sc.score += frecency(rec.T, now)
	}
	h := s.loadLocked(host)
	for _, rec := range h.recs {
		add(rec, "host")
	}
	for name, other := range s.hosts {
		if name == host {
			continue
		}
		for _, rec := range other.recs {
			add(rec, "global")
		}
	}
	out := sortCandidates(mapValues(agg))
	if len(out) > maxCandidates {
		out = out[:maxCandidates]
	}
	return out
}

// nearMiss reports whether typed (a whole word) is a plausible misspelling of
// word: one edit apart, or two for longer words, and the same first letter so
// aws and was do not meet.
func nearMiss(typed, word string) bool {
	tr, wr := []rune(typed), []rune(word)
	if len(tr) == 0 || len(wr) == 0 || tr[0] != wr[0] {
		return false
	}
	limit := 1
	if utf8.RuneCountInString(typed) >= 6 {
		limit = 2
	}
	if abs(len(tr)-len(wr)) > limit {
		return false
	}
	return editDistance(tr, wr) <= limit
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// editDistance is the Levenshtein distance between two rune slices.
func editDistance(a, b []rune) int {
	if len(a) == 0 {
		return len(b)
	}
	if len(b) == 0 {
		return len(a)
	}
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			m := prev[j] + 1
			if v := cur[j-1] + 1; v < m {
				m = v
			}
			if v := prev[j-1] + cost; v < m {
				m = v
			}
			cur[j] = m
		}
		prev, cur = cur, prev
	}
	return prev[len(b)]
}

// NextTokens returns argument suggestions for the context already typed, one
// token ahead.
//
// ctx is the word list of the line up to the last complete word, which is what
// a trailing space means: `kubectl logs -f deploy ` gives ctx
// ["kubectl", "logs", "-f", "deploy"]. For every recorded command whose words
// begin with ctx the next piece of the command is offered, in two shapes:
//
//   - the record has a further word (history `kubectl logs -f deploy api`):
//     that word is the next token, Insert is the word itself;
//   - the typed word is the beginning of a longer word in the record (history
//     `kubectl logs -f deploy/api`): the rest of the word is offered, and the
//     insert backs over the space just typed and writes the rest — "api" is
//     shown, "\x7f/api" is sent, and the line becomes `... deploy/api`.
//
// The words that follow ctx most often (by frecency) come first.
func (s *FileStore) NextTokens(host string, ctx []string) []Candidate {
	if len(ctx) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	hidden := s.hiddenSetLocked()
	pinned := s.pinnedSetLocked()

	h := s.loadLocked(host)
	type agg struct {
		uses   int
		w      float64
		text   string
		insert string
	}
	m := map[string]*agg{}
	add := func(key, text, insert string, rec Record) {
		a := m[key]
		if a == nil {
			a = &agg{text: text, insert: insert}
			m[key] = a
		}
		a.uses++
		a.w += frecency(rec.T, now)
	}
	for _, rec := range h.recs {
		if rec.K == "" {
			// Not a plain command (shell syntax or unfinished): its words are
			// not a trustworthy argument context.
			continue
		}
		ws := words(rec.Text)
		if len(ws) < len(ctx) {
			continue
		}
		// Every word before the last one typed must match exactly.
		match := true
		for i := 0; i < len(ctx)-1; i++ {
			if ws[i] != ctx[i] {
				match = false
				break
			}
		}
		if !match {
			continue
		}
		typed := ctx[len(ctx)-1]
		there := ws[len(ctx)-1]
		switch {
		case there == typed:
			if len(ws) <= len(ctx) {
				continue
			}
			next := ws[len(ctx)]
			if next == "" || hidden[strings.ToLower(next)] {
				continue
			}
			add(next, next, next, rec)
		case strings.HasPrefix(there, typed):
			rest := there[len(typed):]
			if rest == "" || hidden[strings.ToLower(rest)] {
				continue
			}
			text := strings.TrimLeft(rest, "/_-.")
			if text == "" {
				text = rest
			}
			add(rest, text, "\x7f"+rest, rec)
		}
	}
	scored := make([]scoredCandidate, 0, len(m))
	for _, a := range m {
		scored = append(scored, scoredCandidate{
			cand:   Candidate{Text: a.text, Insert: a.insert, Source: "host", Uses: a.uses},
			score:  a.w,
			pinned: pinned[strings.ToLower(a.text)],
		})
	}
	out := sortCandidates(scored)
	if len(out) > maxCandidates {
		out = out[:maxCandidates]
	}
	return out
}

// TopKeys lists the most used commands of one host: the aggregation keys
// (see normKey) ranked by frecency. It is what the management panel shows.
func (s *FileStore) TopKeys(host string, n int) []KeyScore {
	if n <= 0 {
		n = 10
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	h := s.loadLocked(host)
	type agg struct {
		uses int
		w    float64
	}
	m := map[string]*agg{}
	for _, rec := range h.recs {
		if rec.K == "" {
			continue
		}
		a := m[rec.K]
		if a == nil {
			a = &agg{}
			m[rec.K] = a
		}
		a.uses++
		a.w += frecency(rec.T, now)
	}
	out := make([]KeyScore, 0, len(m))
	for k, a := range m {
		out = append(out, KeyScore{Key: k, Uses: a.uses, Score: a.w})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		if out[i].Uses != out[j].Uses {
			return out[i].Uses > out[j].Uses
		}
		return out[i].Key < out[j].Key
	})
	if len(out) > n {
		out = out[:n]
	}
	return out
}

// mapValues flattens the aggregation map for sorting.
func mapValues(m map[string]*scoredCandidate) []scoredCandidate {
	out := make([]scoredCandidate, 0, len(m))
	for _, sc := range m {
		out = append(out, *sc)
	}
	return out
}
