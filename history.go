package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/anaassss/Project/history"
	"github.com/anaassss/Project/markov"
)

// History: every username Edit and Generate save is remembered, and never
// given again, in this run or any later one.

const defaultHistory = "usergen.history"

// historyConfig says whether and how Edit and Generate skip usernames given
// before.
type historyConfig struct {
	Path       string // where the history is kept; "" turns it off
	SameDigits bool   // john.smith92 and john.smith93 count as the same name
}

func (c historyConfig) kind() history.Kind {
	if c.SameDigits {
		return history.Digitless
	}
	return history.Exact
}

// key returns which usernames count as the same: names with the same key.
func (c historyConfig) key() func(string) uint64 {
	if !c.SameDigits {
		return markov.FoldHash
	}
	return func(name string) uint64 { return history.Hash(history.Digitless, name) }
}

// filterNew returns names, in order, without those given before, and how
// many it left out. It draws a progress bar on bar (nil for none).
func (c historyConfig) filterNew(names []string, bar io.Writer) ([]string, int, error) {
	if c.Path == "" || len(names) == 0 {
		return names, 0, nil
	}
	h, err := history.Open(c.Path)
	if err != nil {
		return nil, 0, fmt.Errorf("opening history: %w", err)
	}
	stats, err := h.Stats()
	if err != nil {
		return nil, 0, fmt.Errorf("reading history: %w", err)
	}
	if stats.Names == 0 {
		return names, 0, nil
	}
	hashes := make([]uint64, len(names))
	for i, name := range names {
		hashes[i] = history.Hash(c.kind(), name)
	}
	p := startProgress(bar, "History", stats.Bytes/2) // one kind of the two is read
	seen, err := h.Seen(c.kind(), hashes, func(read int64) { p.done.Store(read) })
	p.end(err == nil)
	if err != nil {
		return nil, 0, fmt.Errorf("reading history: %w", err)
	}
	kept := names[:0:0]
	for i, name := range names {
		if !seen[i] {
			kept = append(kept, name)
		}
	}
	return kept, len(names) - len(kept), nil
}

// remember adds names to the history, if it is on.
func (c historyConfig) remember(names []string) error {
	if c.Path == "" || len(names) == 0 {
		return nil
	}
	h, err := history.Open(c.Path)
	if err == nil {
		err = h.Add(names)
	}
	if err != nil {
		return fmt.Errorf("the usernames were saved, but adding them to the history failed: %w", err)
	}
	return nil
}

// readNames reads the usernames in the file at path, one per line.
func readNames(path string) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var names []string
	err = markov.ScanNames(f, func(name string) { names = append(names, name) })
	return names, err
}

// writeNames writes names to the file at path, one per line.
func writeNames(path string, names []string) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	w := bufio.NewWriterSize(f, 1<<20)
	for _, name := range names {
		w.WriteString(name)
		w.WriteByte('\n')
	}
	if err := w.Flush(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// importHistory adds every username in the files at paths to the history at
// dir, and returns a one-line summary.
func importHistory(dir string, paths []string, bar io.Writer) (string, error) {
	srcs, err := fileSources(paths)
	if err != nil {
		return "", err
	}
	var total int64
	for _, src := range srcs {
		if src.size < 0 {
			total = -1
			break
		}
		total += src.size
	}
	h, err := history.Open(dir)
	if err != nil {
		return "", err
	}
	p := startProgress(bar, "Reading", total)
	var lines int64
	err = func() error {
		for _, src := range srcs {
			r, err := src.open()
			if err != nil {
				return err
			}
			n, err := h.Import(p.reader(r, 1))
			r.Close()
			lines += n
			if err != nil {
				return fmt.Errorf("importing %s: %w", src.name, err)
			}
		}
		return nil
	}()
	elapsed := p.end(err == nil)
	if err != nil {
		return "", err
	}
	stats, err := h.Stats()
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("Added %s usernames to the history in %s. It now remembers %s usernames in %s.",
		formatCount(int(lines)), formatDuration(elapsed), formatCount(int(stats.Names)), formatBytes(stats.Bytes)), nil
}

// describeHistory prints what the history at dir holds.
func describeHistory(w io.Writer, dir string) error {
	if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
		fmt.Fprintf(w, "  Empty: nothing given yet. It is kept in %s.\n", dir)
		return nil
	}
	h, err := history.Open(dir)
	if err != nil {
		return err
	}
	stats, err := h.Stats()
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "  Remembers    %s usernames, so they are never given again\n", formatCount(int(stats.Names)))
	fmt.Fprintf(w, "  Saved in     %s (%s)\n", dir, formatBytes(stats.Bytes))
	return nil
}

func formatBytes(n int64) string {
	switch {
	case n >= 1e9:
		return fmt.Sprintf("%.1f GB", float64(n)/1e9)
	case n >= 1e6:
		return fmt.Sprintf("%.1f MB", float64(n)/1e6)
	}
	return fmt.Sprintf("%.1f KB", float64(n)/1e3)
}

// historyFlags adds the history flags of edit and generate to flags.
func historyFlags(flags *flag.FlagSet) func() historyConfig {
	path := flags.String("history", defaultHistory, "history of usernames given before, never given again")
	off := flags.Bool("no-history", false, "don't skip or remember usernames given before")
	same := flags.Bool("same-digits", false, "count a username with other digits as the same (john.smith92 = john.smith93)")
	return func() historyConfig {
		if *off {
			return historyConfig{SameDigits: *same}
		}
		return historyConfig{Path: *path, SameDigits: *same}
	}
}

const historyUsage = `Usage:
  usergen history import [flags] FILE...   remember every username in FILE ("-" for stdin)
  usergen history stats  [flags]           show what the history holds
  usergen history clear  [flags] -yes      forget every username given before
`

// historyCommand runs usergen history.
func historyCommand(args []string) error {
	if len(args) == 0 {
		fmt.Print(historyUsage)
		return errors.New("history needs import, stats or clear")
	}
	flags := flag.NewFlagSet("history "+args[0], flag.ExitOnError)
	dir := flags.String("history", defaultHistory, "history to use")
	yes := flags.Bool("yes", false, "confirm clearing")
	flags.Parse(args[1:])
	switch args[0] {
	case "import":
		if flags.NArg() == 0 {
			return errors.New("history import needs at least one file of usernames (or - for stdin)")
		}
		summary, err := importHistory(*dir, flags.Args(), terminalOrNil(os.Stderr))
		if err != nil {
			return err
		}
		fmt.Println(summary)
	case "stats":
		return describeHistory(os.Stdout, *dir)
	case "clear":
		if !*yes {
			return errors.New("history clear forgets every username given before; add -yes to confirm")
		}
		if err := history.Clear(*dir); err != nil {
			return err
		}
		fmt.Println("History cleared.")
	default:
		fmt.Print(historyUsage)
		return fmt.Errorf("unknown history command %q", args[0])
	}
	return nil
}

// generateNew generates up to count usernames, as generateFrom does, that
// were not given before. Names the history skips are made up for with more,
// a few rounds at most.
func generateNew(models []*markov.Model, count int, opts markov.GenerateOptions, unique bool, seed uint64,
	hist historyConfig, bar io.Writer, progress func(int)) ([]string, int, error) {
	key := hist.key()
	chosen := map[uint64]bool{}
	var names []string
	skipped := 0
	rounds := 1
	if hist.Path != "" {
		rounds = 3
	}
	for round := range rounds {
		if len(names) >= count {
			break
		}
		base := len(names)
		var prog func(int)
		if progress != nil {
			prog = func(found int) { progress(base + found) }
		}
		got, err := generateFrom(models, count-len(names), opts, unique, seed+uint64(round), prog)
		if err != nil {
			return nil, 0, err
		}
		fresh := got[:0:0]
		for _, name := range got {
			if k := key(name); !chosen[k] {
				chosen[k] = true
				fresh = append(fresh, name)
			}
		}
		fresh, n, err := hist.filterNew(fresh, bar)
		if err != nil {
			return nil, 0, err
		}
		skipped += n
		names = append(names, fresh...)
		if len(got) == 0 || n == 0 {
			break // more rounds wouldn't find more
		}
	}
	return names, skipped, nil
}

// skippedNote says how many usernames the history left out, or "".
func skippedNote(skipped int) string {
	if skipped == 0 {
		return ""
	}
	return fmt.Sprintf(" (skipped %s given before)", formatCount(skipped))
}
