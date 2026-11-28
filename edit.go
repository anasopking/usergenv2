package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"time"

	"github.com/anaassss/Project/edit"
	"github.com/anaassss/Project/markov"
)

// Edit module: rewrite the usernames in a file using what the model learned.

// uniqueUsage describes the -unique flag of edit and generate.
const uniqueUsage = "only lowercase email-style usernames, without decorations (its, xX, playz, .io) or plain names (johnkevin, emma2008)"

const (
	defaultMaxEdits = 10

	// Editing reads its input twice: once to note every input username, then
	// to edit them. The second pass takes about 20 times as long per byte,
	// so the progress bar weights its bytes to match.
	readWeight = 1
	editWeight = 20
)

func editCommand(args []string) error {
	flags := flag.NewFlagSet("edit", flag.ExitOnError)
	modelPath := flags.String("model", defaultModel, "model file to edit with")
	edits := flags.String("edits", strconv.Itoa(defaultMaxEdits), "most edits per username, or max for every edit the knowledge allows")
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

	perName, err := parseEdits(*edits)
	if err != nil {
		return fmt.Errorf("-edits: %w", err)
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
	opts := edit.Options{Max: perName, AllowKnown: *allowKnown, MinLen: *minLen, MaxLen: *maxLen, Unique: *unique}
	summary, err := editFile(models, flags.Arg(0), opts, *seed, ".", terminalOrNil(os.Stderr), hist())
	if err != nil {
		return err
	}
	fmt.Println(summary)
	return nil
}

// editFile edits every username in path and saves the edits, one per line,
// to edited_<count>.txt in dir, drawing a progress bar on bar (nil for none).
// Edits in hist are skipped, and the saved ones added to it. It returns a
// one-line summary.
func editFile(models []*markov.Model, path string, opts edit.Options, seed uint64, dir string, bar io.Writer, hist historyConfig) (string, error) {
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
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}

	start := time.Now()
	p := startProgress(bar, "Editing", info.Size()*(readWeight+editWeight))
	var out string
	var count, skipped int
	var kept []string // the edits saved, when there is a history
	err = func() error {
		// Note every input so that no edit repeats one.
		seen := map[uint64]struct{}{}
		err := markov.ScanNames(p.reader(f, readWeight), func(name string) {
			seen[key(name)] = struct{}{}
		})
		if err != nil {
			return fmt.Errorf("reading %s: %w", path, err)
		}
		if len(seen) == 0 {
			return fmt.Errorf("%s has no usernames", path)
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return err
		}

		tmp, err := os.CreateTemp(dir, ".edited-*.tmp")
		if err != nil {
			return err
		}
		defer os.Remove(tmp.Name()) // no-op once renamed
		count, err = e.Run(p.reader(f, editWeight), tmp, seen, orRandom(seed))
		if closeErr := tmp.Close(); err == nil {
			err = closeErr
		}
		if err != nil || count == 0 {
			return err
		}
		if hist.Path != "" {
			// Leave out edits given before, keeping the rest in order.
			p.end(true)
			p = startProgress(nil, "", 0)
			edits, err := readNames(tmp.Name())
			if err != nil {
				return err
			}
			if kept, skipped, err = hist.filterNew(edits, bar); err != nil {
				return err
			}
			if count = len(kept); count == 0 {
				return nil
			}
			if err := writeNames(tmp.Name(), kept); err != nil {
				return err
			}
		}
		if err := os.Chmod(tmp.Name(), 0o644); err != nil {
			return err
		}
		out, err = placeNumbered(tmp.Name(), dir, "edited", count)
		return err
	}()
	p.end(err == nil)
	elapsed := time.Since(start)
	if err != nil {
		return "", err
	}
	if err := hist.remember(kept); err != nil {
		return "", err
	}
	return editSummary(out, count, skipped, opts, elapsed), nil
}

func editSummary(path string, count, skipped int, opts edit.Options, elapsed time.Duration) string {
	lengths := fmt.Sprintf("%d-%d characters", opts.MinLen, opts.MaxLen)
	if count == 0 {
		if skipped > 0 {
			return fmt.Sprintf("No new edits of %s found: all %s were given before. Try more edits per username, or other usernames.", lengths, formatCount(skipped))
		}
		return fmt.Sprintf("No edits of %s found; widen the lengths or train on more usernames like these.", lengths)
	}
	return fmt.Sprintf("Saved %s edited usernames (%s) to %s in %s%s", formatCount(count), lengths, path, formatDuration(elapsed), skippedNote(skipped))
}
