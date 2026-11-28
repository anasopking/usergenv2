package history

import (
	"bytes"
	"errors"
	"io"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"unsafe"
)

const (
	// importChunk is how many bytes of input a worker takes at a time.
	importChunk = 4 << 20
	// runKeys is how many keys of a kind a worker gathers before sorting
	// and saving them as a segment; it bounds memory to about
	// 2 × 8 × runKeys bytes per core.
	runKeys = 4 << 20
)

// Import remembers every username in r (one per line; blank lines and lines
// starting with # are skipped), using every CPU core. It is made for very
// large files: memory use stays small, and each name costs about 2 bytes
// on disk per kind of fingerprint. It returns how many lines it read.
func (h *History) Import(r io.Reader) (int64, error) {
	lines, _, err := h.read(r)
	if err != nil {
		return lines, err
	}
	// Workers save many small segments; merge them, with what the history
	// already held, into one per kind.
	for _, k := range Kinds {
		if err := h.mergeAll(k); err != nil {
			return lines, err
		}
	}
	return lines, nil
}

// AddFrom remembers every username in r, as Import does, but merges only
// the new names together, leaving the history's big segments as they are:
// adding a run's edits then costs time for those edits, not for the whole
// history.
func (h *History) AddFrom(r io.Reader) error {
	_, added, err := h.read(r)
	if err != nil {
		return err
	}
	for _, k := range Kinds {
		paths := added[k]
		for len(paths) > 1 {
			var next []string
			for i := 0; i < len(paths); i += mergeFanIn {
				group := paths[i:min(i+mergeFanIn, len(paths))]
				if len(group) == 1 {
					next = append(next, group[0])
					continue
				}
				var segs []segment
				for _, p := range group {
					segs = append(segs, segment{path: p})
				}
				path, err := h.mergeTo(k, segs)
				if err != nil {
					return err
				}
				next = append(next, path)
			}
			paths = next
		}
		if err := h.compact(k); err != nil {
			return err
		}
	}
	return nil
}

// read saves every username in r as new segments, unmerged, and returns how
// many lines it read and each kind's new segments.
func (h *History) read(r io.Reader) (int64, [len(kindDirs)][]string, error) {
	var added [len(kindDirs)][]string
	workers := runtime.GOMAXPROCS(0)
	chunks := make(chan []byte, workers)
	var lines atomic.Int64
	var wg sync.WaitGroup
	var mu sync.Mutex
	var firstErr error
	fail := func(err error) {
		mu.Lock()
		firstErr = cmpOr(firstErr, err)
		mu.Unlock()
	}
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var keys [len(kindDirs)][]uint64
			save := func(k Kind) {
				if len(keys[k]) == 0 {
					return
				}
				path, err := h.saveRun(k, keys[k])
				keys[k] = keys[k][:0]
				if err != nil {
					fail(err)
					return
				}
				mu.Lock()
				added[k] = append(added[k], path)
				mu.Unlock()
				keys[k] = keys[k][:0]
			}
			for chunk := range chunks {
				n := 0
				for len(chunk) > 0 {
					var line []byte
					if i := bytes.IndexByte(chunk, '\n'); i >= 0 {
						line, chunk = chunk[:i], chunk[i+1:]
					} else {
						line, chunk = chunk, nil
					}
					line = bytes.TrimSpace(line)
					if i := bytes.IndexByte(line, '@'); i >= 0 {
						line = line[:i] // john.smith@hotmail.com is remembered as john.smith
					}
					if len(line) == 0 || line[0] == '#' {
						continue
					}
					n++
					// The name is only hashed, never kept, so it needn't be copied.
					name := unsafe.String(unsafe.SliceData(line), len(line))
					for _, k := range Kinds {
						keys[k] = append(keys[k], key(Hash(k, name)))
						if len(keys[k]) == runKeys {
							save(k)
						}
					}
				}
				lines.Add(int64(n))
			}
			for _, k := range Kinds {
				save(k)
			}
		}()
	}

	var readErr error
	buf := make([]byte, 0, importChunk)
	for {
		chunk := make([]byte, importChunk)
		copy(chunk, buf)
		n, err := io.ReadFull(r, chunk[len(buf):])
		chunk = chunk[:len(buf)+n]
		buf = buf[:0]
		if err == nil {
			// Hand over whole lines only; keep the last partial one.
			if i := bytes.LastIndexByte(chunk, '\n'); i >= 0 {
				buf = append(buf, chunk[i+1:]...)
				chunk = chunk[:i+1]
			} else {
				readErr = errors.New("a line is longer than 4 MB; is this a list of usernames?")
				break
			}
		}
		if len(chunk) > 0 {
			chunks <- chunk
		}
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			break
		}
		if err != nil {
			readErr = err
			break
		}
	}
	close(chunks)
	wg.Wait()
	return lines.Load(), added, cmpOr(readErr, firstErr)
}

// saveRun sorts keys and saves them as a new segment of kind, without
// merging, returning its path.
func (h *History) saveRun(kind Kind, keys []uint64) (string, error) {
	slices.Sort(keys)
	keys = slices.Compact(keys)
	w, err := newSegmentWriter(filepath.Join(h.dir, kind.String()))
	if err != nil {
		return "", err
	}
	defer w.abort()
	for _, k := range keys {
		if err := w.add(k); err != nil {
			return "", err
		}
	}
	return w.finish()
}
