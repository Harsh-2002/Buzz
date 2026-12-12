package api

import (
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

func TestProfileNameCleanerRoundTripsStoredForm(t *testing.T) {
	// The stored form is a fixed point: cleaning it again changes nothing.
	for _, raw := range []string{"Sam", "  a  b ", "é", "Amélie", "😀😀", "a\u00a0b\u3000c", strings.Repeat("é", 40)} {
		name, problem := cleanProfileName(raw)
		if problem != "" {
			t.Fatalf("%q: %s", raw, problem)
		}
		if again, problem := cleanProfileName(name); problem != "" || again != name {
			t.Fatalf("%q -> %q -> %q (%q)", raw, name, again, problem)
		}
	}
	if name, problem := cleanProfileName(" \t"); problem == "" {
		t.Fatalf("a tab is a control character, got %q", name)
	}
	if name, problem := cleanProfileName(" \u00a0\u3000 "); problem != "" || name != "" {
		t.Fatalf("blank spaces clear the name, got %q %q", name, problem)
	}
}

func FuzzProfileName(f *testing.F) {
	for _, seed := range []string{
		"Sam", "  a  b ", "", "<b>", "x\u202e", "😀😀😀", strings.Repeat("é", 40), strings.Repeat("é", 41), "\x00", "a\u00a0b",
		"\u3164", "\u2800", "a\u034fb", "Z" + strings.Repeat("ͅ", 8), "José", "❤\ufe0f", "́a", "a\u200db",
		"\xff\xfe", "\u2028", "Sa\ufe00m",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		name, problem := cleanProfileName(raw)
		if problem != "" {
			if name != "" {
				t.Fatalf("rejected %q but returned %q", raw, name)
			}
			return
		}
		if name == "" {
			return // a blank value clears the name
		}
		if count := utf8.RuneCountInString(name); count > maxProfileNameRunes || !utf8.ValidString(name) ||
			!norm.NFC.IsNormalString(name) || name != strings.TrimSpace(name) || strings.Contains(name, "  ") {
			t.Fatalf("accepted %q -> %q", raw, name)
		}
		marks, base := 0, rune(0)
		for _, char := range name {
			if unicode.IsControl(char) || unicode.In(char, unicode.Cf, unicode.Zl, unicode.Zp, unicode.Cs, unicode.Co) ||
				char != ' ' && unicode.Is(unicode.Z, char) || !unicode.IsPrint(char) && char != ' ' {
				t.Fatalf("accepted unsafe rune %U in %q", char, name)
			}
			switch char {
			case 0x034f, 0x115f, 0x1160, 0x17b4, 0x17b5, 0x2800, 0x3164, 0xffa0:
				t.Fatalf("accepted blank glyph %U in %q", char, name)
			}
			if unicode.Is(unicode.Variation_Selector, char) && char != 0xfe0e && char != 0xfe0f {
				t.Fatalf("accepted variation selector %U in %q", char, name)
			}
			if unicode.Is(unicode.M, char) {
				if base == 0 || base == ' ' {
					t.Fatalf("mark without a base in %q", name)
				}
				if marks++; marks > maxProfileNameMarks {
					t.Fatalf("too many marks in %q", name)
				}
			} else {
				base, marks = char, 0
			}
		}
		if again, problem := cleanProfileName(name); problem != "" || again != name {
			t.Fatalf("not idempotent: %q -> %q (%q)", name, again, problem)
		}
	})
}
