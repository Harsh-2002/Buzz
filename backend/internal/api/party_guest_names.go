package api

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// Guest display names. A guest chooses its own name, so the name is the one
// piece of attacker-controlled text shown next to the host's moderation list
// and to other guests. The rules below keep a name visible, unambiguous and
// hard to pass off as the host or another guest. The server decides; the
// frontend only mirrors them to save a round trip.
//
//   - The stored name is NFC-normalised, whitespace-collapsed and 1-24 runes.
//   - Control characters, Unicode format characters (zero-width, bidi), angle
//     brackets, variation selectors (except the two emoji selectors), the
//     Other_Default_Ignorable code points and the blank-glyph letters (Hangul
//     fillers, Braille blank, Khmer inherent vowels, the combining grapheme
//     joiner) are refused, as are private-use and unassigned code points.
//   - A combining mark needs a visible base and a base carries at most
//     maxGuestNameMarks of them.
//   - Uniqueness and the reserved-word check use a "skeleton": NFKC, a
//     confusable fold of look-alike letters and digits, lower case, marks
//     removed and separators dropped. "Ηοst" (Greek), "ｈｏｓｔ" (fullwidth)
//     and "h0st" are all `host`.

const maxGuestNameMarks = 2

// guestReservedWords are names a guest may not take, whatever their spelling.
var guestReservedWords = []string{"host", "system", "you", "admin", "owner"}

// guestReservedSkeletons is guestReservedWords in skeleton form.
var guestReservedSkeletons = func() map[string]struct{} {
	out := make(map[string]struct{}, len(guestReservedWords))
	for _, word := range guestReservedWords {
		out[guestNameSkeleton(word)] = struct{}{}
	}
	return out
}()

// guestNameRuneAllowed reports whether char may appear in a guest name.
func guestNameRuneAllowed(char rune) bool {
	switch char {
	case 0xfe0e, 0xfe0f:
		// Text and emoji presentation selectors make emoji names work.
		return true
	case '<', '>',
		0x034f,         // combining grapheme joiner: invisible
		0x115f, 0x1160, // Hangul Choseong / Jungseong fillers
		0x17b4, 0x17b5, // Khmer inherent vowels
		0x2800,         // Braille pattern blank
		0x3164, 0xffa0: // Hangul filler, halfwidth Hangul filler
		return false
	}
	if !partyNameRuneAllowed(char) { // controls and Unicode format characters
		return false
	}
	if unicode.IsSpace(char) { // collapsed to one ASCII space later
		return true
	}
	if unicode.Is(unicode.Variation_Selector, char) || unicode.Is(unicode.Other_Default_Ignorable_Code_Point, char) {
		return false
	}
	// IsPrint refuses private-use, unassigned and surrogate code points.
	return unicode.IsPrint(char)
}

// cleanGuestName normalises and validates a guest display name. The check
// depends only on the name, never on the invite or the room.
func cleanGuestName(raw string) (string, bool) {
	if len(raw) > 4*maxGuestNameRunes*2 || !utf8.ValidString(raw) {
		return "", false
	}
	raw = norm.NFC.String(raw)
	for _, char := range raw {
		if !guestNameRuneAllowed(char) {
			return "", false
		}
	}
	name := strings.Join(strings.Fields(raw), " ")
	if count := utf8.RuneCountInString(name); count == 0 || count > maxGuestNameRunes {
		return "", false
	}
	// Marks need a visible base, and a base carries only a few.
	var base rune
	marks := 0
	for _, char := range name {
		switch {
		case char == ' ':
			base, marks = ' ', 0
		case unicode.Is(unicode.M, char):
			if base == 0 || base == ' ' {
				return "", false
			}
			if marks++; marks > maxGuestNameMarks {
				return "", false
			}
		default:
			base, marks = char, 0
		}
	}
	return name, true
}

// guestConfusables maps letters and digits that look like a Latin letter to
// that letter. Entries are case-sensitive and applied before lower-casing, so
// capital Greek Η (which looks like H) and small η (which looks like n) can
// differ. Combining marks are stripped later; precomposed letters are folded
// by NFKC and by the next pass. This is a compact, deliberate subset of the
// Unicode confusables data: the Latin look-alikes of Cyrillic, Greek and a few
// other scripts, plus the common digit and symbol substitutions.
var guestConfusables = map[rune]rune{
	// ASCII look-alikes of i (I, l, 1, |) and the usual leetspeak.
	'I': 'i', 'l': 'i', '1': 'i', '|': 'i', '0': 'o', '3': 'e', '5': 's', '@': 'a', '$': 's',
	0x0131: 'i', 0x0269: 'i', 0x01c0: 'i', // dotless i, iota, dental click

	// Cyrillic.
	0x0410: 'a', 0x0430: 'a', 0x0412: 'b', 0x0415: 'e', 0x0435: 'e', 0x041a: 'k', 0x043a: 'k',
	0x041c: 'm', 0x041d: 'h', 0x043d: 'h', 0x041e: 'o', 0x043e: 'o', 0x0420: 'p', 0x0440: 'p',
	0x0421: 'c', 0x0441: 'c', 0x0422: 't', 0x0442: 't', 0x0423: 'y', 0x0443: 'y', 0x0425: 'x', 0x0445: 'x',
	0x0406: 'i', 0x0456: 'i', 0x0408: 'j', 0x0458: 'j', 0x0405: 's', 0x0455: 's', 0x04ba: 'h', 0x04bb: 'h',
	0x0501: 'd', 0x051b: 'q', 0x051d: 'w', 0x04c0: 'i', 0x04cf: 'i',

	// Greek.
	0x0391: 'a', 0x03b1: 'a', 0x0392: 'b', 0x0395: 'e', 0x03b5: 'e', 0x0396: 'z', 0x0397: 'h', 0x03b7: 'n',
	0x0399: 'i', 0x03b9: 'i', 0x039a: 'k', 0x03ba: 'k', 0x039c: 'm', 0x039d: 'n', 0x03bd: 'v', 0x039f: 'o',
	0x03bf: 'o', 0x03a1: 'p', 0x03c1: 'p', 0x03a4: 't', 0x03c4: 't', 0x03a5: 'y', 0x03c5: 'u', 0x03a7: 'x',
	0x03c7: 'x', 0x03c9: 'w', 0x03b3: 'y', 0x03bc: 'u',

	// Armenian.
	0x0585: 'o', 0x057d: 'u',
}

// guestSeparator reports characters dropped from a skeleton, so spacing and
// punctuation cannot be used to dodge a reserved word or a uniqueness check.
func guestSeparator(char rune) bool {
	switch char {
	case '.', '\'', 0x2019, 0x00b7, 0x2022:
		return true
	}
	return unicode.IsSpace(char) || unicode.Is(unicode.Pd, char) || unicode.Is(unicode.Pc, char)
}

// foldGuestName is one pass of the skeleton transform.
func foldGuestName(in string) string {
	var mapped strings.Builder
	for _, char := range norm.NFKC.String(in) {
		if to, ok := guestConfusables[char]; ok {
			char = to
		}
		mapped.WriteRune(char)
	}
	decomposed := norm.NFKD.String(strings.ToLower(mapped.String()))
	var kept, all strings.Builder
	for _, char := range decomposed {
		if unicode.Is(unicode.Mn, char) {
			continue
		}
		all.WriteRune(char)
		if !guestSeparator(char) {
			kept.WriteRune(char)
		}
	}
	if kept.Len() > 0 {
		return norm.NFKC.String(kept.String())
	}
	return norm.NFKC.String(all.String())
}

// guestNameSkeleton reduces a name to the form compared for reserved words and
// uniqueness. It repeats the fold until it is stable, so skeleton(skeleton(x))
// equals skeleton(x).
func guestNameSkeleton(name string) string {
	skeleton := name
	for range 4 {
		next := foldGuestName(skeleton)
		if next == skeleton {
			break
		}
		skeleton = next
	}
	return skeleton
}

func guestNameReserved(name string) bool {
	_, reserved := guestReservedSkeletons[guestNameSkeleton(name)]
	return reserved
}
