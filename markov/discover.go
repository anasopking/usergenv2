package markov

import (
	"sort"
	"strings"
)

// Lexicon reports whether word, in lower case, is a known name that starts
// names (lead: a first name) or comes later in them (follow: a last name,
// or a first name after another, as in amir.helena).
type Lexicon func(word string) (lead, follow bool)

const (
	// minJoined is the shortest run-together word kept for splitting: a
	// short one is a single name (maria in maria92) or nothing.
	minJoined = 3
	// maxJoined bounds how many distinct run-together words each worker
	// keeps, so training on billions of names keeps to a few hundred MB.
	maxJoined = 1 << 21

	// minSplitPart is the shortest part a run-together word is split into,
	// and minNewPart the shortest new word learned from one: fragments like
	// "ia" or "rcia" are never words.
	minSplitPart = 3
	minNewPart   = 4

	// minPartners is in how many different run-together words a new word
	// must come next to a known one to be learned; minWholeNames how many
	// names a run-together word must make up alone to be learned whole.
	// Seen once, it could be anything.
	minPartners   = 2
	minWholeNames = 3

	// discoverPasses bounds the passes that split with what the last one
	// learned.
	discoverPasses = 4
)

func isLowerASCII(s string) bool {
	for i := range len(s) {
		if s[i] < 'a' || s[i] > 'z' {
			return false
		}
	}
	return true
}

// knower returns a Lexicon of what m and lex know: lex's names, and the
// words m learned, in the positions they were learned in.
func (m *Model) knower(lex Lexicon) Lexicon {
	return func(w string) (lead, follow bool) {
		if lex != nil {
			lead, follow = lex(w)
		}
		if m.words[w] > 0 && !affixes[w] {
			l, f := m.Positions(w)
			lead, follow = lead || l, follow || f
		}
		return lead, follow
	}
}

// split2 splits w into a word that starts names and one that comes later,
// both known, preferring the split whose parts were learned most often. It
// reports false if there is none.
func (m *Model) split2(w string, know Lexicon) (string, string, bool) {
	best, bestScore := 0, uint32(0)
	for i := minSplitPart; i <= len(w)-minSplitPart; i++ {
		lead, _ := know(w[:i])
		if !lead {
			continue
		}
		if _, follow := know(w[i:]); !follow {
			continue
		}
		if score := m.words[w[:i]] + m.words[w[i:]] + 1; best == 0 || score > bestScore {
			best, bestScore = i, score
		}
	}
	return w[:best], w[best:], best > 0
}

// shapeOf says how a name is built, as Shape.Pattern does, or "" for names
// with characters it doesn't describe. A name's only word, if it is two
// known words run together, counts as two.
func shapeOf(segs []Segment, wordCount int, know Lexicon) string {
	var b strings.Builder
	for _, seg := range segs {
		switch seg.Kind {
		case Word:
			w := strings.ToLower(seg.Text)
			switch {
			case !isASCII(w):
				return ""
			case len(w) <= 2:
				b.WriteByte('i')
			case wordCount == 1 && know != nil && splits(w, know):
				b.WriteString("ww")
			default:
				b.WriteByte('w')
			}
		case Number:
			b.WriteByte(numberToken(seg.Text))
		case Separator:
			b.WriteString(seg.Text)
		default:
			return ""
		}
	}
	return b.String()
}

// splits reports whether w is a known first word and a known later word
// run together.
func splits(w string, know Lexicon) bool {
	for i := minSplitPart; i <= len(w)-minSplitPart; i++ {
		if lead, _ := know(w[:i]); lead {
			if _, follow := know(w[i:]); follow {
				return true
			}
		}
	}
	return false
}

// numberToken is how a Shape writes a number: Y for a year (19xx or 20xx),
// else its length.
func numberToken(n string) byte {
	if len(n) == 4 && (strings.HasPrefix(n, "19") || strings.HasPrefix(n, "20")) {
		return 'Y'
	}
	return byte('0' + min(len(n), 9))
}

// discover learns the words in the run-together words LearnFrom kept,
// then forgets them.
func (m *Model) discover(know Lexicon) {
	pending := m.joined
	m.joined = make(map[string]uint32)
	learn := func(w string, n uint32, lead bool) {
		m.words[w] += n
		if lead {
			m.leads[w] += n
		}
	}
	for pass := 0; pass < discoverPasses && len(pending) > 0; pass++ {
		type candidate struct {
			partners uint32 // run-together words it came in
			names    uint32 // names those were in
		}
		follows := map[string]*candidate{} // new words after a known first word
		leads := map[string]*candidate{}   // new words before a known later word
		wholes := map[string]uint32{}      // run-together words no split explains
		note := func(cands map[string]*candidate, w string, n uint32) {
			c := cands[w]
			if c == nil {
				c = &candidate{}
				cands[w] = c
			}
			c.partners++
			c.names += n
		}
		for w, n := range pending {
			if lead, follow := know(w); lead || follow {
				learn(w, n, lead) // a name on its own: maria in maria92
				delete(pending, w)
				continue
			}
			if a, b, ok := m.split2(w, know); ok {
				learn(a, n, true)
				learn(b, n, false)
				delete(pending, w)
				continue
			}
			found := false
			// The longest known first word with a new word after it...
			for i := len(w) - minNewPart; i >= minSplitPart; i-- {
				if lead, _ := know(w[:i]); lead {
					note(follows, w[i:], n)
					found = true
					break
				}
			}
			// ... or the longest known later word with a new one before it.
			for i := minNewPart; i <= len(w)-minSplitPart; i++ {
				if _, follow := know(w[i:]); follow {
					note(leads, w[:i], n)
					found = true
					break
				}
			}
			if !found && pass == 0 {
				wholes[w] += n
			}
		}

		learned := 0
		for w, c := range follows {
			if c.partners >= minPartners && newWord(w, know) {
				learn(w, c.names, false)
				learned++
			}
		}
		for w, c := range leads {
			if c.partners >= minPartners && newWord(w, know) {
				learn(w, c.names, true)
				learned++
			}
		}
		for w, n := range wholes {
			if n >= minWholeNames && len(w) >= minNewPart && len(w) <= 12 && newWord(w, know) {
				learn(w, n, true) // a name of its own, like dariwex
				delete(pending, w)
				learned++
			}
		}
		if learned == 0 {
			break
		}
	}
}

// newWord reports whether w may be learned as a word: not an affix, not
// garbage on its own, and not an initial and a known word run together
// (efarrell in kevinefarrell) or the other way round.
func newWord(w string, know Lexicon) bool {
	if affixes[w] || len(w) < minSplitPart || Check(w) != nil {
		return false
	}
	if _, follow := know(w[1:]); follow {
		return false
	}
	lead, _ := know(w[:len(w)-1])
	return !lead
}

// Shape is a way usernames are built, and how many learned names were
// built that way. Pattern writes each part of a name in turn: w for a word
// of 3+ letters, i for one of 1-2 (an initial), Y for a year, a digit for a
// number of that many digits, and separators as they are. maria.garcia92
// is "w.w2", mariagarcia1994 "wwY" (two known words run together), and
// j_smith07 "i_w2".
type Shape struct {
	Pattern string
	Count   uint32
}

// Shapes returns up to n of the shapes of the names m learned, most common
// first.
func (m *Model) Shapes(n int) []Shape {
	out := make([]Shape, 0, len(m.shapes))
	for p, c := range m.shapes {
		out = append(out, Shape{p, c})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Pattern < out[j].Pattern
	})
	return out[:min(n, len(out))]
}

// ShapeLabel writes a Shape's pattern for people: name.name99 for "w.w2".
func ShapeLabel(pattern string) string {
	var b strings.Builder
	for i := range len(pattern) {
		switch c := pattern[i]; {
		case c == 'w':
			b.WriteString("name")
		case c == 'i':
			b.WriteString("x")
		case c == 'Y':
			b.WriteString("1999")
		case c >= '1' && c <= '9':
			b.WriteString("1234567890"[:c-'0'])
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}
