package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/anaassss/Project/edit"
	"github.com/anaassss/Project/history"
	"github.com/anaassss/Project/markov"
)

// Edit module: rewrite the usernames in a file into as many new ones as
// asked for, using what the knowledge learned.

// uniqueUsage describes the -unique flag of edit.
const uniqueUsage = "only lowercase email-style usernames, without decorations (its, xX, playz, .io) or plain names (johnkevin, emma2008)"

const (
	defaultWanted = 1_000_000
	maxWanted     = 100_000_000_000

	// maxPerName is the most edits of one username a round asks for. A
	// round after one at maxPerName asks for every edit the knowledge allows.
	maxPerName = 1000
)

func editCommand(args []string) error {
	flags := flag.NewFlagSet("edit", flag.ExitOnError)
	modelPath := flags.String("model", defaultModel, "model file to edit with")
	n := flags.String("n", wantedLabel(defaultWanted), "how many usernames to make, like 100M, 1.5M or 250k, or max for every one the knowledge can make")
	know := flags.String("knowledge", bothKnowledge, "knowledge to edit with: own, claude or both")
	minLen := flags.Int("min", markov.MinNameLen, "shortest edit, in characters")
	maxLen := flags.Int("max", markov.MaxNameLen, "longest edit, in characters")
	seed := flags.Uint64("seed", 0, "random seed for repeatable output (0 = random)")
	allowKnown := flags.Bool("allow-known", false, "allow edits that are usernames the model learned from")
	unique := flags.Bool("unique", true, uniqueUsage)
	hist := historyFlags(flags)
	flags.Parse(args)
	if flags.NArg() != 1 {
		return errors.New("edit needs exactly one file of usernames")
	}

	wanted, err := parseWanted(*n)
	if err != nil {
		return fmt.Errorf("-n: %w", err)
	}
	own, err := ownOrNil(*modelPath)
	if err != nil {
		return err
	}
	models, note, err := knowledgeFor(*know, own)
	if err != nil {
		return err
	}
	if note != "" {
		fmt.Fprintln(os.Stderr, note)
	}
	opts := edit.Options{AllowKnown: *allowKnown, MinLen: *minLen, MaxLen: *maxLen, Unique: *unique}
	summary, err := editFile(models, flags.Arg(0), opts, wanted, *seed, ".", terminalOrNil(os.Stderr), hist())
	if err != nil {
		return err
	}
	fmt.Println(summary)
	return nil
}

// editFile makes wanted edits (0 for every one the knowledge allows) of the
// usernames in path, and saves them, one per line, to edited_<count>.txt in
// dir, drawing progress bars on bar (nil for none). Edits in hist are left
// out, and the saved ones added to it. It returns a one-line summary.
//
// Every username in the list gets its share: wanted divided by how many
// there are. Where some can't make their share, the others make more, in
// rounds asking each for four times as many, then for every edit the
// knowledge allows. If even that falls short, the summary says so.
func editFile(models []*markov.Model, path string, opts edit.Options, wanted int64, seed uint64, dir string, bar io.Writer, hist historyConfig) (string, error) {
	if opts.MinLen == 0 {
		opts.MinLen = markov.MinNameLen
	}
	if opts.MaxLen == 0 {
		opts.MaxLen = markov.MaxNameLen
	}
	key := hist.key()
	opts.Key = key
	e, err := edit.New(models, opts)
	if err != nil {
		return "", err
	}
	in, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer in.Close()

	// Count the usernames, then note each so that no edit repeats one.
	lines := 0
	if err := markov.ScanNames(bufio.NewReaderSize(in, 1<<20), func(string) { lines++ }); err != nil {
		return "", fmt.Errorf("reading %s: %w", path, err)
	}
	if lines == 0 {
		return "", fmt.Errorf("%s has no usernames", path)
	}
	// Room for the input, what is asked for and some given before, but no
	// more than the list could make; the set grows past it if need be.
	room := min(int64(lines)+wanted+wanted/16, int64(lines)*(maxPerName+100))
	if wanted == 0 {
		room = 64 * int64(lines)
	}
	seen := edit.NewSetSize(int(min(room, 4<<30)))
	if _, err := in.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	if err := markov.ScanNames(bufio.NewReaderSize(in, 1<<20), func(name string) { seen.Add(key(name)) }); err != nil {
		return "", fmt.Errorf("reading %s: %w", path, err)
	}

	var h *history.History // nil: nothing to check against
	if hist.Path != "" {
		hh, err := history.Open(hist.Path)
		if err != nil {
			return "", fmt.Errorf("opening history: %w", err)
		}
		if n, err := hh.Bytes(hist.kind()); err != nil {
			return "", fmt.Errorf("reading history: %w", err)
		} else if n > 0 {
			h = hh
		}
	}

	out, err := os.CreateTemp(dir, ".edited-*.tmp")
	if err != nil {
		return "", err
	}
	defer os.Remove(out.Name()) // no-op once renamed
	defer out.Close()

	start := time.Now()
	perName := 0 // every edit, for max
	if wanted > 0 {
		perName = int(min((wanted+int64(lines)-1)/int64(lines), maxPerName))
	}
	exhausted := make([]bool, lines) // the username has made every edit it can
	var exhaustedCount atomic.Int64
	var total, skipped int64
	for round := 0; ; round++ {
		if round > 0 && bar != nil {
			fmt.Fprintf(bar, "%s of %s made so far. %s more to make, so asking each username that has more for up to %s.\n",
				formatCount(int(total)), formatCount(int(wanted)), formatCount(int(wanted-total)), perNameLabel(perName))
		}
		got, skip, err := editRound(e.WithMax(perName), in, out, h, hist.kind(), edit.RunOptions{
			Seen:  seen,
			Seed:  orRandom(seed) + uint64(round),
			Limit: max(wanted-total, 0),
			Skip:  func(i int) bool { return exhausted[i] },
			Edited: func(i, edits int) {
				if perName == 0 || edits < perName {
					exhausted[i] = true
					exhaustedCount.Add(1)
				}
			},
		}, total, wanted, bar)
		if err != nil {
			return "", err
		}
		total += got
		skipped += skip
		if wanted > 0 && total >= wanted || perName == 0 || exhaustedCount.Load() == int64(lines) {
			break
		}
		perName = nextPerName(perName)
	}
	elapsed := time.Since(start)

	if total == 0 {
		return editSummary("", 0, wanted, skipped, opts, elapsed), nil
	}
	if err := out.Chmod(0o644); err != nil {
		return "", err
	}
	if err := out.Close(); err != nil {
		return "", err
	}
	saved, err := placeNumbered(out.Name(), dir, "edited", int(total))
	if err != nil {
		return "", err
	}
	if hist.Path != "" {
		if err := rememberFile(hist.Path, saved, bar); err != nil {
			return "", err
		}
	}
	return editSummary(saved, total, wanted, skipped, opts, elapsed), nil
}

// nextPerName is how many edits per username the next round asks for.
func nextPerName(n int) int {
	if n >= maxPerName {
		return 0 // every edit
	}
	return min(4*n, maxPerName)
}

func perNameLabel(n int) string {
	if n == 0 {
		return "every edit the knowledge allows"
	}
	return formatCount(n) + " edits"
}

// editRound edits the usernames in in once, as opts says, appending to out
// the edits not given before (in h, if not nil) and returning how many, and
// how many h left out. done of wanted have been made before this round.
func editRound(e *edit.Editor, in *os.File, out *os.File, h *history.History, kind history.Kind,
	opts edit.RunOptions, done, wanted int64, bar io.Writer) (int64, int64, error) {
	if _, err := in.Seek(0, io.SeekStart); err != nil {
		return 0, 0, err
	}
	// Without a history every edit written is kept, so the bar counts toward
	// what was asked. With one, it counts the edits made this round, before
	// the history leaves some out, and then says how many were kept.
	var p *progress
	if h != nil {
		p = startCount(bar, "Editing", 0, opts.Limit)
	} else {
		p = startCount(bar, "Editing", done, wanted)
	}
	opts.Wrote = func(n int64) {
		if h != nil {
			p.done.Store(n)
		} else {
			p.done.Store(done + n)
		}
	}

	dest := io.Writer(out)
	var tmp *os.File
	var keys keyBuckets
	if h != nil {
		// Write to a file of its own, to be checked against the history.
		var err error
		if tmp, err = os.CreateTemp(filepath.Dir(out.Name()), ".edited-round-*.tmp"); err != nil {
			return 0, 0, err
		}
		defer os.Remove(tmp.Name())
		defer tmp.Close()
		dest = tmp
		opts.Key = keys.add
	}
	written, err := e.Run(bufio.NewReaderSize(in, 1<<20), dest, opts)
	p.end(err == nil && opts.Limit > 0 && written >= opts.Limit)
	if err != nil || h == nil {
		return written, 0, err
	}

	// Leave out the edits given before, keeping the rest in order.
	total, err := h.Bytes(kind)
	if err != nil {
		return 0, 0, err
	}
	c := startProgress(bar, "History", total)
	found, err := h.Find(kind, keys.sorted(), func(read int64) { c.done.Store(read) })
	c.end(err == nil)
	if err != nil {
		return 0, 0, fmt.Errorf("reading history: %w", err)
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return 0, 0, err
	}
	w := bufio.NewWriterSize(out, 1<<20)
	var kept int64
	err = markov.ScanNames(bufio.NewReaderSize(tmp, 1<<20), func(name string) {
		if _, given := slices.BinarySearch(found, history.Key(history.Hash(kind, name))); !given {
			w.WriteString(name)
			w.WriteByte('\n')
			kept++
		}
	})
	if err == nil {
		err = w.Flush()
	}
	if bar != nil && err == nil {
		fmt.Fprintf(bar, "  %s new, %s given before\n", formatCount(int(kept)), formatCount(int(written-kept)))
	}
	return kept, written - kept, err
}

// keyBuckets collects history keys, split by their top byte so they can be
// sorted on every core.
type keyBuckets [256][]uint64

func (b *keyBuckets) add(h uint64) {
	k := history.Key(h)
	top := k >> 40 // history keys are 48 bits
	b[top] = append(b[top], k)
}

// sorted returns every key, sorted and without repeats, emptying b.
func (b *keyBuckets) sorted() []uint64 {
	var wg sync.WaitGroup
	sem := make(chan struct{}, runtime.GOMAXPROCS(0))
	n := 0
	for i := range b {
		n += len(b[i])
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			slices.Sort(b[i])
			b[i] = slices.Compact(b[i])
			<-sem
		}()
	}
	wg.Wait()
	out := make([]uint64, 0, n)
	for i := range b {
		out = append(out, b[i]...)
		b[i] = nil
	}
	return out
}

// rememberFile adds every username in the file at path to the history at
// dir, drawing a progress bar on bar.
func rememberFile(dir, path string, bar io.Writer) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	h, err := history.Open(dir)
	if err != nil {
		return err
	}
	p := startProgress(bar, "Saving", info.Size())
	err = h.AddFrom(p.reader(f, 1))
	p.end(err == nil)
	if err != nil {
		return fmt.Errorf("the usernames were saved to %s, but adding them to the history failed: %w", path, err)
	}
	return nil
}

func editSummary(path string, count, wanted, skipped int64, opts edit.Options, elapsed time.Duration) string {
	lengths := fmt.Sprintf("%d-%d characters", opts.MinLen, opts.MaxLen)
	switch {
	case count == 0 && skipped > 0:
		return fmt.Sprintf("No new edits of %s found: all %s were given before. Try other usernames, or wider lengths.", lengths, formatCount(int(skipped)))
	case count == 0:
		return fmt.Sprintf("No edits of %s found; widen the lengths or train on more usernames like these.", lengths)
	case wanted == 0:
		return fmt.Sprintf("Saved %s edited usernames (%s), every one the knowledge can make from this list, to %s in %s%s",
			formatCount(int(count)), lengths, path, formatDuration(elapsed), skippedNote(int(skipped)))
	case count < wanted:
		return fmt.Sprintf("Made %s of the %s asked for: that is every new edit (%s) the knowledge can make from this list. Saved them to %s in %s%s. For more, use a longer list, wider lengths or both knowledges.",
			formatCount(int(count)), formatCount(int(wanted)), lengths, path, formatDuration(elapsed), skippedNote(int(skipped)))
	}
	return fmt.Sprintf("Saved %s edited usernames (%s) to %s in %s%s", formatCount(int(count)), lengths, path, formatDuration(elapsed), skippedNote(int(skipped)))
}

// parseWanted reads how many usernames to make: a number, maybe with a
// k, M or B after it (100M, 1.5m, 250k) and commas, or "max" for every one
// the knowledge can make, returned as 0.
func parseWanted(s string) (int64, error) {
	s = strings.ToLower(strings.NewReplacer(",", "", "_", "", " ", "").Replace(s))
	if s == "max" {
		return 0, nil
	}
	mult := 1.0
	switch {
	case strings.HasSuffix(s, "k"):
		mult, s = 1e3, strings.TrimSuffix(s, "k")
	case strings.HasSuffix(s, "m"):
		mult, s = 1e6, strings.TrimSuffix(s, "m")
	case strings.HasSuffix(s, "b"):
		mult, s = 1e9, strings.TrimSuffix(s, "b")
	}
	f, err := strconv.ParseFloat(s, 64)
	n := math.Round(f * mult)
	if err != nil || math.IsNaN(n) || n < 1 || n > maxWanted {
		return 0, fmt.Errorf("enter how many usernames you want, like 100M, 1.5M, 250k or 5000, or max")
	}
	return int64(n), nil
}

// wantedLabel shows a number of usernames as parseWanted reads them: 100M,
// 1.5M, 250k, 5,000, or max for 0.
func wantedLabel(n int64) string {
	trim := func(f float64, unit string) string {
		return strings.TrimSuffix(strings.TrimRight(strconv.FormatFloat(f, 'f', 2, 64), "0"), ".") + unit
	}
	switch {
	case n == 0:
		return "max"
	case n >= 1e9 && n%1e7 == 0:
		return trim(float64(n)/1e9, "B")
	case n >= 1e6 && n%1e4 == 0:
		return trim(float64(n)/1e6, "M")
	case n >= 1e4 && n%10 == 0:
		return trim(float64(n)/1e3, "k")
	}
	return formatCount(int(n))
}
