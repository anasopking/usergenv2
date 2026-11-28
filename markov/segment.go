package markov

import (
	"iter"
	"unicode"
	"unicode/utf8"
)

// SegmentKind classifies a Segment.
type SegmentKind int

const (
	Word SegmentKind = iota
	Number
	Separator
	Other
)

// Segment is one part of a username: a word, a number, or separators.
type Segment struct {
	Text string
	Kind SegmentKind
}

func kindOf(r rune) SegmentKind {
	switch {
	case unicode.IsLetter(r):
		return Word
	case unicode.IsDigit(r):
		return Number
	case r == '_' || r == '-' || r == '.':
		return Separator
	}
	return Other
}

// ASCII character classes, so splitting ASCII names (nearly all) needs no
// calls into package unicode: the SegmentKind in the low two bits, then
// whether the character is upper or lower case.
const (
	classKind  = 3
	classUpper = 4
	classLower = 8
)

var asciiClass = func() (t [utf8.RuneSelf]uint8) {
	for c := range rune(utf8.RuneSelf) {
		t[c] = uint8(kindOf(c))
		if unicode.IsUpper(c) {
			t[c] |= classUpper
		}
		if unicode.IsLower(c) {
			t[c] |= classLower
		}
	}
	return t
}()

func isASCII(s string) bool {
	for i := range len(s) {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

// Split breaks a username into words, numbers and separators, splitting
// words at case changes: "xXShadowWolf_99" → x, X, Shadow, Wolf, _, 99.
// Segments are substrings of name, so Split allocates only the slice.
func Split(name string) []Segment { return AppendSplit(make([]Segment, 0, 8), name) }

// AppendSplit appends name's segments, as Split finds them, to dst and
// returns it, so a caller with a buffer allocates nothing.
func AppendSplit(dst []Segment, name string) []Segment {
	if isASCII(name) {
		return appendSplitASCII(dst, name)
	}
	return appendSplitRunes(dst, name)
}

func appendSplitASCII(dst []Segment, name string) []Segment {
	if name == "" {
		return dst
	}
	start := 0
	prev := asciiClass[name[0]]
	for i := 1; i < len(name); i++ {
		cur := asciiClass[name[i]]
		if classBoundary(prev, cur, i+1 < len(name) && asciiClass[name[i+1]]&classLower != 0) {
			dst = append(dst, Segment{name[start:i], SegmentKind(asciiClass[name[start]] & classKind)})
			start = i
		}
		prev = cur
	}
	return append(dst, Segment{name[start:], SegmentKind(asciiClass[name[start]] & classKind)})
}

// classBoundary is boundary for ASCII characters by class: whether a new
// segment starts at cur, given whether the character after it is lower case.
func classBoundary(prev, cur uint8, nextLower bool) bool {
	switch {
	case prev&classKind != cur&classKind:
		return true
	case SegmentKind(cur&classKind) != Word:
		return false
	case prev&classLower != 0 && cur&classUpper != 0:
		return true // camelCase
	}
	// An acronym followed by a word: "XMLParser" splits before "P".
	return prev&classUpper != 0 && cur&classUpper != 0 && nextLower
}

func appendSplitRunes(dst []Segment, name string) []Segment {
	var runes [MaxNameLen]rune
	var offs [MaxNameLen + 1]int
	n := 0
	for i, r := range name {
		if n == len(runes) {
			return splitLong(dst, name)
		}
		runes[n], offs[n] = r, i
		n++
	}
	if n == 0 {
		return dst
	}
	offs[n] = len(name)
	start := 0
	for i := 1; i <= n; i++ {
		if i == n || boundary(runes[:n], i) {
			dst = append(dst, Segment{name[offs[start]:offs[i]], kindOf(runes[start])})
			start = i
		}
	}
	return dst
}

// splitLong is appendSplitRunes for names too long for its buffers.
func splitLong(dst []Segment, name string) []Segment {
	runes := []rune(name)
	start := 0
	for i := 1; i <= len(runes); i++ {
		if i == len(runes) || boundary(runes, i) {
			dst = append(dst, Segment{string(runes[start:i]), kindOf(runes[start])})
			start = i
		}
	}
	return dst
}

// boundary reports whether a new segment starts at runes[i].
func boundary(runes []rune, i int) bool {
	prev, cur := runes[i-1], runes[i]
	if kindOf(prev) != kindOf(cur) {
		return true
	}
	if kindOf(cur) != Word {
		return false
	}
	if unicode.IsLower(prev) && unicode.IsUpper(cur) {
		return true // camelCase
	}
	// An acronym followed by a word: "XMLParser" splits before "P".
	return unicode.IsUpper(prev) && unicode.IsUpper(cur) && i+1 < len(runes) && unicode.IsLower(runes[i+1])
}

// Words yields each word in name, as Split finds them, without allocating
// for names up to MaxNameLen characters.
func Words(name string) iter.Seq[string] {
	return func(yield func(string) bool) {
		if isASCII(name) {
			var buf [16]Segment
			for _, seg := range appendSplitASCII(buf[:0], name) {
				if seg.Kind == Word && !yield(seg.Text) {
					return
				}
			}
			return
		}
		var runes [MaxNameLen]rune
		var offs [MaxNameLen + 1]int
		n := 0
		for i, r := range name {
			if n == len(runes) {
				for _, seg := range Split(name) {
					if seg.Kind == Word && !yield(seg.Text) {
						return
					}
				}
				return
			}
			runes[n], offs[n] = r, i
			n++
		}
		offs[n] = len(name)
		start := 0
		for i := 1; i <= n; i++ {
			if i == n || boundary(runes[:n], i) {
				if kindOf(runes[start]) == Word && !yield(name[offs[start]:offs[i]]) {
					return
				}
				start = i
			}
		}
	}
}
