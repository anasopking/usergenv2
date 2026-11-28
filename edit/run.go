package edit

import (
	"bufio"
	"io"
	"math/rand/v2"
	"runtime"
	"sync/atomic"

	"github.com/anaassss/Project/markov"
)

// RunOptions controls Run.
type RunOptions struct {
	// Seen holds the keys (Options.Key) of usernames not to write again: the
	// input names, and edits written before. Run adds every edit it writes.
	Seen *Set
	Seed uint64

	// Limit, if above 0, stops Run once it has written that many edits.
	Limit int64

	// Skip, if non-nil, leaves out the username on line i (counting from 0,
	// as markov.ScanNames reads them).
	Skip func(i int) bool

	// Edited, if non-nil, is called with each username's line and how many
	// edits Edit made of it, before any are dropped as written already. It
	// is called from many goroutines, never twice for one line.
	Edited func(i, edits int)

	// Wrote, if non-nil, is called with the number of edits written so far,
	// after every batch of usernames.
	Wrote func(written int64)

	// New, if non-nil, is called with each edited username's line and how
	// many of its edits were written: those not in Seen. Lines left out by
	// Skip or the Limit get no call. It is called from one goroutine.
	New func(i, written int)

	// Key, if non-nil, is called with the key of every edit written.
	Key func(key uint64)

	// Batch is how many usernames a worker edits at a time; 0 means
	// batchSize. Fewer keep memory low when each makes thousands of edits.
	Batch int
}

// Run edits every username in in (see markov.ScanNames) and writes the
// edits that are not in opts.Seen to out, one per line, using all CPU
// cores. Output follows input order and, for a given seed and input, is the
// same on every run. Run returns the number of edits written.
func (e *Editor) Run(in io.Reader, out io.Writer, opts RunOptions) (int64, error) {
	type job struct {
		seq    uint64
		lines  []int    // each name's line
		names  []string // the names to edit
		counts []int    // how many edits each name made
		edits  []string
		hashes []uint64 // each edit's key, worked out on the worker's core
		done   chan struct{}
	}
	key := e.opts.Key
	if key == nil {
		key = markov.FoldHash
	}
	if opts.Seen == nil {
		opts.Seen = NewSet()
	}
	batch := opts.Batch
	if batch <= 0 {
		batch = batchSize
	}
	var stop atomic.Bool // the limit is reached: edit nothing more
	workers := runtime.GOMAXPROCS(0)
	work := make(chan *job, workers)
	ordered := make(chan *job, 2*workers)

	for range workers {
		go func() {
			for j := range work {
				if !stop.Load() {
					rng := rand.New(rand.NewPCG(opts.Seed, j.seq))
					j.counts = make([]int, len(j.names))
					for k, name := range j.names {
						before := len(j.edits)
						j.edits = e.Edit(rng, name, j.edits)
						j.counts[k] = len(j.edits) - before
						if opts.Edited != nil {
							opts.Edited(j.lines[k], j.counts[k])
						}
					}
					j.hashes = make([]uint64, len(j.edits))
					for i, ed := range j.edits {
						j.hashes[i] = key(ed)
					}
				}
				close(j.done)
			}
		}()
	}

	var scanErr error
	go func() {
		defer close(work)
		defer close(ordered)
		var seq uint64
		line := 0
		var j *job
		send := func() {
			ordered <- j
			work <- j
			seq++
			j = nil
		}
		scanErr = markov.ScanNames(in, func(name string) {
			defer func() { line++ }()
			name = markov.UserPart(name)
			if stop.Load() || opts.Skip != nil && opts.Skip(line) {
				return
			}
			if j == nil {
				j = &job{seq: seq, done: make(chan struct{})}
			}
			j.names = append(j.names, name)
			j.lines = append(j.lines, line)
			if len(j.names) == batch {
				send()
			}
		})
		if j != nil {
			send()
		}
	}()

	w := bufio.NewWriterSize(out, 1<<20)
	var written int64
	var writeErr error
	for j := range ordered {
		<-j.done
		i := 0 // the edit
	names:
		for k, count := range j.counts {
			fresh := 0
			for end := i + count; i < end; i++ {
				if writeErr != nil || opts.Limit > 0 && written >= opts.Limit {
					break names
				}
				h := j.hashes[i]
				if !opts.Seen.Add(h) {
					continue
				}
				w.WriteString(j.edits[i])
				if writeErr = w.WriteByte('\n'); writeErr == nil {
					written++
					fresh++
					if opts.Key != nil {
						opts.Key(h)
					}
				}
			}
			if opts.New != nil {
				opts.New(j.lines[k], fresh)
			}
		}
		if opts.Limit > 0 && written >= opts.Limit {
			stop.Store(true)
		}
		if opts.Wrote != nil {
			opts.Wrote(written)
		}
	}
	if err := w.Flush(); writeErr == nil {
		writeErr = err
	}
	if scanErr != nil {
		return written, scanErr
	}
	return written, writeErr
}

// Set is a set of 64-bit keys made to hold hundreds of millions in little
// memory: 4 to 8 bytes per key, a fifth of a map or less. A key's slot comes from
// its top bits and the slot keeps 32 of its other bits, so two keys are
// taken for one only if they share those bits and sit side by side in a
// table: about once in a billion lookups, which costs one edit. A full
// table is kept as it is, since it can't be rehashed without the bits it
// dropped, and a new table, as big as all before it, takes new keys. It is not safe for
// concurrent use.
type Set struct {
	full []*setTable // tables filled up, smallest first
	cur  *setTable
	n    int
}

type setTable struct {
	slots []uint32 // 0 marks an empty slot
	n     int
	shift uint
}

// NewSet returns an empty Set.
func NewSet() *Set { return NewSetSize(0) }

// NewSetSize returns an empty Set with room for n keys before it needs
// another table.
func NewSetSize(n int) *Set { return &Set{cur: newSetTable(n)} }

func newSetTable(n int) *setTable {
	size, bits := 1024, uint(10)
	for 7*size < 8*n { // at most 7/8 full
		size, bits = 2*size, bits+1
	}
	return &setTable{slots: make([]uint32, size), shift: 64 - bits}
}

// Len reports how many keys s holds.
func (s *Set) Len() int { return s.n }

// Add adds k, reporting false if it was there already.
func (s *Set) Add(k uint64) bool {
	k = mix64(k)
	f := uint32(k) | 1 // the bits a slot keeps; never 0, which marks empty
	if 8*(s.cur.n+1) > 7*len(s.cur.slots) {
		// Set the full table aside first, so k is looked for in it too. The
		// new one holds as many keys as all before it, so there stay few.
		s.full = append(s.full, s.cur)
		s.cur = newSetTable(s.n)
	}
	for _, t := range s.full {
		if t.has(k, f) {
			return false
		}
	}
	if !s.cur.add(k, f) {
		return false
	}
	s.n++
	return true
}

func (t *setTable) has(k uint64, f uint32) bool {
	mask := uint64(len(t.slots) - 1)
	for i := k >> t.shift; ; i = (i + 1) & mask {
		switch t.slots[i] {
		case f:
			return true
		case 0:
			return false
		}
	}
}

func (t *setTable) add(k uint64, f uint32) bool {
	mask := uint64(len(t.slots) - 1)
	for i := k >> t.shift; ; i = (i + 1) & mask {
		switch t.slots[i] {
		case f:
			return false
		case 0:
			t.slots[i] = f
			t.n++
			return true
		}
	}
}

// mix64 spreads k's bits, so keys that differ in few bits get far apart
// slots and different fingerprints.
func mix64(k uint64) uint64 {
	k ^= k >> 31
	k *= 0x7fb5d329728ea185
	k ^= k >> 27
	k *= 0x81dadef4bc2dd44d
	k ^= k >> 33
	return k
}
