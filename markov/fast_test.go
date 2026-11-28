package markov

import (
	"math/rand/v2"
	"slices"
	"testing"
)

func randomNames(n int) []string {
	rng := rand.New(rand.NewPCG(5, 6))
	const chars = "abcdefghijklmnopqrstuvwxyzQWERTYASDFGXMLP0123456789_-.@ "
	names := make([]string, n)
	for i := range names {
		b := make([]byte, 1+rng.IntN(30))
		for j := range b {
			b[j] = chars[rng.IntN(len(chars))]
		}
		names[i] = string(b)
	}
	return append(names, "qwerty", "asdfg", "zyxwv", "abcde", "lkjhg", "poiuy", "xXMLParserXx", "ShadowWolf_99", "")
}

// The ASCII fast path splits exactly as the general one.
func TestSplitASCIIMatchesRunes(t *testing.T) {
	for _, name := range randomNames(200_000) {
		fast := appendSplitASCII(nil, name)
		slow := appendSplitRunes(nil, name)
		if !slices.Equal(fast, slow) {
			t.Fatalf("%q: fast %v, slow %v", name, fast, slow)
		}
		var words []string
		for w := range Words(name) {
			words = append(words, w)
		}
		var want []string
		for _, seg := range slow {
			if seg.Kind == Word {
				want = append(want, seg.Text)
			}
		}
		if !slices.Equal(words, want) {
			t.Fatalf("%q: Words %v, want %v", name, words, want)
		}
	}
}

// hasSequence finds exactly the windows a lookup of every run would.
func TestHasSequenceMatchesWindows(t *testing.T) {
	windows := map[string]bool{}
	for _, s := range []string{"qwertyuiop", "asdfghjkl", "zxcvbnm", "abcdefghijklmnopqrstuvwxyz"} {
		r := []byte(s)
		rev := slices.Clone(r)
		slices.Reverse(rev)
		for i := 0; i+sequenceLen <= len(r); i++ {
			windows[string(r[i:i+sequenceLen])] = true
			windows[string(rev[i:i+sequenceLen])] = true
		}
	}
	for _, name := range randomNames(200_000) {
		want := false
		for i := 0; i+sequenceLen <= len(name); i++ {
			want = want || windows[name[i:i+sequenceLen]]
		}
		if got := hasSequence([]byte(name)); got != want {
			t.Fatalf("%q: hasSequence %v, want %v", name, got, want)
		}
	}
}
