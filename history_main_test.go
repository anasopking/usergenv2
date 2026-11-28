package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anaassss/Project/edit"
	"github.com/anaassss/Project/history"
	"github.com/anaassss/Project/knowledge"
	"github.com/anaassss/Project/markov"
)

func claude() []*markov.Model { return []*markov.Model{knowledge.Model()} }

// editTwice edits list1 then list2 (seeds 1 and 2) with hist, and returns
// the two results.
func editTwice(t *testing.T, hist historyConfig, list1, list2 string) ([]string, []string) {
	t.Helper()
	opts := edit.Options{Max: 50, Unique: true}
	var results [2][]string
	for i, list := range []string{list1, list2} {
		writeFile(t, "in.txt", list)
		dir := t.TempDir()
		if _, err := editFile(claude(), "in.txt", opts, uint64(i+1), dir, nil, hist); err != nil {
			t.Fatal(err)
		}
		if files, _ := filepath.Glob(dir + "/edited_*.txt"); len(files) == 1 {
			results[i] = readLines(t, files[0])
		} // none: every edit was given before
	}
	return results[0], results[1]
}

func TestHistoryStopsRepeatsAcrossLists(t *testing.T) {
	t.Chdir(t.TempDir())
	// The same names in both lists: without a history the edits overlap.
	list := "maria.garcia92\nkevin.hollis\ntobiaslindqvist\n"
	a, b := editTwice(t, historyConfig{}, list, list)
	if overlap(a, b, markov.FoldHash) == 0 {
		t.Fatal("test is too weak: without a history the lists don't overlap")
	}

	hist := historyConfig{Path: "h"}
	a, b = editTwice(t, hist, list, list)
	if n := overlap(a, b, markov.FoldHash); n > 0 {
		t.Errorf("%d usernames given twice with the history on", n)
	}
	// Generate doesn't repeat them either.
	names, _, err := generateNew(claude(), 300, markov.GenerateOptions{MinLen: 4, MaxLen: 16, Temperature: 1}, true, 9, hist, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if n := overlap(append(a, b...), names, markov.FoldHash); n > 0 {
		t.Errorf("Generate gave %d edited usernames again", n)
	}
}

func TestHistorySameDigits(t *testing.T) {
	t.Chdir(t.TempDir())
	hist := historyConfig{Path: "h", SameDigits: true}
	digitless := func(s string) uint64 { return history.Hash(history.Digitless, s) }
	list := "maria.garcia92\nkevin.hollis\ndariwex07\n"
	a, b := editTwice(t, hist, list, list)
	if n := overlap(a, b, digitless); n > 0 {
		t.Errorf("%d names given again with other digits", n)
	}
	for _, list := range [][]string{a, b} {
		if n := len(list) - distinct(list, digitless); n > 0 {
			t.Errorf("%d names differing only in digits within one result: %v", n, list)
		}
	}
}

func TestHistoryImportThenEdit(t *testing.T) {
	t.Chdir(t.TempDir())
	// Edit once without a history, as before it existed, saving everything.
	list := "maria.garcia92\nkevin.hollis\n"
	old, _ := editTwice(t, historyConfig{}, list, list)
	writeFile(t, "everything.txt", strings.Join(old, "\n")+"\n")

	summary, err := importHistory("h", []string{"everything.txt"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, summary, "Added "+formatCount(len(old))+" usernames")
	first, again := editTwice(t, historyConfig{Path: "h"}, list, list)
	if n := overlap(old, append(first, again...), markov.FoldHash); n > 0 {
		t.Errorf("%d imported usernames given again", n)
	}
}

func TestMenuHistory(t *testing.T) {
	t.Chdir(t.TempDir())
	writeFile(t, "given.txt", "maria.garcia92\nkevin.hollis\n")
	writeFile(t, "mine.txt", "maria.garcia92\n")
	got := runMenu(t,
		"7", "1", "given.txt", "0", // import
		"2", "", "", "2", "", "mine.txt", // edit
		"7", "2", "yes", "0", // clear
		"0",
	)
	mustContain(t, got,
		"7 - History (usernames never given twice)",
		"Empty: nothing given yet.",
		"Added 2 usernames to the history",
		"You can delete that file now",
		"different digits make a new name",
		"History cleared.",
	)
	if !strings.Contains(got, "Remembers    2 usernames") {
		t.Errorf("history info missing after import:\n%s", got)
	}
	if _, err := os.Stat(defaultHistory); !os.IsNotExist(err) {
		t.Errorf("history still there after clear: %v", err)
	}
}

func overlap(a, b []string, key func(string) uint64) int {
	in := map[uint64]bool{}
	for _, s := range a {
		in[key(s)] = true
	}
	n := 0
	for _, s := range b {
		if in[key(s)] {
			n++
		}
	}
	return n
}

func distinct(list []string, key func(string) uint64) int {
	m := map[uint64]bool{}
	for _, s := range list {
		m[key(s)] = true
	}
	return len(m)
}
