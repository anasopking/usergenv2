package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/anaassss/Project/edit"
	"github.com/anaassss/Project/history"
)

// The saved file gets the ending and a random order; the history keeps the
// usernames without the ending, so they are still never given again.
func TestSaveSuffixShuffleAndBareHistory(t *testing.T) {
	t.Chdir(t.TempDir())
	writeFile(t, "in.txt", "maria.garcia92\nkevin.hollis\ntobiaslindqvist\n")
	hist := historyConfig{Path: "h"}
	plainDir, savedDir := t.TempDir(), t.TempDir()
	opts := edit.Options{Unique: true}
	if _, err := editFile(claude(), "in.txt", opts, 300, 1, plainDir, nil, historyConfig{}, saveOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := editFile(claude(), "in.txt", opts, 300, 1, savedDir, nil, hist, saveOptions{Suffix: "@hotmail.com", Shuffle: true}); err != nil {
		t.Fatal(err)
	}
	plain := readLines(t, mustGlob(t, plainDir+"/edited_*.txt"))
	saved := readLines(t, mustGlob(t, savedDir+"/edited_*.txt"))
	var bare []string
	for _, l := range saved {
		name, ok := strings.CutSuffix(l, "@hotmail.com")
		if !ok || strings.Contains(name, "@") {
			t.Fatalf("saved %q, want a username and @hotmail.com", l)
		}
		bare = append(bare, name)
	}
	if slices.Equal(bare, plain) {
		t.Error("saved in the same order as made: not shuffled")
	}
	sortedBare, sortedPlain := slices.Sorted(slices.Values(bare)), slices.Sorted(slices.Values(plain))
	if !slices.Equal(sortedBare, sortedPlain) {
		t.Error("shuffling changed which usernames were saved")
	}

	h, err := history.Open("h")
	if err != nil {
		t.Fatal(err)
	}
	check := func(names []string) []bool {
		hashes := make([]uint64, len(names))
		for i, n := range names {
			hashes[i] = history.Hash(history.Exact, n)
		}
		seen, err := h.Seen(history.Exact, hashes, nil)
		if err != nil {
			t.Fatal(err)
		}
		return seen
	}
	for i, ok := range check(bare) {
		if !ok {
			t.Fatalf("history doesn't have %q", bare[i])
		}
	}
	if slices.Contains(check(saved[:20]), true) {
		t.Error("history has usernames with @hotmail.com")
	}
}

// Shuffling more than one bucket in memory keeps every line once.
func TestFinishFileManyBuckets(t *testing.T) {
	dir := t.TempDir()
	var in strings.Builder
	const n = 300_000
	for i := range n {
		fmt.Fprintf(&in, "user.name%d\n", i)
	}
	src := filepath.Join(dir, "in.txt")
	writeFile(t, src, in.String())
	old := shuffleBucketSize
	shuffleBucketSize = 1 << 20 // several buckets
	defer func() { shuffleBucketSize = old }()
	out, err := finishFile(src, dir, saveOptions{Suffix: "@x.com", Shuffle: true}, 7, nil)
	if err != nil {
		t.Fatal(err)
	}
	lines := readLines(t, out)
	if len(lines) != n {
		t.Fatalf("%d lines, want %d", len(lines), n)
	}
	firstHalf := 0
	for i, l := range lines[:1000] {
		if !strings.HasSuffix(l, "@x.com") {
			t.Fatalf("line %d = %q", i, l)
		}
		var k int
		fmt.Sscanf(strings.TrimSuffix(strings.TrimPrefix(l, "user.name"), "@x.com"), "%d", &k)
		if k < n/2 {
			firstHalf++
		}
	}
	if firstHalf < 400 || firstHalf > 600 { // a fair shuffle puts about half there
		t.Errorf("%d of the first 1000 come from the first half", firstHalf)
	}
	slices.Sort(lines)
	if len(slices.Compact(lines)) != n {
		t.Error("a line was lost or doubled")
	}
	if tmp, _ := filepath.Glob(filepath.Join(dir, ".edited-shuffle-*")); len(tmp) != 0 {
		t.Errorf("left %v behind", tmp)
	}
	os.Remove(out)
}

func TestParseSuffix(t *testing.T) {
	for in, want := range map[string]string{"@hotmail.com": "@hotmail.com", " @gmail.com ": "@gmail.com", "none": "", "NONE": "", "-": ""} {
		if got, err := parseSuffix(in); err != nil || got != want {
			t.Errorf("parseSuffix(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	if _, err := parseSuffix("@a b.com"); err == nil {
		t.Error("an ending with a space was accepted")
	}
}

// Usernames saved with an ending can be edited and loaded into the history
// again: the part from the @ on is left out.
func TestEndingIgnoredWhenReadBack(t *testing.T) {
	t.Chdir(t.TempDir())
	writeFile(t, "given.txt", "maria.garcia92@hotmail.com\nkevin.hollis@hotmail.com\n")
	if _, err := importHistory("h", []string{"given.txt"}, nil); err != nil {
		t.Fatal(err)
	}
	h, _ := history.Open("h")
	seen, err := h.Seen(history.Exact, []uint64{history.Hash(history.Exact, "maria.garcia92")}, nil)
	if err != nil || !seen[0] {
		t.Errorf("maria.garcia92 not remembered from maria.garcia92@hotmail.com: %v", err)
	}
	dir := t.TempDir()
	if _, err := editFile(claude(), "given.txt", edit.Options{Unique: true}, 50, 1, dir, nil, historyConfig{}, saveOptions{}); err != nil {
		t.Fatal(err)
	}
	for _, l := range readLines(t, mustGlob(t, dir+"/edited_*.txt")) {
		if strings.Contains(l, "@") || l == "maria.garcia92" || l == "kevin.hollis" {
			t.Errorf("edit %q of an email address", l)
		}
	}
}
