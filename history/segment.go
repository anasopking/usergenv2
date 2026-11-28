package history

import (
	"bufio"
	"container/heap"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"math/bits"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
)

// A segment file is the magic string followed by blocks of up to blockLen
// strictly increasing keys. Each block is
//
//	uvarint count, uvarint first key, uvarint last key, byte k,
//	uvarint payload length, payload
//
// where the payload Rice-codes, with parameter k, each gap between
// consecutive keys less one. Blocks say which keys they cover, so a lookup
// skips the blocks it doesn't need and decodes the rest on every core.
const (
	segmentMagic = "UGHIST1\n"
	// blockLen is how many keys a block holds. Small blocks let a lookup
	// skip most of them; at 4096 the headers still cost under 1%.
	blockLen = 1 << 12
	// maxBlockLen is the largest block read, as earlier versions wrote.
	maxBlockLen = 1 << 16
	maxPayload  = 64 << 20 // far above what a block of maxBlockLen keys needs
)

var errCorrupt = errors.New("history file is damaged")

type blockHeader struct {
	count       uint64
	first, last uint64
	k           uint
}

// segmentWriter writes a new segment file. Keys must be added in strictly
// increasing order.
type segmentWriter struct {
	dir   string
	f     *os.File
	w     *bufio.Writer
	block []uint64
	count uint64
	last  uint64
	buf   []byte
	done  bool
}

func newSegmentWriter(dir string) (*segmentWriter, error) {
	f, err := os.CreateTemp(dir, ".seg-*.tmp")
	if err != nil {
		return nil, err
	}
	w := &segmentWriter{dir: dir, f: f, w: bufio.NewWriterSize(f, 1<<20), block: make([]uint64, 0, blockLen)}
	_, err = w.w.WriteString(segmentMagic)
	return w, err
}

func (w *segmentWriter) add(k uint64) error {
	if w.count > 0 && k <= w.last {
		return fmt.Errorf("history: keys out of order")
	}
	w.block = append(w.block, k)
	w.count++
	w.last = k
	if len(w.block) == blockLen {
		return w.flushBlock()
	}
	return nil
}

func (w *segmentWriter) flushBlock() error {
	if len(w.block) == 0 {
		return nil
	}
	w.buf = encodeBlock(w.buf[:0], w.block)
	w.block = w.block[:0]
	_, err := w.w.Write(w.buf)
	return err
}

// finish completes the file and gives it its final name, returned.
func (w *segmentWriter) finish() (string, error) {
	if err := w.flushBlock(); err != nil {
		return "", err
	}
	if err := w.w.Flush(); err != nil {
		return "", err
	}
	if err := w.f.Sync(); err != nil {
		return "", err
	}
	if err := w.f.Close(); err != nil {
		return "", err
	}
	tmp := w.f.Name()
	unique := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(tmp), ".seg-"), ".tmp")
	path := filepath.Join(w.dir, segmentName(w.count, unique))
	if err := os.Rename(tmp, path); err != nil {
		return "", err
	}
	w.done = true
	return path, nil
}

// abort deletes the file unless finish succeeded.
func (w *segmentWriter) abort() {
	if !w.done {
		w.f.Close()
		os.Remove(w.f.Name())
	}
}

// encodeBlock appends the encoding of keys, which are strictly increasing,
// to dst.
func encodeBlock(dst []byte, keys []uint64) []byte {
	n := len(keys)
	var k uint
	if n > 1 {
		if mean := (keys[n-1] - keys[0]) / uint64(n-1); mean > 1 {
			k = uint(bits.Len64(mean) - 1)
		}
	}
	var bw bitWriter
	for i := 1; i < n; i++ {
		gap := keys[i] - keys[i-1] - 1
		bw.unary(gap >> k)
		bw.write(gap&(1<<k-1), k)
	}
	payload := bw.finish()

	dst = binary.AppendUvarint(dst, uint64(n))
	dst = binary.AppendUvarint(dst, keys[0])
	dst = binary.AppendUvarint(dst, keys[n-1])
	dst = append(dst, byte(k))
	dst = binary.AppendUvarint(dst, uint64(len(payload)))
	return append(dst, payload...)
}

// decodeBlock decodes a block's keys into dst[:0].
func decodeBlock(dst []uint64, hdr blockHeader, payload []byte) ([]uint64, error) {
	return decodeBlockUntil(dst, hdr, payload, math.MaxUint64)
}

// decodeBlockUntil decodes a block's keys into dst[:0], stopping after the
// first key at or above limit: a lookup needs no keys past the last one it
// looks for. The bit reading is written out here, as this loop is where
// checking a large history spends its time.
func decodeBlockUntil(dst []uint64, hdr blockHeader, payload []byte, limit uint64) ([]uint64, error) {
	dst = append(dst[:0], hdr.first)
	prev, k := hdr.first, hdr.k
	mask := uint64(1)<<k - 1
	var acc uint64 // bits not yet used, least significant first
	var n uint     // how many
	pos := 0
	refill := func() {
		if take := (64 - n) / 8; pos+8 <= len(payload) && take > 0 {
			v := binary.LittleEndian.Uint64(payload[pos:])
			if take < 8 {
				v &= 1<<(8*take) - 1 // whole bytes only, so bits above n stay zero
			}
			acc |= v << n
			pos += int(take)
			n += 8 * take
			return
		}
		for n <= 56 && pos < len(payload) {
			acc |= uint64(payload[pos]) << n
			pos++
			n += 8
		}
	}
	for i := uint64(1); i < hdr.count && prev < limit; i++ {
		if n < 57 {
			refill()
		}
		var q uint64 // the gap's high part, in unary: q zeros, then a one
		for acc == 0 {
			if pos == len(payload) {
				return nil, errCorrupt
			}
			q += uint64(n)
			n = 0
			refill()
		}
		tz := uint(bits.TrailingZeros64(acc))
		q += uint64(tz)
		acc >>= tz + 1
		n -= tz + 1
		if n < k {
			refill()
			if n < k {
				return nil, errCorrupt
			}
		}
		if q > 1<<keyBits {
			return nil, errCorrupt
		}
		prev += q<<k | acc&mask + 1
		acc >>= k
		n -= k
		dst = append(dst, prev)
	}
	if uint64(len(dst)) == hdr.count && prev != hdr.last {
		return nil, errCorrupt
	}
	return dst, nil
}

// bitWriter packs bits least significant first.
type bitWriter struct {
	buf []byte
	acc uint64
	n   uint
}

// write appends the low nb bits of v; nb is at most 56.
func (w *bitWriter) write(v uint64, nb uint) {
	w.acc |= v << w.n
	w.n += nb
	for w.n >= 8 {
		w.buf = append(w.buf, byte(w.acc))
		w.acc >>= 8
		w.n -= 8
	}
}

// unary appends q zero bits and a one.
func (w *bitWriter) unary(q uint64) {
	for q >= 48 {
		w.write(0, 48)
		q -= 48
	}
	w.write(1<<q, uint(q)+1)
}

func (w *bitWriter) finish() []byte {
	if w.n > 0 {
		w.buf = append(w.buf, byte(w.acc))
	}
	return w.buf
}

// segmentReader reads a segment's blocks in order.
type segmentReader struct {
	f    *os.File
	r    *bufio.Reader
	buf  []byte // the last payload read
	keys []uint64
	i    int
}

func openSegment(path string) (*segmentReader, error) { return openSegmentCounted(path, nil) }

// openSegmentCounted is openSegment, counting every byte read in c.
func openSegmentCounted(path string, c *mergeCounter) (*segmentReader, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	var src io.Reader = f
	if c != nil {
		src = countedReader{f, c}
	}
	r := &segmentReader{f: f, r: bufio.NewReaderSize(src, 1<<20)}
	magic := make([]byte, len(segmentMagic))
	if _, err := io.ReadFull(r.r, magic); err != nil || string(magic) != segmentMagic {
		f.Close()
		return nil, fmt.Errorf("%s: %w", path, errCorrupt)
	}
	return r, nil
}

func (r *segmentReader) close() { r.f.Close() }

// mergeCounter counts the bytes merges read, for a progress bar.
type mergeCounter struct {
	read atomic.Int64
	fn   func(read int64)
}

type countedReader struct {
	r io.Reader
	c *mergeCounter
}

func (c countedReader) Read(b []byte) (int, error) {
	n, err := c.r.Read(b)
	if done := c.c.read.Add(int64(n)); c.c.fn != nil {
		c.c.fn(done)
	}
	return n, err
}

// nextHeader reads the next block's header, returning io.EOF after the
// last block. Its payload must then be read with payload or skip.
func (r *segmentReader) nextHeader() (blockHeader, uint64, error) {
	var hdr blockHeader
	count, err := binary.ReadUvarint(r.r)
	if err == io.EOF {
		return hdr, 0, io.EOF
	}
	if err != nil {
		return hdr, 0, err
	}
	first, err1 := binary.ReadUvarint(r.r)
	last, err2 := binary.ReadUvarint(r.r)
	k, err3 := r.r.ReadByte()
	size, err4 := binary.ReadUvarint(r.r)
	if err := errors.Join(err1, err2, err3, err4); err != nil {
		return hdr, 0, errCorrupt
	}
	if count == 0 || count > maxBlockLen || k >= keyBits || size > maxPayload || last < first {
		return hdr, 0, errCorrupt
	}
	return blockHeader{count, first, last, uint(k)}, size, nil
}

// payload reads a block's payload of size bytes. It is valid until the next
// call.
func (r *segmentReader) payload(size uint64) ([]byte, error) {
	r.buf = slices.Grow(r.buf[:0], int(size))[:size]
	if _, err := io.ReadFull(r.r, r.buf); err != nil {
		return nil, errCorrupt
	}
	return r.buf, nil
}

// skip passes over a block's payload of size bytes.
func (r *segmentReader) skip(size uint64) error {
	if _, err := r.r.Discard(int(size)); err != nil {
		return errCorrupt
	}
	return nil
}

// nextBlock reads the next block's header and payload, returning io.EOF
// after the last. The payload is valid until the next call.
func (r *segmentReader) nextBlock() (blockHeader, []byte, error) {
	hdr, size, err := r.nextHeader()
	if err != nil {
		return hdr, nil, err
	}
	payload, err := r.payload(size)
	return hdr, payload, err
}

// next returns the segment's next key, or false after the last.
func (r *segmentReader) next() (uint64, bool, error) {
	for r.i == len(r.keys) {
		hdr, payload, err := r.nextBlock()
		if err == io.EOF {
			return 0, false, nil
		}
		if err != nil {
			return 0, false, err
		}
		if r.keys, err = decodeBlock(r.keys, hdr, payload); err != nil {
			return 0, false, err
		}
		r.i = 0
	}
	k := r.keys[r.i]
	r.i++
	return k, true, nil
}

// mergeInto writes every key of readers to w once, in order.
func mergeInto(w *segmentWriter, readers []*segmentReader) error {
	h := &keyHeap{}
	for _, r := range readers {
		k, ok, err := r.next()
		if err != nil {
			return err
		}
		if ok {
			h.items = append(h.items, heapItem{k, r})
		}
	}
	heap.Init(h)
	written := false
	var last uint64
	for len(h.items) > 0 {
		top := &h.items[0]
		if !written || top.key != last {
			if err := w.add(top.key); err != nil {
				return err
			}
			last, written = top.key, true
		}
		k, ok, err := top.r.next()
		if err != nil {
			return err
		}
		if ok {
			top.key = k
			heap.Fix(h, 0)
		} else {
			heap.Pop(h)
		}
	}
	return nil
}

type heapItem struct {
	key uint64
	r   *segmentReader
}

type keyHeap struct{ items []heapItem }

func (h *keyHeap) Len() int           { return len(h.items) }
func (h *keyHeap) Less(i, j int) bool { return h.items[i].key < h.items[j].key }
func (h *keyHeap) Swap(i, j int)      { h.items[i], h.items[j] = h.items[j], h.items[i] }
func (h *keyHeap) Push(x any)         { h.items = append(h.items, x.(heapItem)) }
func (h *keyHeap) Pop() any {
	x := h.items[len(h.items)-1]
	h.items = h.items[:len(h.items)-1]
	return x
}

// contains reports which of keys (sorted, without repeats) kind's history
// holds. It reads each segment once, decoding on every core only the
// blocks that could hold one of keys.
func (h *History) contains(kind Kind, keys []uint64, progress func(int64)) ([]bool, error) {
	found := make([]bool, len(keys))
	if len(keys) == 0 {
		return found, nil
	}
	segs, err := h.segments(kind)
	if err != nil {
		return nil, err
	}
	var read int64
	for _, seg := range segs {
		if err := scanSegment(seg.path, keys, found); err != nil {
			return nil, err
		}
		if read += seg.size; progress != nil {
			progress(read)
		}
	}
	return found, nil
}

type scanJob struct {
	hdr     blockHeader
	payload []byte
	lo, hi  int // keys[lo:hi] are those in the block's range
}

// scanSegment sets found[i] for each of keys in the segment at path. Blocks
// cover disjoint ranges, so workers never set the same found[i].
func scanSegment(path string, keys []uint64, found []bool) error {
	r, err := openSegment(path)
	if err != nil {
		return err
	}
	defer r.close()

	lo0 := 0 // blocks come in order, so each search starts where the last ended
	workers := runtime.GOMAXPROCS(0)
	jobs := make(chan scanJob, 2*workers)
	var wg sync.WaitGroup
	var mu sync.Mutex
	var firstErr error
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var block []uint64
			for job := range jobs {
				var err error
				if block, err = decodeBlockUntil(block, job.hdr, job.payload, keys[job.hi-1]); err != nil {
					mu.Lock()
					firstErr = cmpOr(firstErr, fmt.Errorf("%s: %w", path, err))
					mu.Unlock()
					continue
				}
				i, j := job.lo, 0
				for i < job.hi && j < len(block) {
					switch {
					case keys[i] < block[j]:
						i++
					case keys[i] > block[j]:
						j++
					default:
						found[i] = true
						i++
						j++
					}
				}
			}
		}()
	}

	var readErr error
	for {
		hdr, size, err := r.nextHeader()
		if err == io.EOF {
			break
		}
		if err == nil {
			lo, _ := slices.BinarySearch(keys[lo0:], hdr.first)
			lo += lo0
			if lo == len(keys) || keys[lo] > hdr.last {
				err = r.skip(size) // no key in this block's range
			} else {
				hi, _ := slices.BinarySearch(keys[lo:], hdr.last+1)
				var payload []byte
				if payload, err = r.payload(size); err == nil {
					jobs <- scanJob{hdr, slices.Clone(payload), lo, lo + hi}
				}
			}
			lo0 = lo
		}
		if err != nil {
			readErr = fmt.Errorf("%s: %w", path, err)
			break
		}
	}
	close(jobs)
	wg.Wait()
	return cmpOr(readErr, firstErr)
}

func cmpOr(a, b error) error {
	if a != nil {
		return a
	}
	return b
}
