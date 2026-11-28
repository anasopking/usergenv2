package markov

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// lexicon knows a few first and last names.
func lexicon(first, last []string) Lexicon {
	return func(w string) (bool, bool) {
		f, l := slices.Contains(first, w), slices.Contains(last, w)
		return f, f || l
	}
}

func learnAll(t *testing.T, m *Model, lex Lexicon, names ...string) LearnResult {
	t.Helper()
	res, err := m.LearnFromWith(strings.NewReader(strings.Join(names, "\n")), LearnOptions{Lexicon: lex, Discover: true})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestLearnSplitsRunTogetherNames(t *testing.T) {
	m, _ := New(3)
	lex := lexicon([]string{"maria", "kevin", "anna", "chris", "tina", "christina"}, []string{"garcia", "smith"})
	learnAll(t, m, lex, "mariagarcia92", "annasmith2004", "christina07", "kevin1999")
	for w, want := range map[string]bool{
		"maria": true, "garcia": true, "anna": true, "smith": true,
		"christina": true, "kevin": true, // names on their own
		"chris": false, "tina": false, // a known whole name is never cut
		"mariag": false, "arcia": false, "mariagarcia": false,
	} {
		if got := m.HasWord(w); got != want {
			t.Errorf("learned %q = %v, want %v", w, got, want)
		}
	}
	if lead, follow := m.Positions("maria"); !lead || follow {
		t.Errorf("maria: lead %v, follow %v; want a first word only", lead, follow)
	}
	if lead, follow := m.Positions("garcia"); lead || !follow {
		t.Errorf("garcia: lead %v, follow %v; want a later word only", lead, follow)
	}
}

// Words learned from names that show them split names that don't, without
// any lexicon.
func TestLearnSplitsWithLearnedWords(t *testing.T) {
	m, _ := New(3)
	learnAll(t, m, nil, "maria.garcia", "kayla.brook")
	learnAll(t, m, nil, "kaylagarcia07", "mariabrook1990")
	if got := m.words["garcia"]; got < 2 {
		t.Errorf("garcia counted %d times, want 2 or more", got)
	}
	if m.HasWord("kaylagarcia") {
		t.Error("learned the run-together kaylagarcia whole")
	}
}

// A new word next to a known one is learned once it comes in two different
// names; once is not enough.
func TestLearnNewWordsFromOneKnownHalf(t *testing.T) {
	m, _ := New(3)
	lex := lexicon([]string{"kevin", "amanda", "lucas"}, []string{"garcia", "smith"})
	learnAll(t, m, lex,
		"kevinhollis1", "amandahollis", // hollis after two first names
		"kevinzorbek", "kevinzorbek7", // zorbek after one only, if twice
		"brixtongarcia", "brixtonsmith", "quellagarcia", // brixton before two last names, quella one
	)
	for w, want := range map[string]bool{"hollis": true, "zorbek": false} {
		if got := m.HasWord(w); got != want {
			t.Errorf("learned %q = %v, want %v", w, got, want)
		}
	}
	if !m.HasWord("brixton") || m.HasWord("quella") {
		t.Errorf("brixton (before 2 names) learned %v, quella (1) learned %v", m.HasWord("brixton"), m.HasWord("quella"))
	}
	// What was learned splits more on the next pass: lucashollis.
	m2, _ := New(3)
	learnAll(t, m2, lex, "kevinhollis1", "amandahollis", "lucashollis")
	if m2.words["hollis"] < 3 {
		t.Errorf("hollis counted %d times, want 3", m2.words["hollis"])
	}
}

// A run-together word no split explains is learned whole once it makes up
// three names.
func TestLearnRepeatedWholeWords(t *testing.T) {
	m, _ := New(3)
	learnAll(t, m, nil, "dariwex07", "dariwex96", "dariwex2004", "zorblat1")
	if !m.HasWord("dariwex") {
		t.Error("dariwex, in three names, not learned")
	}
	if m.HasWord("zorblat") {
		t.Error("zorblat, in one name, learned")
	}
}

func TestLearnIgnoresEmailEnding(t *testing.T) {
	m, _ := New(3)
	res := learnAll(t, m, nil, "john.smith@hotmail.com", "maria_garcia@gmail.com")
	if res.Added != 2 || res.RejectedTotal() != 0 {
		t.Fatalf("added %d, rejected %v", res.Added, res.Rejected)
	}
	if !m.HasWord("smith") || !m.Knows("john.smith") {
		t.Error("john.smith@hotmail.com not learned as john.smith")
	}
}

func TestLearnShapes(t *testing.T) {
	m, _ := New(3)
	lex := lexicon([]string{"maria", "kevin"}, []string{"garcia", "hollis"})
	learnAll(t, m, lex, "maria.garcia92", "kevin.hollis07", "mariagarcia1994", "j_smith07", "kevin")
	got := map[string]uint32{}
	for _, s := range m.Shapes(10) {
		got[s.Pattern] = s.Count
	}
	want := map[string]uint32{"w.w2": 2, "wwY": 1, "i_w2": 1, "w": 1}
	if len(got) != len(want) {
		t.Errorf("shapes %v, want %v", got, want)
	}
	for p, c := range want {
		if got[p] != c {
			t.Errorf("shape %q counted %d, want %d", p, got[p], c)
		}
	}
	if s := m.Shapes(1); s[0].Pattern != "w.w2" {
		t.Errorf("most common shape %q, want w.w2", s[0].Pattern)
	}

	// Shapes are saved and loaded.
	path := filepath.Join(t.TempDir(), "m.model")
	if err := m.Save(path); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(loaded.Shapes(10), m.Shapes(10)) {
		t.Errorf("loaded shapes %v, want %v", loaded.Shapes(10), m.Shapes(10))
	}
}

func TestShapeLabel(t *testing.T) {
	for p, want := range map[string]string{"w.w2": "name.name12", "wwY": "namename1999", "i_w4": "x_name1234", "w": "name"} {
		if got := ShapeLabel(p); got != want {
			t.Errorf("ShapeLabel(%q) = %q, want %q", p, got, want)
		}
	}
}

// An initial and a known word run together are not a new word.
func TestLearnSkipsInitialPlusWord(t *testing.T) {
	m, _ := New(3)
	lex := lexicon([]string{"kevin", "amanda", "lucas"}, []string{"farrell"})
	learnAll(t, m, lex, "kevinefarrell", "amandaefarrell", "lucasefarrell")
	if m.HasWord("efarrell") {
		t.Error("learned efarrell from kevin + e + farrell")
	}
}

// Without Discover, run-together names teach no words, as before.
func TestLearnWithoutDiscover(t *testing.T) {
	m, _ := New(3)
	lex := lexicon([]string{"maria"}, []string{"garcia"})
	_, err := m.LearnFromWith(strings.NewReader("mariagarcia92\ndariwex1\ndariwex2\ndariwex3\n"), LearnOptions{Lexicon: lex})
	if err != nil {
		t.Fatal(err)
	}
	if m.HasWord("maria") || m.HasWord("dariwex") {
		t.Error("learned words without Discover")
	}
	if s := m.Shapes(1); len(s) == 0 || s[0].Pattern != "w1" {
		t.Errorf("shapes %v, want dariwex1's w1 first", s)
	}
}
