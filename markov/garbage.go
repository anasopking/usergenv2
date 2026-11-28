package markov

import (
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Scraped username lists are full of entries that would teach the model bad
// habits: emails, numeric IDs, keyboard mashes, placeholders like "[deleted]".
// Check rejects them before they are learned, and Generate applies the same
// rules to its own output.

const (
	MinNameLen = 3
	MaxNameLen = 24

	maxDigitRun     = 4 // a year fits; phone numbers and IDs don't
	maxRepeat       = 3 // "zzz" is fine, "zzzz" is not
	maxChunkRepeat  = 2 // "haha" and "Banana" are fine, "hahaha" is not
	maxConsonantRun = 6 // "FirstStrike" has 6; mashes like "zxcvbnm" have more
	minVowelless    = 6 // Latin letters needed before a lack of vowels counts
	sequenceLen     = 5 // "qwert", "abcde", "lkjhg"
	minHexIDLen     = 8 // "8f3a9c2b", the shape of hashes and UUID chunks
	minHexIDDigits  = 3 // so words like "deadbeef" survive
)

// ErrGarbage is wrapped by every error Check returns.
var ErrGarbage = errors.New("garbage username")

// GarbageError says why Check rejected a name.
type GarbageError struct {
	Reason string
}

func (e *GarbageError) Error() string { return "garbage username: " + e.Reason }
func (e *GarbageError) Unwrap() error { return ErrGarbage }

// placeholders are names that platforms show for missing, default, or system
// accounts. They are rejected alone and with a numeric suffix ("user_123").
var placeholders = map[string]bool{
	"admin": true, "administrator": true, "anon": true, "anonymous": true,
	"automoderator": true, "default": true, "deleted": true, "example": true,
	"guest": true, "member": true, "nan": true, "nil": true, "none": true,
	"null": true, "placeholder": true, "player": true, "removed": true,
	"root": true, "sample": true, "test": true, "testing": true,
	"undefined": true, "unknown": true, "user": true, "username": true,
}

// sequenceSteps[a][b] has bit d set when b follows a along direction d: a
// keyboard row or the alphabet, forwards or backwards. A run of sequenceLen
// letters is sequenceLen-1 steps sharing a direction, which Check finds with
// one table lookup per letter and no hashing.
var sequenceSteps = func() (t [utf8.RuneSelf][utf8.RuneSelf]uint8) {
	for i, s := range []string{"qwertyuiop", "asdfghjkl", "zxcvbnm", "abcdefghijklmnopqrstuvwxyz"} {
		for j := 0; j+1 < len(s); j++ {
			t[s[j]][s[j+1]] |= 1 << (2 * i)
			t[s[j+1]][s[j]] |= 1 << (2*i + 1)
		}
	}
	return t
}()

// hasSequence reports whether lower holds sequenceLen letters in a row along
// a keyboard row or the alphabet. The sequences are ASCII, so following bytes
// finds them even in UTF-8.
func hasSequence(lower []byte) bool {
	// run is the directions shared by the last 1, 2 and 3 steps.
	var run1, run2, run3 uint8
	for i := 1; i < len(lower); i++ {
		a, b := lower[i-1], lower[i]
		var step uint8
		if a < utf8.RuneSelf && b < utf8.RuneSelf {
			step = sequenceSteps[a][b]
		}
		if run3&step != 0 {
			return true
		}
		run1, run2, run3 = step, run1&step, run2&step
	}
	return false
}

// isVowel marks the Latin vowels, y included, in either case.
var isVowel = func() (t [utf8.RuneSelf]bool) {
	for _, c := range []byte("aeiouyAEIOUY") {
		t[c] = true
	}
	return t
}()

// Check returns a *GarbageError if name is not worth learning from.
// Usernames may contain letters in any script, digits, '_', '-' and '.'.
// Check allocates nothing for valid ASCII names, since it runs on every
// candidate edit.
func Check(name string) error {
	reject := func(reason string) error { return &GarbageError{Reason: reason} }

	if !utf8.ValidString(name) {
		return reject("not valid UTF-8")
	}
	n := utf8.RuneCountInString(name)
	if n < MinNameLen {
		return reject("too short")
	}
	if n > MaxNameLen {
		return reject("too long")
	}

	letters, ascii := 0, true
	for _, r := range name {
		ascii = ascii && r < utf8.RuneSelf
		switch {
		case unicode.IsLetter(r):
			letters++
		case unicode.IsDigit(r), r == '_', r == '-', r == '.':
		default:
			return reject("disallowed character")
		}
	}

	// A lowercase copy, kept on the stack for ASCII names.
	var buf [MaxNameLen]byte
	var lower []byte
	if ascii {
		lower = buf[:len(name)]
		for i := range len(name) {
			c := name[i]
			if 'A' <= c && c <= 'Z' {
				c += 'a' - 'A'
			}
			lower[i] = c
		}
	} else {
		lower = []byte(strings.ToLower(name))
	}

	base := len(lower)
	for base > 0 && strings.IndexByte("0123456789_-.", lower[base-1]) >= 0 {
		base--
	}
	if placeholders[string(lower[:base])] {
		return reject("placeholder or auto-generated")
	}
	if letters*2 < n {
		return reject("mostly digits or symbols")
	}
	if isHexID(lower) {
		return reject("looks like an ID")
	}
	if hasSequence(lower) {
		return reject("keyboard or alphabet sequence")
	}
	if (ascii && repeats(lower)) || (!ascii && repeats([]rune(string(lower)))) {
		return reject("repeated pattern")
	}

	digitRun, consonantRun, latin, vowels := 0, 0, 0, 0
	for _, r := range name {
		if unicode.IsDigit(r) {
			if digitRun++; digitRun > maxDigitRun {
				return reject("long run of digits")
			}
		} else {
			digitRun = 0
		}

		if r < utf8.RuneSelf && asciiClass[r]&classKind == uint8(Word) {
			latin++
			if isVowel[r] {
				vowels++
				consonantRun = 0
			} else if consonantRun++; consonantRun > maxConsonantRun {
				return reject("unpronounceable")
			}
		} else {
			consonantRun = 0
		}
	}

	if latin >= minVowelless && vowels == 0 {
		return reject("unpronounceable")
	}
	return nil
}

func isHexID(s []byte) bool {
	if len(s) < minHexIDLen {
		return false
	}
	digits := 0
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
			digits++
		case r < 'a' || r > 'f':
			return false
		}
	}
	return digits >= minHexIDDigits
}

// repeats reports whether a chunk of 1-3 characters repeats back to back more
// often than real names do. Only whole repeats count: "anana" in "Banana" is
// "an" 2.5 times and allowed, "hahaha" is "ha" 3 times and rejected.
func repeats[T byte | rune](runes []T) bool {
	for size := 1; size <= 3; size++ {
		limit := maxChunkRepeat
		if size == 1 {
			limit = maxRepeat
		}
		// Count characters that match the one size positions earlier. A chunk
		// repeated k times back to back gives a run of size*(k-1) matches.
		run := 0
		for i := size; i < len(runes); i++ {
			if runes[i] != runes[i-size] {
				run = 0
				continue
			}
			if run++; run >= size*limit {
				return true
			}
		}
	}
	return false
}
