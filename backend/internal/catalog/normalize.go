package catalog

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

var opaqueIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// NormalizeName applies the contract's NFKC, trim, White_Space collapse, and
// Unicode lowercase sequence.
func NormalizeName(value string) string {
	value = norm.NFKC.String(value)
	value = strings.TrimSpace(value)
	var out strings.Builder
	out.Grow(len(value))
	space := false
	for _, r := range value {
		if unicode.Is(unicode.White_Space, r) {
			space = true
			continue
		}
		if space && out.Len() > 0 {
			out.WriteByte(' ')
		}
		space = false
		out.WriteRune(r)
	}
	return strings.ToLower(out.String())
}

func DisplayName(value string) string { return strings.TrimSpace(value) }

func ArtistID(libraryID, normalizedName string) string {
	return hashedID("art-", "artist", libraryID, normalizedName, 12)
}

func GenreID(libraryID, normalizedName string) string {
	return hashedID("gen-", "genre", libraryID, normalizedName, 12)
}

func AlbumID(libraryID, sourceID string) string {
	return hashedID("alb-", "album", libraryID, sourceID, 20)
}

func TrackID(libraryID, sourceID string) string {
	return hashedID("trk-", "track", libraryID, sourceID, 20)
}

func MediaSourceID(sourceID string) string {
	return hashedID("src-", "source", "", sourceID, 20)
}

func LibraryID(sourceID string) string {
	return hashedID("lib-", "library", "", sourceID, 20)
}

func UserID(sourceID string) string {
	return hashedID("usr-", "user", "", sourceID, 20)
}

func hashedID(prefix, domain, libraryID, value string, length int) string {
	sum := sha256.Sum256([]byte(domain + "\x00" + libraryID + "\x00" + value))
	encoded := hex.EncodeToString(sum[:])
	if length > len(encoded) {
		length = len(encoded)
	}
	return prefix + encoded[:length]
}

func ValidID(id string) bool { return opaqueIDPattern.MatchString(id) }

// CreditMembers splits a credit string that joins several people with ";"
// ("A; B") into the normalized name of each person, in order and without
// repeats. It reports nil for a name that is not such a joined credit: no ";",
// or fewer than two distinct non-empty parts. Only ";" splits. "&", "," and
// "feat." appear inside real single names ("Simon & Garfunkel", "Earth, Wind &
// Fire"), so they are left alone.
func CreditMembers(name string) []string {
	if !strings.Contains(name, ";") {
		return nil
	}
	var members []string
	seen := make(map[string]bool)
	for _, part := range strings.Split(name, ";") {
		key := NormalizeName(part)
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		members = append(members, key)
	}
	if len(members) < 2 {
		return nil
	}
	return members
}
