package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anaassss/Project/edit"
	"github.com/anaassss/Project/history"
	"github.com/anaassss/Project/knowledge"
	"github.com/anaassss/Project/markov"
)

// Names that can make few edits are made up for by those that can make
// more, and the progress bar ends at exactly what was asked.
func TestEditFillsFromOtherNames(t *testing.T) {
	t.Chdir(t.TempDir())
	// One name the knowledge can edit, and nine it can't.
	writeFile(t, "in.txt", "maria.garcia92\n"+strings.Repeat("zzqxv\n", 9))
	var bar strings.Builder
	summary, err := editFile(claude(), "in.txt", edit.Options{Unique: true}, 60, 1, ".", &bar, historyConfig{}, saveOptions{})
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, summary, "Saved 60 edited usernames")
	if n := len(editedFile(t)); n != 60 {
		t.Errorf("saved %d, want 60", n)
	}
	mustContain(t, bar.String(), "more to make", "100%  60 of 60")
	for _, line := range strings.Split(bar.String(), "\r") {
		if m := regexp.MustCompile(`(\d+) of 60`).FindStringSubmatch(line); m != nil && len(m[1]) > 2 {
			t.Errorf("bar went past what was asked: %q", line)
		}
	}
}

// When the knowledge can't make as many as asked, it says how many it made.
func TestEditSaysWhenItRunsOut(t *testing.T) {
	t.Chdir(t.TempDir())
	writeFile(t, "in.txt", "maria.garcia92\nkevin.hollis\n")
	summary, err := editFile(claude(), "in.txt", edit.Options{Unique: true, MaxLen: 12}, 1_000_000_000, 1, ".", nil, historyConfig{}, saveOptions{})
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`^Made ([\d,]+) of the 1,000,000,000 asked for: that is all the new edits \(3-12 characters\) the knowledge could find in this list\. Saved them to (edited_\d+\.txt)`).FindStringSubmatch(summary)
	if m == nil {
		t.Fatalf("summary = %q", summary)
	}
	if got := len(readLines(t, m[2])); formatCount(got) != m[1] {
		t.Errorf("file has %d lines, summary says %s", got, m[1])
	}

	// max makes as many, and says it is all there is.
	summary, err = editFile(claude(), "in.txt", edit.Options{Unique: true, MaxLen: 12}, 0, 1, t.TempDir(), nil, historyConfig{}, saveOptions{})
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, summary, "all one full pass of the knowledge finds in this list")
}

// Every bar drawn is ended: none keeps drawing after its stage.
func TestEditBarsEnd(t *testing.T) {
	t.Chdir(t.TempDir())
	writeFile(t, "in.txt", "maria.garcia92\nkevin.hollis\n")
	hist := historyConfig{Path: "h"}
	if _, err := editFile(claude(), "in.txt", edit.Options{Unique: true}, 50, 1, ".", nil, hist, saveOptions{}); err != nil {
		t.Fatal(err)
	}
	var bar syncBuffer
	if _, err := editFile(claude(), "in.txt", edit.Options{Unique: true}, 50, 2, t.TempDir(), &bar, hist, saveOptions{}); err != nil {
		t.Fatal(err)
	}
	before := bar.String()
	time.Sleep(300 * time.Millisecond)
	if after := bar.String(); after != before {
		t.Errorf("a bar kept drawing after editFile returned: %q", strings.TrimPrefix(after, before))
	}
	mustContain(t, before, "History", "new,", "given before")
}

// syncBuffer is a strings.Builder safe for the progress goroutines.
type syncBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// maxCount is how many edits max makes of in.txt with models.
func maxCount(t *testing.T, models []*markov.Model) int {
	t.Helper()
	summary, err := editFile(models, "in.txt", edit.Options{Unique: true}, 0, 1, t.TempDir(), nil, historyConfig{}, saveOptions{})
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`^Saved ([\d,]+) edited`).FindStringSubmatch(summary)
	if m == nil {
		t.Fatalf("summary = %q", summary)
	}
	n, _ := strconv.Atoi(strings.ReplaceAll(m[1], ",", ""))
	return n
}

// With both knowledges, max uses both for every username, so it makes more
// than either alone.
func TestMaxUsesBothKnowledges(t *testing.T) {
	trainedDir(t)
	own, _ := markov.New(3)
	f, _ := os.Open("names.txt")
	own.LearnFrom(f, nil)
	f.Close()
	writeFile(t, "in.txt", "maria.garcia92\nkevin.hollis\nshadow.wolf\n")
	ownOnly := maxCount(t, []*markov.Model{own})
	claudeOnly := maxCount(t, claude())
	both := maxCount(t, []*markov.Model{own, knowledge.Model()})
	if both <= ownOnly || both <= claudeOnly {
		t.Errorf("max with both made %d, own alone %d, Claude's alone %d", both, ownOnly, claudeOnly)
	}
}

// A number past what max makes sends the rounds deeper, and they find it.
func TestDeeperRoundsFindMore(t *testing.T) {
	t.Chdir(t.TempDir())
	writeFile(t, "in.txt", "maria.garcia92\nkevin.hollis\n")
	full := maxCount(t, claude())
	want := full + full/2
	summary, err := editFile(claude(), "in.txt", edit.Options{Unique: true}, int64(want), 1, t.TempDir(), nil, historyConfig{}, saveOptions{})
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`^(?:Saved|Made) ([\d,]+)`).FindStringSubmatch(summary)
	if m == nil {
		t.Fatalf("summary = %q", summary)
	}
	if n, _ := strconv.Atoi(strings.ReplaceAll(m[1], ",", "")); n <= full {
		t.Errorf("asking for %d made %d, no more than max's %d", want, n, full)
	}
}

// With a history, rounds aim past what the history will leave out, so a
// list edited again needs few rounds, and exactly what was asked is saved.
func TestHistoryFewRoundsExactCount(t *testing.T) {
	t.Chdir(t.TempDir())
	writeFile(t, "in.txt", "maria.garcia92\nkevin.hollis\ntobiaslindqvist\nnoah.carter\n")
	hist := historyConfig{Path: "h"}
	if _, err := editFile(claude(), "in.txt", edit.Options{Unique: true}, 400, 1, t.TempDir(), nil, hist, saveOptions{}); err != nil {
		t.Fatal(err)
	}
	var bar syncBuffer
	dir := t.TempDir()
	summary, err := editFile(claude(), "in.txt", edit.Options{Unique: true}, 400, 2, dir, &bar, hist, saveOptions{})
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, summary, "Saved 400 edited usernames")
	files, _ := filepath.Glob(dir + "/edited_*.txt")
	if len(files) != 1 || len(readLines(t, files[0])) != 400 {
		t.Fatalf("saved %v, want one file of 400", files)
	}
	if n := strings.Count(bar.String(), "given before\n"); n > 3 {
		t.Errorf("%d history checks for a list edited before, want at most 3:\n%s", n, bar.String())
	}
}

func TestAim(t *testing.T) {
	r := rounds{wanted: 1000}
	if got := r.aim(); got != 1000 {
		t.Errorf("no history: aim %d, want 1000", got)
	}
	r.h = &history.History{}
	r.skipRate = 0.5
	if got := r.aim(); got != 2100 { // 1000 / (1-0.5) * 1.05
		t.Errorf("half left out: aim %d, want 2100", got)
	}
	r.skipRate = 0.99
	if got := r.aim(); got != 4000 {
		t.Errorf("nearly all left out: aim %d, want the cap of 4000", got)
	}
}
