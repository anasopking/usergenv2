// Package history remembers every username usergen has given out, so later
// edits and generated names never repeat one, across any number of runs.
//
// It keeps a fingerprint of each name rather than the name itself, sorted
// and compressed to about 2 bytes each, so billions of names fit in a few
// gigabytes. Checking reads the history from disk in one pass, so memory
// use stays small however large it grows.
//
// Two kinds of fingerprint are kept for every name, so either way of
// judging repeats can be chosen at any time:
//
//   - Exact: the name itself, ignoring case. john.smith92 and john.smith93
//     are different names.
//   - Digitless: the name with its digits taken out. john.smith92,
//     john.smith93 and john.smith are the same name.
//
// A fingerprint never misses a name given before. Very rarely (about once
// in 40,000 names when the history holds 7 billion, less when it holds
// fewer) two names share a fingerprint, and a new name is then skipped as
// if it had been given.
package history

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Kind is a way of judging whether two names are the same.
type Kind int

const (
	Exact     Kind = iota // the whole name, ignoring case
	Digitless             // the name without its digits
)

var kindDirs = [...]string{"exact", "digitless"}

// Kinds lists every kind of fingerprint the history keeps.
var Kinds = []Kind{Exact, Digitless}

func (k Kind) String() string { return kindDirs[k] }

// keyBits is how many bits of each fingerprint are stored. 48 bits keep
// collisions rare (see the package comment) at about 2 bytes per name.
const keyBits = 48

// Hash returns name's 64-bit fingerprint of the given kind. Names that are
// the same under kind have the same hash.
func Hash(kind Kind, name string) uint64 {
	if kind == Digitless {
		return digitlessHash(name)
	}
	return exactHash(name)
}

// key is the part of a hash the history stores.
func key(h uint64) uint64 { return h >> (64 - keyBits) }

// Key is the part of a hash (from Hash) that the history stores and Find
// looks for.
func Key(h uint64) uint64 { return key(h) }

// Find returns which of keys (from Key, sorted and without repeats) kind's
// history holds, sorted. It reads the history once; progress, if non-nil,
// is called with the bytes read so far.
func (h *History) Find(kind Kind, keys []uint64, progress func(read int64)) ([]uint64, error) {
	found, err := h.contains(kind, keys, progress)
	if err != nil {
		return nil, err
	}
	var out []uint64
	for i, ok := range found {
		if ok {
			out = append(out, keys[i])
		}
	}
	return out, nil
}

// Bytes reports how many bytes of history Find reads for kind.
func (h *History) Bytes(kind Kind) (int64, error) {
	segs, err := h.segments(kind)
	var n int64
	for _, s := range segs {
		n += s.size
	}
	return n, err
}

const (
	fnvOffset = 14695981039346656037
	fnvPrime  = 1099511628211
)

func exactHash(name string) uint64 {
	h := uint64(fnvOffset)
	for i := 0; i < len(name); i++ {
		c := name[i]
		if c >= utf8.RuneSelf {
			return hashBytes([]byte(strings.ToLower(name)))
		}
		if 'A' <= c && c <= 'Z' {
			c += 'a' - 'A'
		}
		h = (h ^ uint64(c)) * fnvPrime
	}
	return mix(h)
}

func isSep(c byte) bool { return c == '_' || c == '-' || c == '.' }

// digitlessHash hashes name lowercased, without digits, with the separators
// left side by side merged and those left at either end dropped, so
// john_92.smith, john.smith92 and John.Smith hash alike.
func digitlessHash(name string) uint64 {
	var buf [64]byte
	b := buf[:0]
	for i := 0; i < len(name); i++ {
		c := name[i]
		switch {
		case c >= utf8.RuneSelf:
			return digitlessSlow(name)
		case '0' <= c && c <= '9':
			continue
		case isSep(c):
			if len(b) == 0 || isSep(b[len(b)-1]) {
				continue
			}
		case 'A' <= c && c <= 'Z':
			c += 'a' - 'A'
		}
		b = append(b, c)
	}
	for len(b) > 0 && isSep(b[len(b)-1]) {
		b = b[:len(b)-1]
	}
	return hashBytes(b)
}

func digitlessSlow(name string) uint64 {
	var b []byte
	for _, r := range strings.ToLower(name) {
		switch {
		case unicode.IsDigit(r):
			continue
		case r < utf8.RuneSelf && isSep(byte(r)):
			if len(b) == 0 || isSep(b[len(b)-1]) {
				continue
			}
		}
		b = utf8.AppendRune(b, r)
	}
	for len(b) > 0 && isSep(b[len(b)-1]) {
		b = b[:len(b)-1]
	}
	return hashBytes(b)
}

func hashBytes(b []byte) uint64 {
	h := uint64(fnvOffset)
	for _, c := range b {
		h = (h ^ uint64(c)) * fnvPrime
	}
	return mix(h)
}

// mix spreads FNV's bits (MurmurHash3's finalizer) so the top bits, which
// the history stores, depend on every character.
func mix(h uint64) uint64 {
	h ^= h >> 33
	h *= 0xff51afd7ed558ccd
	h ^= h >> 33
	h *= 0xc4ceb9fe1a85ec53
	h ^= h >> 33
	return h
}

// History is a history saved in a directory. Only one program should
// change a history at a time.
type History struct {
	dir string
}

// Open opens the history in dir, creating it if it does not exist.
func Open(dir string) (*History, error) {
	for _, k := range Kinds {
		if err := os.MkdirAll(filepath.Join(dir, k.String()), 0o755); err != nil {
			return nil, err
		}
	}
	return &History{dir: dir}, nil
}

// Dir is the directory the history is saved in.
func (h *History) Dir() string { return h.dir }

// Clear deletes the history in dir. It is not an error if there is none.
func Clear(dir string) error {
	for _, k := range Kinds {
		if err := os.RemoveAll(filepath.Join(dir, k.String())); err != nil {
			return err
		}
	}
	err := os.Remove(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// segment is one sorted, compressed file of keys. A history of one kind is
// all the keys in its segments.
type segment struct {
	path  string
	count uint64 // keys in the file
	size  int64  // bytes
}

// segments lists the segment files of kind.
func (h *History) segments(kind Kind) ([]segment, error) {
	dir := filepath.Join(h.dir, kind.String())
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var segs []segment
	for _, e := range entries {
		count, ok := segmentCount(e.Name())
		if !ok {
			continue
		}
		info, err := e.Info()
		if err != nil {
			return nil, err
		}
		segs = append(segs, segment{filepath.Join(dir, e.Name()), count, info.Size()})
	}
	slices.SortFunc(segs, func(a, b segment) int {
		if a.count != b.count {
			return compare(a.count, b.count)
		}
		return strings.Compare(a.path, b.path)
	})
	return segs, nil
}

func compare(a, b uint64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// Segment files are named n<count>-<unique>.seg.
func segmentName(count uint64, unique string) string {
	return fmt.Sprintf("n%d-%s.seg", count, unique)
}

func segmentCount(name string) (uint64, bool) {
	rest, ok := strings.CutPrefix(name, "n")
	if !ok || !strings.HasSuffix(name, ".seg") {
		return 0, false
	}
	num, _, ok := strings.Cut(rest, "-")
	if !ok {
		return 0, false
	}
	n, err := strconv.ParseUint(num, 10, 64)
	return n, err == nil
}

// Stats says how much a history holds.
type Stats struct {
	Names int64 // names remembered, counted by their Exact fingerprint
	Bytes int64 // size on disk, both kinds together
}

// Stats reports how much the history holds.
func (h *History) Stats() (Stats, error) {
	var s Stats
	for _, k := range Kinds {
		segs, err := h.segments(k)
		if err != nil {
			return s, err
		}
		for _, seg := range segs {
			if k == Exact {
				s.Names += int64(seg.count)
			}
			s.Bytes += seg.size
		}
	}
	return s, nil
}

// Seen reports, for each hash of kind (from Hash), whether a name with that
// fingerprint was given before. progress, if non-nil, is called with the
// bytes of history read so far.
func (h *History) Seen(kind Kind, hashes []uint64, progress func(read int64)) ([]bool, error) {
	// Sort the keys, remembering where each came from, so the answers can be
	// put back in the caller's order without searching.
	pairs := make([]keyIndex, len(hashes))
	for i, x := range hashes {
		pairs[i] = keyIndex{key(x), uint32(i)}
	}
	pairs = radixSort(pairs, make([]keyIndex, len(pairs)))
	unique := make([]uint64, 0, len(pairs))
	for i, p := range pairs {
		if i == 0 || p.key != pairs[i-1].key {
			unique = append(unique, p.key)
		}
	}

	found, err := h.contains(kind, unique, progress)
	if err != nil {
		return nil, err
	}
	seen := make([]bool, len(hashes))
	u := -1
	for i, p := range pairs {
		if i == 0 || p.key != pairs[i-1].key {
			u++
		}
		seen[p.i] = found[u]
	}
	return seen, nil
}

// keyIndex is a key and where it was in the caller's list.
type keyIndex struct {
	key uint64
	i   uint32
}

// radixSort sorts a by key, which is under 2^keyBits, using tmp (as long as
// a) for scratch, and returns the sorted slice: a or tmp. It takes three
// passes of 16 bits, far faster than comparing for millions of keys.
func radixSort(a, tmp []keyIndex) []keyIndex {
	var counts [1 << 16]int
	for shift := uint(0); shift < keyBits; shift += 16 {
		clear(counts[:])
		for _, p := range a {
			counts[p.key>>shift&0xffff]++
		}
		sum := 0
		for i, c := range counts {
			counts[i] = sum
			sum += c
		}
		for _, p := range a {
			d := p.key >> shift & 0xffff
			tmp[counts[d]] = p
			counts[d]++
		}
		a, tmp = tmp, a
	}
	return a
}

// Add remembers names, under every kind of fingerprint.
func (h *History) Add(names []string) error {
	for _, k := range Kinds {
		keys := make([]uint64, len(names))
		for i, name := range names {
			keys[i] = key(Hash(k, name))
		}
		if err := h.addKeys(k, keys); err != nil {
			return err
		}
	}
	return nil
}

// addKeys adds keys (in any order, with repeats) to kind's history as a new
// segment, then merges segments so there stay few of them.
func (h *History) addKeys(kind Kind, keys []uint64) error {
	slices.Sort(keys)
	keys = slices.Compact(keys)
	if len(keys) == 0 {
		return nil
	}
	w, err := newSegmentWriter(filepath.Join(h.dir, kind.String()))
	if err != nil {
		return err
	}
	defer w.abort()
	for _, k := range keys {
		if err := w.add(k); err != nil {
			return err
		}
	}
	if _, err := w.finish(); err != nil {
		return err
	}
	return h.compact(kind, nil)
}

// maxSegments is how many segments a kind may have before the smallest are
// merged regardless of size.
const maxSegments = 16

// compact merges the two smallest segments while they are about the same
// size, or while there are too many. Big segments are thus rewritten only
// when as much again has been added, so adding stays fast.
func (h *History) compact(kind Kind, c *mergeCounter) error {
	for {
		segs, err := h.segments(kind)
		if err != nil {
			return err
		}
		if !needsMerge(segs) {
			return nil
		}
		if err := h.merge(kind, segs[:2], c); err != nil {
			return err
		}
	}
}

// needsMerge reports whether compact would merge segs' two smallest.
func needsMerge(segs []segment) bool {
	return len(segs) >= 2 && (len(segs) > maxSegments || segs[1].count <= 2*segs[0].count)
}

// compactBytes is how many bytes compact would read from segs: it plays
// out the merges compact would make, without making them.
func compactBytes(segs []segment) int64 {
	segs = slices.Clone(segs)
	var read int64
	for needsMerge(segs) {
		merged := segment{count: segs[0].count + segs[1].count, size: segs[0].size + segs[1].size}
		read += merged.size
		segs = append(segs[2:], merged)
		slices.SortFunc(segs, func(a, b segment) int { return compare(a.count, b.count) })
	}
	return read
}

// mergeFanIn is how many segments are merged at once.
const mergeFanIn = 64

// merge replaces segs with one segment holding all their keys once.
func (h *History) merge(kind Kind, segs []segment, c *mergeCounter) error {
	_, err := h.mergeTo(kind, segs, c)
	return err
}

// mergeTo is merge, returning the new segment's path. c, if not nil, counts
// the bytes read.
func (h *History) mergeTo(kind Kind, segs []segment, c *mergeCounter) (string, error) {
	readers := make([]*segmentReader, 0, len(segs))
	defer func() {
		for _, r := range readers {
			r.close()
		}
	}()
	for _, s := range segs {
		r, err := openSegmentCounted(s.path, c)
		if err != nil {
			return "", err
		}
		readers = append(readers, r)
	}
	w, err := newSegmentWriter(filepath.Join(h.dir, kind.String()))
	if err != nil {
		return "", err
	}
	defer w.abort()
	if err := mergeInto(w, readers); err != nil {
		return "", err
	}
	path, err := w.finish()
	if err != nil {
		return "", err
	}
	for _, r := range readers {
		r.close()
	}
	readers = nil
	for _, s := range segs {
		if err := os.Remove(s.path); err != nil {
			return "", err
		}
	}
	return path, nil
}
