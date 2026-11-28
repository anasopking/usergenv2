package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"

	"github.com/anaassss/Project/knowledge"
	"github.com/anaassss/Project/markov"
)

// Model management shown in the menu: what the model knows, and erasing it.

const topShown = 10 // most common words and numbers listed by describeModel

// describeModel prints what m, saved at path, has learned.
func describeModel(w io.Writer, path string, m *markov.Model) {
	s := m.Stats()
	fmt.Fprintf(w, "  Model file   %s\n", fileLabel(path))
	fmt.Fprintf(w, "  Usernames    %s learned", formatCount(int(s.Names)))
	if s.Names > 0 {
		fmt.Fprintf(w, ", %d-%d characters (average %.1f)", s.MinLen, s.MaxLen, float64(s.TotalLen)/float64(s.Names))
	}
	fmt.Fprintln(w)
	fmt.Fprintf(w, "  Patterns     %s, using %d characters of context\n", formatCount(m.Patterns()), m.Order())
	words, numbers := m.Vocabulary()
	fmt.Fprintf(w, "  Words        %s%s\n", formatCount(words), mostCommonList(topWords(m, topShown)))
	fmt.Fprintf(w, "  Numbers      %s%s\n", formatCount(numbers), mostCommonList(m.TopNumbers(topShown)))
	if shapes := m.Shapes(topShapes); len(shapes) > 0 {
		var parts []string
		for _, sh := range shapes {
			parts = append(parts, fmt.Sprintf("%s %.0f%%", markov.ShapeLabel(sh.Pattern), 100*float64(sh.Count)/float64(s.Names)))
		}
		fmt.Fprintf(w, "  Shapes       %s\n", strings.Join(parts, ", "))
	}
}

// topShapes is how many of a model's most common shapes describeModel lists.
const topShapes = 5

// fileLabel names the file a model at path is actually read from, with its
// size: the old-format file when only that exists.
func fileLabel(path string) string {
	note := ""
	info, err := os.Stat(path)
	if err != nil && path == defaultModel {
		if info, err = os.Stat(legacyModel); err == nil {
			path, note = legacyModel, ", old format; converted on next training"
		}
	}
	if err != nil {
		return path
	}
	size := fmt.Sprintf("%.1f MB", float64(info.Size())/1e6)
	if info.Size() < 1e6 {
		size = fmt.Sprintf("%.1f KB", float64(info.Size())/1e3)
	}
	return fmt.Sprintf("%s (%s%s)", path, size, note)
}

// topWords returns m's n most common words, leaving out affixes like xx
// and the, which frame names but say little about them.
func topWords(m *markov.Model, n int) []string {
	words := slices.DeleteFunc(m.TopWords(4*n), markov.IsAffix)
	return words[:min(n, len(words))]
}

func mostCommonList(items []string) string {
	if len(items) == 0 {
		return ""
	}
	return "; most common: " + strings.Join(items, ", ")
}

// clearModel erases everything learned by deleting the model at path. For
// the default path it also deletes the old-format model that loadModel
// would otherwise fall back to, so cleared knowledge can't reappear.
func clearModel(path string) error {
	paths := []string{path}
	if path == defaultModel {
		paths = append(paths, legacyModel)
	}
	for _, p := range paths {
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// Knowledge choices for Edit.
const (
	ownKnowledge    = "own"
	claudeKnowledge = "claude"
	bothKnowledge   = "both"
)

var knowledgeChoices = []string{ownKnowledge, claudeKnowledge, bothKnowledge}

var errNoOwnKnowledge = errors.New("you haven't trained your own knowledge yet")

// knowledgeFor returns the models to use for choice, given the user's own
// model (nil if nothing is trained). For both without own knowledge it
// uses Claude's alone and returns a note saying so.
func knowledgeFor(choice string, own *markov.Model) ([]*markov.Model, string, error) {
	switch choice {
	case ownKnowledge:
		if own == nil {
			return nil, "", errNoOwnKnowledge
		}
		return []*markov.Model{own}, "", nil
	case claudeKnowledge:
		return []*markov.Model{knowledge.Model()}, "", nil
	case bothKnowledge:
		if own == nil {
			return []*markov.Model{knowledge.Model()}, "No own knowledge yet, so using Claude's.", nil
		}
		return []*markov.Model{own, knowledge.Model()}, "", nil
	}
	return nil, "", fmt.Errorf("unknown knowledge %q: use own, claude or both", choice)
}

// ownOrNil loads the user's model, or returns nil if nothing is trained.
func ownOrNil(path string) (*markov.Model, error) {
	m, err := loadModel(path)
	if errors.Is(err, errNoModel) {
		return nil, nil
	}
	return m, err
}

// describeClaude prints what Claude's built-in knowledge contains.
func describeClaude(w io.Writer) {
	m := knowledge.Model()
	words, _ := m.Vocabulary()
	fmt.Fprintf(w, "  Email-style  %s usernames, %s words%s\n",
		formatCount(int(m.Stats().Names)), formatCount(words), mostCommonList(topWords(m, 6)))
}
