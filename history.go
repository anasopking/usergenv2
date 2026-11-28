package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/anaassss/Project/history"
)

// History: every username Edit saves is remembered, and never given again,
// in this run or any later one.

const defaultHistory = "usergen.history"

// historyConfig says whether and how Edit skips usernames given before.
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

// key returns which usernames count as the same: names with the same key,
// which is also the history's fingerprint of them.
func (c historyConfig) key() func(string) uint64 {
	kind := c.kind()
	return func(name string) uint64 { return history.Hash(kind, name) }
}

// importHistory adds every username in the files at paths to the history at
// dir, and returns a one-line summary.
func importHistory(dir string, paths []string, bar io.Writer) (string, error) {
	srcs, err := fileSources(paths)
	if err != nil {
		return "", err
	}
	h, err := history.Open(dir)
	if err != nil {
		return "", err
	}
	start := time.Now()
	var lines int64
	for _, src := range srcs {
		n, err := importSource(h, src, bar)
		lines += n
		if err != nil {
			return "", fmt.Errorf("importing %s: %w", src.name, err)
		}
	}
	stats, err := h.Stats()
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("Added %s usernames to the history in %s. It now remembers %s usernames in %s.",
		formatCount(int(lines)), formatDuration(time.Since(start)), formatCount(int(stats.Names)), formatBytes(stats.Bytes)), nil
}

// importSource adds the usernames in src to h, with a bar for reading them
// and one for merging them into the history, which for a big file takes as
// long again.
func importSource(h *history.History, src source, bar io.Writer) (int64, error) {
	r, err := src.open()
	if err != nil {
		return 0, err
	}
	defer r.Close()
	p := startProgress(bar, "Reading", src.size)
	var m *progress
	read := false
	n, err := h.ImportProgress(p.reader(r, 1), func(total, done int64) {
		if !read { // reading is done: merging starts
			read = true
			p.end(true)
			if total > 0 {
				if bar != nil {
					fmt.Fprintln(bar, "Saving them into the history. For a big file this takes a while; please leave it running.")
				}
				m = startProgress(bar, "Merging", total)
			}
		}
		if m != nil {
			m.done.Store(done)
		}
	})
	switch {
	case !read:
		p.end(err == nil)
	case m != nil:
		m.end(err == nil)
	}
	return n, err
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

// historyFlags adds edit's history flags to flags.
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

// skippedNote says how many usernames the history left out, or "".
func skippedNote(skipped int) string {
	if skipped == 0 {
		return ""
	}
	return fmt.Sprintf(" (skipped %s given before)", formatCount(skipped))
}
