package main

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"strings"
	"unicode"
)

// How Edit writes the usernames it saves.

const defaultSuffix = "@hotmail.com"

// saveOptions says how the saved usernames are written. The history always
// keeps them as they are, without the suffix.
type saveOptions struct {
	Suffix  string // added to each saved username, like @hotmail.com
	Shuffle bool   // save them in random order
}

// parseSuffix reads what to add to each saved username: anything without
// spaces, or none (or -) for nothing.
func parseSuffix(s string) (string, error) {
	s = strings.TrimSpace(s)
	if strings.EqualFold(s, "none") || s == "-" {
		return "", nil
	}
	if strings.ContainsFunc(s, unicode.IsSpace) {
		return "", errors.New("the ending can't contain spaces")
	}
	return s, nil
}

func suffixLabel(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

// shuffleBucketSize is about how many bytes of usernames are shuffled in
// memory at a time.
var shuffleBucketSize int64 = 64 << 20

// finishFile writes the usernames in the file at src to a new file in dir,
// in random order if save.Shuffle, each followed by save.Suffix, and
// returns its path. It draws a progress bar on bar.
//
// To shuffle more usernames than fit in memory, it first deals them out at
// random into files of about shuffleBucketSize bytes, then shuffles each in
// memory: every order comes out equally likely, as from one shuffle.
func finishFile(src, dir string, save saveOptions, seed uint64, bar io.Writer) (string, error) {
	in, err := os.Open(src)
	if err != nil {
		return "", err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return "", err
	}
	out, err := os.CreateTemp(dir, ".edited-final-*.tmp")
	if err != nil {
		return "", err
	}
	ok := false
	defer func() {
		if !ok {
			out.Close()
			os.Remove(out.Name())
		}
	}()
	w := bufio.NewWriterSize(out, 1<<20)
	writeLine := func(line []byte) {
		w.Write(line)
		w.WriteString(save.Suffix)
		w.WriteByte('\n')
	}

	label := "Saving"
	if save.Shuffle {
		label = "Shuffle"
	}
	p := startProgress(bar, label, 2*info.Size())
	err = func() error {
		if !save.Shuffle {
			p.done.Store(info.Size()) // one pass of two
			return eachLine(p.reader(in, 1), writeLine)
		}
		rng := rand.New(rand.NewPCG(seed, 0x5eed))
		n := int(info.Size()/shuffleBucketSize) + 1
		buckets := make([]*os.File, n)
		writers := make([]*bufio.Writer, n)
		defer func() {
			for _, b := range buckets {
				if b != nil {
					b.Close()
					os.Remove(b.Name())
				}
			}
		}()
		for i := range buckets {
			if buckets[i], err = os.CreateTemp(dir, ".edited-shuffle-*.tmp"); err != nil {
				return err
			}
			writers[i] = bufio.NewWriterSize(buckets[i], 256<<10)
		}
		if err := eachLine(p.reader(in, 1), func(line []byte) {
			b := writers[rng.IntN(n)]
			b.Write(line)
			b.WriteByte('\n')
		}); err != nil {
			return err
		}
		for i, b := range buckets {
			if err := writers[i].Flush(); err != nil {
				return err
			}
			if _, err := b.Seek(0, io.SeekStart); err != nil {
				return err
			}
			data, err := io.ReadAll(p.reader(b, 1))
			if err != nil {
				return err
			}
			lines := bytes.SplitAfter(data, []byte("\n"))
			if n := len(lines); n > 0 && len(lines[n-1]) == 0 {
				lines = lines[:n-1]
			}
			rng.Shuffle(len(lines), func(a, b int) { lines[a], lines[b] = lines[b], lines[a] })
			for _, line := range lines {
				writeLine(bytes.TrimRight(line, "\n"))
			}
			b.Close()
			os.Remove(b.Name())
			buckets[i] = nil
		}
		return nil
	}()
	if err == nil {
		err = w.Flush()
	}
	if err == nil {
		err = out.Chmod(0o644)
	}
	if err == nil {
		err = out.Close()
	}
	p.end(err == nil)
	if err != nil {
		return "", fmt.Errorf("saving the usernames: %w", err)
	}
	ok = true
	return out.Name(), nil
}

// eachLine calls fn with every line of r, without its newline. The line is
// valid only during the call.
func eachLine(r io.Reader, fn func([]byte)) error {
	sc := bufio.NewScanner(bufio.NewReaderSize(r, 1<<20))
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		if line := sc.Bytes(); len(line) > 0 {
			fn(line)
		}
	}
	return sc.Err()
}
