package history

import (
	"bufio"
	"bytes"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
)

func open(t *testing.T) *History {
	t.Helper()
	h, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func seen(t *testing.T, h *History, kind Kind, names ...string) []bool {
	t.Helper()
	hashes := make([]uint64, len(names))
	for i, n := range names {
		hashes[i] = Hash(kind, n)
	}
	got, err := h.Seen(kind, hashes, nil)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestHashKinds(t *testing.T) {
	same := func(kind Kind, a, b string) bool { return Hash(kind, a) == Hash(kind, b) }
	for _, c := range []struct {
		a, b             string
		exact, digitless bool
	}{
		{"john.smith92", "John.Smith92", true, true},
		{"john.smith92", "john.smith93", false, true},
		{"john.smith92", "john.smith", false, true},
		{"john_92.smith", "john.smith", false, false}, // _ and . differ
		{"john92.smith", "john.smith", false, true},
		{"john.smith", "johnsmith", false, false},
		{"Ølaf2004", "ølaf", false, true},
		{"maria.garcia92", "kayla.garcia92", false, false},
	} {
		if got := same(Exact, c.a, c.b); got != c.exact {
			t.Errorf("Exact %s vs %s: same=%v, want %v", c.a, c.b, got, c.exact)
		}
		if got := same(Digitless, c.a, c.b); got != c.digitless {
			t.Errorf("Digitless %s vs %s: same=%v, want %v", c.a, c.b, got, c.digitless)
		}
	}
}

func TestAddThenSeen(t *testing.T) {
	h := open(t)
	if err := h.Add([]string{"maria.garcia92", "tobiaslindqvist", "kevin.hollis"}); err != nil {
		t.Fatal(err)
	}
	got := seen(t, h, Exact, "Maria.Garcia92", "maria.garcia93", "tobiaslindqvist", "new.name", "maria.garcia92", "new.name")
	if want := []bool{true, false, true, false, true, false}; !slices.Equal(got, want) {
		t.Errorf("Exact: got %v, want %v", got, want)
	}
	got = seen(t, h, Digitless, "maria.garcia93", "maria.garcia", "kevin.hollis7", "new.name")
	if want := []bool{true, true, true, false}; !slices.Equal(got, want) {
		t.Errorf("Digitless: got %v, want %v", got, want)
	}
}

// Many adds of many names, so blocks fill and segments merge.
func TestManyAddsNeverForget(t *testing.T) {
	h := open(t)
	rng := rand.New(rand.NewPCG(1, 2))
	var all []string
	for round := range 40 {
		batch := make([]string, 0, 5000)
		for i := range 5000 {
			batch = append(batch, fmt.Sprintf("name%d_%d_%d", round, i, rng.IntN(1000)))
		}
		if err := h.Add(batch); err != nil {
			t.Fatal(err)
		}
		all = append(all, batch...)
	}
	for _, k := range Kinds {
		segs, err := h.segments(k)
		if err != nil {
			t.Fatal(err)
		}
		if len(segs) > maxSegments {
			t.Errorf("%s has %d segments, want at most %d", k, len(segs), maxSegments)
		}
	}
	for i, ok := range seen(t, h, Exact, all...) {
		if !ok {
			t.Fatalf("forgot %q", all[i])
		}
	}
	fresh := make([]string, 20000)
	for i := range fresh {
		fresh[i] = fmt.Sprintf("other%d", i)
	}
	wrong := 0
	for _, ok := range seen(t, h, Exact, fresh...) {
		if ok {
			wrong++
		}
	}
	if wrong > 2 {
		t.Errorf("%d of %d new names wrongly seen", wrong, len(fresh))
	}
	s, err := h.Stats()
	if err != nil {
		t.Fatal(err)
	}
	if s.Names != int64(len(all)) {
		t.Errorf("Stats.Names = %d, want %d", s.Names, len(all))
	}
}

func TestImport(t *testing.T) {
	h := open(t)
	if err := h.Add([]string{"already.here1"}); err != nil {
		t.Fatal(err)
	}
	var in strings.Builder
	in.WriteString("# a comment\n\n")
	const n = 300_000
	for i := range n {
		fmt.Fprintf(&in, "  user.name%d  \n", i)
	}
	in.WriteString("no.newline.at.end") // a last line without \n
	lines, err := h.Import(strings.NewReader(in.String()))
	if err != nil {
		t.Fatal(err)
	}
	if lines != n+1 {
		t.Errorf("read %d lines, want %d", lines, n+1)
	}
	for _, k := range Kinds {
		// The new names are merged into one segment; the tiny one from
		// before stays apart until as much again is added.
		segs, _ := h.segments(k)
		if len(segs) > 2 {
			t.Errorf("%s: %d segments after import, want at most 2", k, len(segs))
		}
	}
	got := seen(t, h, Exact, "user.name0", "user.name299999", "no.newline.at.end", "already.here1", "user.name300000")
	if want := []bool{true, true, true, true, false}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	if got := seen(t, h, Digitless, "user.name"); !got[0] {
		t.Error("digitless user.name not seen")
	}
	if s, _ := h.Stats(); s.Names != n+2 {
		t.Errorf("Stats.Names = %d, want %d", s.Names, n+2)
	}
}

func TestBlockRoundTrip(t *testing.T) {
	rng := rand.New(rand.NewPCG(3, 4))
	for _, n := range []int{1, 2, 3, 100, blockLen, maxBlockLen} {
		for _, spread := range []uint64{1, 1000, 1 << keyBits} {
			keys := make([]uint64, 0, n)
			set := map[uint64]bool{}
			for len(set) < n {
				set[rng.Uint64N(max(spread, uint64(n)*2))] = true
			}
			for k := range set {
				keys = append(keys, k)
			}
			slices.Sort(keys)
			enc := encodeBlock(nil, keys)
			hdr, payload := parseBlock(t, enc)
			got, err := decodeBlock(nil, hdr, payload)
			if err != nil || !slices.Equal(got, keys) {
				t.Fatalf("n=%d spread=%d: round trip failed: %v", n, spread, err)
			}
			// Stopping early gives the keys up to the first at or above limit.
			limit := keys[len(keys)/2]
			part, err := decodeBlockUntil(nil, hdr, payload, limit)
			if err != nil || !slices.Equal(part, keys[:len(keys)/2+1]) {
				t.Fatalf("n=%d spread=%d: early stop gave %d keys, want %d: %v", n, spread, len(part), len(keys)/2+1, err)
			}
		}
	}
}

func parseBlock(t *testing.T, enc []byte) (blockHeader, []byte) {
	t.Helper()
	r := &segmentReader{r: bufioReader(enc)}
	hdr, payload, err := r.nextBlock()
	if err != nil {
		t.Fatal(err)
	}
	return hdr, payload
}

func TestSizePerName(t *testing.T) {
	h := open(t)
	names := make([]string, 1_000_000)
	for i := range names {
		names[i] = fmt.Sprintf("someone.%d", i)
	}
	if err := h.Add(names); err != nil {
		t.Fatal(err)
	}
	segs, _ := h.segments(Exact)
	per := float64(segs[0].size) / float64(len(names))
	t.Logf("%.2f bytes per name", per)
	// Gaps average 2^48/1e6 here, about 28 bits; at 7 billion names they
	// are about 15 bits, which is the 2 bytes the README promises.
	if per > 4 {
		t.Errorf("%.2f bytes per name, want under 4", per)
	}
}

func TestClear(t *testing.T) {
	dir := t.TempDir() + "/h"
	h, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	h.Add([]string{"a.name1"})
	if err := Clear(dir); err != nil {
		t.Fatal(err)
	}
	if err := Clear(dir); err != nil {
		t.Fatalf("clearing again: %v", err)
	}
	h, _ = Open(dir)
	if seen(t, h, Exact, "a.name1")[0] {
		t.Error("still seen after Clear")
	}
}

func bufioReader(b []byte) *bufio.Reader { return bufio.NewReader(bytes.NewReader(b)) }

// A damaged block is reported, never read as other keys.
func TestDamagedBlock(t *testing.T) {
	keys := []uint64{5, 90, 1000, 1 << 40}
	enc := encodeBlock(nil, keys)
	hdr, payload := parseBlock(t, enc)
	for i := range payload {
		bad := slices.Clone(payload)
		bad[i] ^= 0xff
		if got, err := decodeBlock(nil, hdr, bad); err == nil && !slices.Equal(got, keys) {
			t.Errorf("byte %d damaged: decoded %v without error", i, got)
		}
	}
	if _, err := decodeBlock(nil, hdr, payload[:len(payload)-1]); err == nil {
		t.Error("cut payload decoded without error")
	}
}

func TestRadixSort(t *testing.T) {
	rng := rand.New(rand.NewPCG(7, 8))
	a := make([]keyIndex, 100_000)
	for i := range a {
		a[i] = keyIndex{rng.Uint64N(1 << keyBits), uint32(i)}
		if i%10 == 0 {
			a[i].key = a[i/2].key // repeats
		}
	}
	want := slices.Clone(a)
	slices.SortStableFunc(want, func(x, y keyIndex) int { return compare(x.key, y.key) })
	if got := radixSort(a, make([]keyIndex, len(a))); !slices.Equal(got, want) {
		t.Error("radixSort differs from a stable sort")
	}
}

// AddFrom leaves the big segment alone and makes the new names findable.
func TestAddFromKeepsBigSegment(t *testing.T) {
	h := open(t)
	var big strings.Builder
	for i := range 200_000 {
		fmt.Fprintf(&big, "old.name%d\n", i)
	}
	if _, err := h.Import(strings.NewReader(big.String())); err != nil {
		t.Fatal(err)
	}
	before, _ := h.segments(Exact)
	var small strings.Builder
	for i := range 1000 {
		fmt.Fprintf(&small, "new.name%d\n", i)
	}
	if err := h.AddFrom(strings.NewReader(small.String())); err != nil {
		t.Fatal(err)
	}
	after, _ := h.segments(Exact)
	if !slices.ContainsFunc(after, func(s segment) bool { return s.path == before[0].path }) {
		t.Error("AddFrom rewrote the big segment")
	}
	got := seen(t, h, Exact, "old.name5", "new.name999", "other")
	if want := []bool{true, true, false}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	keys := []uint64{Key(Hash(Exact, "new.name3")), Key(Hash(Exact, "nobody"))}
	slices.Sort(keys)
	found, err := h.Find(Exact, keys, nil)
	if err != nil || len(found) != 1 || found[0] != Key(Hash(Exact, "new.name3")) {
		t.Errorf("Find = %v, %v", found, err)
	}
}

// ImportProgress reports how merging goes, ending at its total.
func TestImportProgress(t *testing.T) {
	h := open(t)
	var in strings.Builder
	for i := range 2_000_000 { // several runs per worker, so merging has work
		fmt.Fprintf(&in, "user.name%d\n", i)
	}
	var calls, last, total int64
	_, err := h.ImportProgress(strings.NewReader(in.String()), func(t0, done int64) {
		calls++
		if done < last {
			t.Errorf("progress went back from %d to %d", last, done)
		}
		last, total = done, t0
	})
	if err != nil {
		t.Fatal(err)
	}
	if calls < 2 || total <= 0 {
		t.Fatalf("%d calls, total %d", calls, total)
	}
	if last != total {
		t.Errorf("ended at %d of %d", last, total)
	}
}
