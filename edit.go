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
	suffix := flags.String("suffix", defaultSuffix, `added to each saved username, like @hotmail.com; "" for nothing (the history keeps them without it)`)
	shuffle := flags.Bool("shuffle", true, "save the usernames in random order")
	flags.Parse(args)
	if flags.NArg() != 1 {
		return errors.New("edit needs exactly one file of usernames")
	}
	end, err := parseSuffix(*suffix)
	if err != nil {
		return fmt.Errorf("-suffix: %w", err)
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
	summary, err := editFile(models, flags.Arg(0), opts, wanted, *seed, ".", terminalOrNil(os.Stderr), hist(), saveOptions{end, *shuffle})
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
func editFile(models []*markov.Model, path string, opts edit.Options, wanted int64, seed uint64, dir string, bar io.Writer, hist historyConfig, save saveOptions) (string, error) {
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
	if err := markov.ScanNames(bufio.NewReaderSize(in, 1<<20), func(name string) { seen.Add(key(markov.UserPart(name))) }); err != nil {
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
	r := rounds{
		e: e, in: in, out: out, h: h, kind: hist.kind(), seen: seen,
		seed: orRandom(seed), wanted: wanted, bar: bar,
	}
	if h != nil {
		r.skipRate = 0.1 // a first guess; each round then uses what the history skipped
	}

	// Rounds asking each username for its share, then four times as many,
	// up to maxPerName, with the knowledge that knows it best.
	if wanted > 0 {
		exhausted := make([]bool, lines) // the username made all it can at this size
		var exhaustedCount atomic.Int64
		perName := int(min((r.aim()+int64(lines)-1)/int64(lines), maxPerName))
		for !r.done() {
			say := fmt.Sprintf("asking each username that has more for up to %s edits", formatCount(perName))
			if _, err := r.run(e.WithMax(perName), say, func(i int) bool { return exhausted[i] },
				func(i, edits int) {
					if edits < perName {
						exhausted[i] = true
						exhaustedCount.Add(1)
					}
				}, nil, max(16, 10*1024/perName)); err != nil {
				return "", err
			}
			if perName >= maxPerName || exhaustedCount.Load() == int64(lines) {
				break
			}
			perName = min(4*perName, maxPerName)
		}
	}

	// Then every edit, with all the knowledge for every username, letting
	// the model try more and more endings, for the usernames that still
	// give new ones.
	// max takes one such round: going deeper finds more and more, ever more
	// slowly, so only a number asked for, which bounds it, goes on.
	depths := deeperSamples
	if wanted == 0 {
		depths = depths[:1]
	}
	stale := make([]bool, lines) // the username gave nothing new at the last depth
	for depth, samples := range depths {
		if r.done() {
			break
		}
		say := "trying every edit with all the knowledge for every username"
		if depth > 0 {
			say = fmt.Sprintf("letting the model try %s endings for each username that still gives new ones", formatCount(samples))
		}
		made, err := r.run(e.Deeper(samples), say, func(i int) bool { return stale[i] }, nil,
			func(i, fresh int) { stale[i] = fresh == 0 }, max(16, 64*200/samples))
		if err != nil {
			return "", err
		}
		if made == 0 {
			break // nothing new left
		}
	}
	total, skipped := r.total, r.given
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
	// out holds the usernames as they are, for the history; the file saved
	// may add an ending to each, and shuffle them.
	final := out.Name()
	if save.Suffix != "" || save.Shuffle {
		if final, err = finishFile(out.Name(), dir, save, r.seed, bar); err != nil {
			return "", err
		}
		defer os.Remove(final) // no-op once renamed
	}
	saved, err := placeNumbered(final, dir, "edited", int(total))
	if err != nil {
		return "", err
	}
	if hist.Path != "" {
		bare := out.Name()
		if final == bare {
			bare = saved
		}
		if err := rememberFile(hist.Path, bare, saved, bar); err != nil {
			return "", err
		}
	}
	return editSummary(saved, total, wanted, skipped, opts, elapsed), nil
}

// deeperSamples are how many endings each model may write per username in
// the rounds after maxPerName, each round only for the usernames that gave
// new edits in the one before, so they cost little once most are done.
var deeperSamples = []int{200, 1000, 5000}

// rounds runs editRound again and again toward what was asked for.
type rounds struct {
	e        *edit.Editor
	in, out  *os.File
	h        *history.History
	kind     history.Kind
	seen     *edit.Set
	seed     uint64
	wanted   int64
	bar      io.Writer
	n        int     // rounds run
	total    int64   // usernames saved
	given    int64   // edits the history left out
	skipRate float64 // share of the last round's edits the history left out
}

func (r *rounds) done() bool { return r.wanted > 0 && r.total >= r.wanted }

// aim is how many edits to make in the next round: what is still needed,
// and with a history, enough more that after it leaves out as many as
// last time, there are still enough. That saves rounds, each of which
// reads the whole history.
func (r *rounds) aim() int64 {
	need := r.wanted - r.total
	if r.wanted == 0 {
		return 0
	}
	if r.h == nil {
		return need
	}
	f := min(1.05/(1-min(r.skipRate, 0.75)), 4)
	return int64(math.Ceil(float64(need) * f))
}

// run edits with e in one round, saying first (after the first round) what
// is left and say, how it goes on. It returns how many new edits the round
// made, before the history left any out.
func (r *rounds) run(e *edit.Editor, say string, skip func(int) bool, edited func(i, edits int), fresh func(i, n int), batch int) (int64, error) {
	if r.n > 0 && r.bar != nil {
		if r.wanted > 0 {
			fmt.Fprintf(r.bar, "%s of %s made so far. %s more to make, so %s.\n",
				formatCount(int(r.total)), formatCount(int(r.wanted)), formatCount(int(r.wanted-r.total)), say)
		} else {
			fmt.Fprintf(r.bar, "%s made so far; %s.\n", formatCount(int(r.total)), say)
		}
	}
	need := max(r.wanted-r.total, 0)
	res, err := editRound(e, r.in, r.out, r.h, r.kind, edit.RunOptions{
		Seen:   r.seen,
		Seed:   r.seed + uint64(r.n),
		Limit:  r.aim(),
		Skip:   skip,
		Edited: edited,
		New:    fresh,
		Batch:  batch,
	}, need, r.total, r.wanted, r.bar)
	r.n++
	if err != nil {
		return 0, err
	}
	r.total += res.kept
	r.given += res.given
	if res.made > 0 {
		r.skipRate = float64(res.given) / float64(res.made)
	}
	return res.made, nil
}

// roundResult is what one round of editing did.
type roundResult struct {
	made  int64 // new edits made
	given int64 // of those, given before
	kept  int64 // saved
}

// editRound edits the usernames in in once, as opts says, and appends to
// out up to need (0 for no limit) of the edits not given before (in h, if
// not nil). done of wanted have been saved before this round.
func editRound(e *edit.Editor, in *os.File, out *os.File, h *history.History, kind history.Kind,
	opts edit.RunOptions, need, done, wanted int64, bar io.Writer) (roundResult, error) {
	var res roundResult
	if _, err := in.Seek(0, io.SeekStart); err != nil {
		return res, err
	}
	// Without a history every edit made is saved, so the bar counts toward
	// what was asked. With one, it counts the edits made this round, before
	// the history leaves some out, and then a line says how many were new.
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
			return res, err
		}
		defer os.Remove(tmp.Name())
		defer tmp.Close()
		dest = tmp
		opts.Key = keys.add
	}
	made, err := e.Run(bufio.NewReaderSize(in, 1<<20), dest, opts)
	p.end(err == nil && opts.Limit > 0 && made >= opts.Limit)
	res.made = made
	if err != nil {
		return res, err
	}
	if h == nil {
		res.kept = made
		return res, nil
	}

	// Leave out the edits given before, keeping the rest in order.
	total, err := h.Bytes(kind)
	if err != nil {
		return res, err
	}
	c := startProgress(bar, "History", total)
	found, err := h.Find(kind, keys.sorted(), func(read int64) { c.done.Store(read) })
	c.end(err == nil)
	if err != nil {
		return res, fmt.Errorf("reading history: %w", err)
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return res, err
	}
	w := bufio.NewWriterSize(out, 1<<20)
	err = markov.ScanNames(bufio.NewReaderSize(tmp, 1<<20), func(name string) {
		switch _, given := slices.BinarySearch(found, history.Key(history.Hash(kind, name))); {
		case given:
			res.given++
		case need == 0 || res.kept < need:
			w.WriteString(name)
			w.WriteByte('\n')
			res.kept++
		}
	})
	if err == nil {
		err = w.Flush()
	}
	if bar != nil && err == nil {
		fmt.Fprintf(bar, "  %s new, %s given before\n", formatCount(int(made-res.given)), formatCount(int(res.given)))
	}
	return res, err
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
// dir, drawing a progress bar on bar. saved is where they were saved.
func rememberFile(dir, path, saved string, bar io.Writer) error {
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
		return fmt.Errorf("the usernames were saved to %s, but adding them to the history failed: %w", saved, err)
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
		return fmt.Sprintf("Saved %s edited usernames (%s), all one full pass of the knowledge finds in this list, to %s in %s%s",
			formatCount(int(count)), lengths, path, formatDuration(elapsed), skippedNote(int(skipped)))
	case count < wanted:
		return fmt.Sprintf("Made %s of the %s asked for: that is all the new edits (%s) the knowledge could find in this list. Saved them to %s in %s%s. For more, use a longer list, wider lengths or both knowledges.",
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
