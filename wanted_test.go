package main

import (
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anaassss/Project/edit"
)

// Names that can make few edits are made up for by those that can make
// more, and the progress bar ends at exactly what was asked.
func TestEditFillsFromOtherNames(t *testing.T) {
	t.Chdir(t.TempDir())
	// One name the knowledge can edit, and nine it can't.
	writeFile(t, "in.txt", "maria.garcia92\n"+strings.Repeat("zzqxv\n", 9))
	var bar strings.Builder
	summary, err := editFile(claude(), "in.txt", edit.Options{Unique: true}, 60, 1, ".", &bar, historyConfig{})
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
	summary, err := editFile(claude(), "in.txt", edit.Options{Unique: true, MaxLen: 12}, 1_000_000_000, 1, ".", nil, historyConfig{})
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`^Made ([\d,]+) of the 1,000,000,000 asked for: that is every new edit \(3-12 characters\) the knowledge can make from this list\. Saved them to (edited_\d+\.txt)`).FindStringSubmatch(summary)
	if m == nil {
		t.Fatalf("summary = %q", summary)
	}
	if got := len(readLines(t, m[2])); formatCount(got) != m[1] {
		t.Errorf("file has %d lines, summary says %s", got, m[1])
	}

	// max makes as many, and says it is all there is.
	summary, err = editFile(claude(), "in.txt", edit.Options{Unique: true, MaxLen: 12}, 0, 1, t.TempDir(), nil, historyConfig{})
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, summary, "every one the knowledge can make from this list")
}

// Every bar drawn is ended: none keeps drawing after its stage.
func TestEditBarsEnd(t *testing.T) {
	t.Chdir(t.TempDir())
	writeFile(t, "in.txt", "maria.garcia92\nkevin.hollis\n")
	hist := historyConfig{Path: "h"}
	if _, err := editFile(claude(), "in.txt", edit.Options{Unique: true}, 50, 1, ".", nil, hist); err != nil {
		t.Fatal(err)
	}
	var bar syncBuffer
	if _, err := editFile(claude(), "in.txt", edit.Options{Unique: true}, 50, 2, t.TempDir(), &bar, hist); err != nil {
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
