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
	// history, "shell" for the remote shell's own history file (~/.bash_history,
	// ~/.zsh_history: suggestions only, never a record), "global" for another
	// host open in this window, "builtin" for the built-in table of common
	// commands (builtins.go: a hint for a host with no history of its own).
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

// Match qualities: how well a candidate answers what was typed. What the user
// is typing (the prefix) is the first answer; the command word beginning with
// the typed word, the typed word sitting inside the command word, and a command
// word one spelling edit away are offered behind it, never in front of a prefix
// hit of comparable weight. All three guesses reach the command name only: a
// word inside the arguments is not a command (see matchQuality).
const (
	matchPrefix    = 1.0
	matchWordStart = 0.6
	matchSubstring = 0.4
	matchTypo      = 0.2
)

const (
	// shellHistoryWeight is what one occurrence of a line in the remote
	// shell's own history weighs: below one recent record of the user's own
	// (1.0), so a command run through hufu-ssh keeps its place in front of
	// one that only the shell remembers.
	shellHistoryWeight = 0.25
	// maxShellHistoryUses caps how much repeats in the shell history add:
	// even a line the file carries five times stays under one own record.
	maxShellHistoryUses = 3
)

// SourceBuiltin marks a candidate that came from the built-in command table
// rather than from real use (builtins.go).
const SourceBuiltin = "builtin"

// bySuggestionSource orders the sources when the same text comes from more
// than one: a record of the user's own says more than the shell's history,
// which says more than another host, which says more than the built-in table.
var suggestionSourceRank = map[string]int{"host": 3, "shell": 2, "global": 1, SourceBuiltin: 0}

// matchQuality says how well text answers prefix, and with it how a candidate
// made from it is inserted:
//
//   - matchPrefix: text starts with prefix; accepting appends the rest of the
//     line, so nothing that was typed is lost;
//   - matchWordStart / matchSubstring: the typed word (one word, 3+ runes)
//     starts the command word of text, or sits inside the command word;
//   - matchTypo: the command word of text is one or two edits away from the
//     typed word.
//
// ok is false when text is no answer at all.
//
// Only the command word (the first word) is ever guessed at: the words behind
// it are an argument list, and completing them is NextTokens' business once
// the user has typed a space. A line the user is still typing the first word
// of is completed by what was really typed — a prefix — and a guess
// (matchWordStart, matchSubstring, matchTypo) completes the command name
// alone, never a whole history line: what accepting one of those writes is
// firstWord(text), see completeInsert. A line that already carries a space is
// answered by a prefix continuation only, so a half-typed argument list is
// never replaced by some other command.
func matchQuality(prefix, text string) (float64, bool) {
	if text == prefix {
		// Already typed: there is nothing to add.
		return 0, false
	}
	if len(text) > len(prefix) && strings.HasPrefix(text, prefix) {
		return matchPrefix, true
	}
	if strings.ContainsAny(prefix, " \t") || utf8.RuneCountInString(prefix) < 3 {
		return 0, false
	}
	cmd := firstWord(text)
	if cmd == "" {
		// Not a plain command (shell syntax or nothing at all): there is no
		// command word to guess from.
		return 0, false
	}
	switch {
	case strings.HasPrefix(cmd, prefix):
		return matchWordStart, true
	case strings.Contains(cmd, prefix):
		return matchSubstring, true
	case nearMiss(prefix, cmd):
		return matchTypo, true
	}
	return 0, false
}

// completeInsert is what accepting the candidate sends to the shell. A prefix
// hit appends the rest of the line (the usual completion of what was typed);
// a guessed hit (a word start, a word inside, a near miss) writes the command
// name and nothing else, backing over the typed word — the bar may hint at the
// whole line the command came from, but a completion puts one command on the
// line, never a whole remembered command line.
func completeInsert(prefix, text string, q float64, backspaces string) string {
	if q == matchPrefix {
		return text[len(prefix):]
	}
	return backspaces + firstWord(text)
}

// Complete returns whole-command suggestions for what is typed so far, ranked
// by how well the candidate matches and by frecency: every command that starts
// with prefix first, then — for a one-word line — commands whose command word
// (the first word) begins with, contains or nearly spells the typed word (all
// of those complete the command name alone, see matchQuality). The candidates
// come from the user's own records on this host, the shell's own history for
// this host, (only while there is room) the other hosts open in this window,
// and last — with nothing of its own to show — the built-in table of common
// commands (builtins.go).
func (s *FileStore) Complete(host, prefix string) []Candidate {
	if strings.TrimSpace(prefix) == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	hidden := s.hiddenSetLocked()
	pinned := s.pinnedSetLocked()

	backspaces := strings.Repeat("\x7f", utf8.RuneCountInString(prefix))
	agg := map[string]*scoredCandidate{}
	// add folds one command line into the list with its weight (the frecency
	// of one record, or the fixed weight of a shell history line).
	add := func(text string, weight float64, source string, uses int) {
		if text == "" {
			return
		}
		if hidden[strings.ToLower(firstWord(text))] || hidden[strings.ToLower(text)] {
			return
		}
		q, ok := matchQuality(prefix, text)
		if !ok {
			return
		}
		sc := agg[text]
		if sc == nil {
			sc = &scoredCandidate{
				cand: Candidate{Text: text, Insert: completeInsert(prefix, text, q, backspaces),
					Source: source},
				pinned: pinned[strings.ToLower(firstWord(text))] || pinned[strings.ToLower(text)],
			}
			agg[text] = sc
		} else if suggestionSourceRank[source] > suggestionSourceRank[sc.cand.Source] {
			sc.cand.Source = source
		}
		sc.cand.Uses += uses
		sc.score += weight * q
	}

	h := s.loadLocked(host)
	for _, rec := range h.recs {
		add(rec.Text, frecency(rec.T, now), "host", 1)
	}
	// The shell's own history of this host: what the user ran there before
	// hufu-ssh (Completer.LoadShellHistory). Lower weight than a record of
	// this store, and never carried to another host as "global".
	if sh := s.shell[host]; sh != nil {
		for _, ln := range sh.lines {
			add(ln.text, shellHistoryWeight*float64(min(ln.uses, maxShellHistoryUses)), "shell", ln.uses)
		}
	}

	// Other hosts that are open in this window can help a host with no history
	// of its own ("global"). Their files are only read if they are already
	// loaded, so completing never scans the disk for hosts nobody opened.
	if len(agg) < maxCandidates {
		for name, other := range s.hosts {
			if name == host {
				continue
			}
			for _, rec := range other.recs {
				add(rec.Text, frecency(rec.T, now), "global", 1)
			}
		}
	}

	out := sortCandidates(mapValues(agg))
	if len(out) > maxCandidates {
		out = out[:maxCandidates]
	}
	// The built-in commands of builtins.go come last: they only take the room
	// history left, so a host with no history at all is still completable.
	return builtinCandidates(out, prefix, hidden)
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
// The words that follow ctx most often (by frecency) come first. The shell's
// own history for this host takes part with its lower weight, so an argument
// the user typed there before hufu-ssh is offered too.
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
		source string
	}
	m := map[string]*agg{}
	add := func(key, text, insert string, weight float64, uses int, source string) {
		a := m[key]
		if a == nil {
			a = &agg{text: text, insert: insert, source: source}
			m[key] = a
		} else if suggestionSourceRank[source] > suggestionSourceRank[a.source] {
			a.source = source
		}
		a.uses += uses
		a.w += weight
	}
	// scan weighs one command line as an argument context: the words before
	// the last typed one must match exactly, and what the record has in the
	// last typed position (the same word, or a longer word it starts) says
	// what comes next.
	scan := func(text, k string, weight float64, uses int, source string) {
		if k == "" {
			// Not a plain command (shell syntax or unfinished): its words are
			// not a trustworthy argument context.
			return
		}
		ws := words(text)
		if len(ws) < len(ctx) {
			return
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
			return
		}
		typed := ctx[len(ctx)-1]
		there := ws[len(ctx)-1]
		switch {
		case there == typed:
			if len(ws) <= len(ctx) {
				return
			}
			next := ws[len(ctx)]
			if next == "" || hidden[strings.ToLower(next)] {
				return
			}
			add(next, next, next, weight, uses, source)
		case strings.HasPrefix(there, typed):
			rest := there[len(typed):]
			if rest == "" || hidden[strings.ToLower(rest)] {
				return
			}
			text := strings.TrimLeft(rest, "/_-.")
			if text == "" {
				text = rest
			}
			add(rest, text, "\x7f"+rest, weight, uses, source)
		}
	}
	for _, rec := range h.recs {
		scan(rec.Text, rec.K, frecency(rec.T, now), 1, "host")
	}
	if sh := s.shell[host]; sh != nil {
		for _, ln := range sh.lines {
			scan(ln.text, ln.k, shellHistoryWeight*float64(min(ln.uses, maxShellHistoryUses)), ln.uses, "shell")
		}
	}
	scored := make([]scoredCandidate, 0, len(m))
	for _, a := range m {
		scored = append(scored, scoredCandidate{
			cand:   Candidate{Text: a.text, Insert: a.insert, Source: a.source, Uses: a.uses},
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
