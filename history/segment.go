package history

import (
	"bufio"
	"container/heap"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math/bits"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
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
	blockLen     = 1 << 16
	maxPayload   = 64 << 20 // far above what a block of blockLen keys needs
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
	dst = append(dst[:0], hdr.first)
	br := bitReader{buf: payload}
	prev := hdr.first
	for i := uint64(1); i < hdr.count; i++ {
		q, ok := br.unary()
		if !ok || q > 1<<keyBits {
			return nil, errCorrupt
		}
		prev += q<<hdr.k | br.read(hdr.k) + 1
		dst = append(dst, prev)
	}
	if prev != hdr.last || br.bad {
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

type bitReader struct {
	buf []byte
	pos int
	acc uint64
	n   uint
	bad bool // read past the end
}

func (r *bitReader) refill() {
	for r.n <= 56 && r.pos < len(r.buf) {
		r.acc |= uint64(r.buf[r.pos]) << r.n
		r.pos++
		r.n += 8
	}
}

func (r *bitReader) read(nb uint) uint64 {
	if nb == 0 {
		return 0
	}
	if r.n < nb {
		r.refill()
		if r.n < nb {
			r.bad = true
			return 0
		}
	}
	v := r.acc & (1<<nb - 1)
	r.acc >>= nb
	r.n -= nb
	return v
}

// unary reads zero bits up to a one, returning how many zeros.
func (r *bitReader) unary() (uint64, bool) {
	var q uint64
	for {
		if r.n == 0 {
			r.refill()
			if r.n == 0 {
				r.bad = true
				return 0, false
			}
		}
		if r.acc == 0 {
			q += uint64(r.n)
			r.n = 0
			continue
		}
		tz := uint(bits.TrailingZeros64(r.acc))
		r.acc >>= tz + 1
		r.n -= tz + 1
		return q + uint64(tz), true
	}
}

// segmentReader reads a segment's blocks in order.
type segmentReader struct {
	f       *os.File
	r       *bufio.Reader
	payload []byte
	keys    []uint64
	i       int
}

func openSegment(path string) (*segmentReader, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	r := &segmentReader{f: f, r: bufio.NewReaderSize(f, 1<<20)}
	magic := make([]byte, len(segmentMagic))
	if _, err := io.ReadFull(r.r, magic); err != nil || string(magic) != segmentMagic {
		f.Close()
		return nil, fmt.Errorf("%s: %w", path, errCorrupt)
	}
	return r, nil
}

func (r *segmentReader) close() { r.f.Close() }

// nextBlock reads the next block's header and payload, returning io.EOF
// after the last. The payload is valid until the next call.
func (r *segmentReader) nextBlock() (blockHeader, []byte, error) {
	var hdr blockHeader
	count, err := binary.ReadUvarint(r.r)
	if err == io.EOF {
		return hdr, nil, io.EOF
	}
	if err != nil {
		return hdr, nil, err
	}
	first, err1 := binary.ReadUvarint(r.r)
	last, err2 := binary.ReadUvarint(r.r)
	k, err3 := r.r.ReadByte()
	size, err4 := binary.ReadUvarint(r.r)
	if err := errors.Join(err1, err2, err3, err4); err != nil {
		return hdr, nil, errCorrupt
	}
	if count == 0 || count > blockLen || k >= keyBits || size > maxPayload || last < first {
		return hdr, nil, errCorrupt
	}
	r.payload = slices.Grow(r.payload[:0], int(size))[:size]
	if _, err := io.ReadFull(r.r, r.payload); err != nil {
		return hdr, nil, errCorrupt
	}
	return blockHeader{count, first, last, uint(k)}, r.payload, nil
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
	lo      int // first index of keys at or above hdr.first
}

// scanSegment sets found[i] for each of keys in the segment at path. Blocks
// cover disjoint ranges, so workers never set the same found[i].
func scanSegment(path string, keys []uint64, found []bool) error {
	r, err := openSegment(path)
	if err != nil {
		return err
	}
	defer r.close()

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
				if block, err = decodeBlock(block, job.hdr, job.payload); err != nil {
					mu.Lock()
					firstErr = cmpOr(firstErr, fmt.Errorf("%s: %w", path, err))
					mu.Unlock()
					continue
				}
				i, j := job.lo, 0
				for i < len(keys) && keys[i] <= job.hdr.last && j < len(block) {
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
		hdr, payload, err := r.nextBlock()
		if err == io.EOF {
			break
		}
		if err != nil {
			readErr = fmt.Errorf("%s: %w", path, err)
			break
		}
		lo, _ := slices.BinarySearch(keys, hdr.first)
		if lo == len(keys) || keys[lo] > hdr.last {
			continue // no key in this block's range
		}
		jobs <- scanJob{hdr, slices.Clone(payload), lo}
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
