package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"github.com/Harsh-2002/Buzz/backend/internal/store"
)

// The profile (display) name is a per-account preference shown in the sidebar
// and Settings instead of the raw Jellyfin sign-in name. It is only ever shown
// to its owner: never in another user's response, never to a guest, and never
// used for authorization. The server decides what is a valid name; the
// frontend only mirrors the rules to save a round trip.
//
//   - Stored form: NFC, whitespace runs collapsed to one U+0020, no leading or
//     trailing space, 1–maxProfileNameRunes code points.
//   - Refused: control characters, Unicode format characters (zero-width and
//     bidirectional controls), line and paragraph separators, variation
//     selectors other than the two emoji selectors, Other_Default_Ignorable
//     code points, blank-glyph letters (Hangul fillers, Braille blank, Khmer
//     inherent vowels, the combining grapheme joiner), private-use, surrogate
//     and unassigned code points, and a combining mark without a visible base
//     or past maxProfileNameMarks on one base.
//   - A blank value clears the name, so the Jellyfin name shows again.
const (
	maxProfileNameRunes = 40
	maxProfileNameMarks = 3
	// A name is at most 40 code points of 4 bytes; refuse bigger input before
	// any Unicode work. A body is already capped at maxBodyBytes.
	maxProfileNameInput = 4 * maxProfileNameRunes * 4
)

type profilePreferences struct {
	DisplayName *string `json:"displayName"`
	Revision    int64   `json:"revision"`
}

func newProfilePreferences(prefs store.ProfilePreferences) profilePreferences {
	out := profilePreferences{Revision: prefs.Revision}
	if prefs.DisplayName != "" {
		name := prefs.DisplayName
		out.DisplayName = &name
	}
	return out
}

func (s *Server) getProfile(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.getSessionAuth(w, r)
	if !ok {
		return
	}
	prefs, err := s.store.GetProfile(r.Context(), auth.Session.ServerID, auth.Session.UserID)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "internal", "Could not read your profile name.", 0, "")
		return
	}
	writeJSON(w, http.StatusOK, newProfilePreferences(prefs))
}

func (s *Server) putProfile(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.requireMutation(w, r)
	if !ok {
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	if err != nil {
		writeJSONReadError(w, err)
		return
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil {
		writeJSONReadError(w, err)
		return
	}
	if fields == nil { // the JSON literal null
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Send a JSON object with displayName.", 0, "")
		return
	}
	raw, present := fields["displayName"]
	if !present {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Send displayName, or null to clear it.", 0, "displayName")
		return
	}
	var expected *int64
	for field, value := range fields {
		switch field {
		case "displayName":
		case "revision":
			var revision int64
			if err := json.Unmarshal(value, &revision); err != nil || revision < 0 || bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
				writeAPIError(w, http.StatusBadRequest, "invalid_request", "revision must be a non-negative integer.", 0, "revision")
				return
			}
			expected = &revision
		default:
			writeAPIError(w, http.StatusBadRequest, "invalid_request", "Use displayName and an optional revision.", 0, "")
			return
		}
	}
	var name string
	if trimmed := bytes.TrimSpace(raw); !bytes.Equal(trimmed, []byte("null")) {
		var text string
		if err := json.Unmarshal(raw, &text); err != nil {
			writeAPIError(w, http.StatusBadRequest, "invalid_request", "displayName must be text or null.", 0, "displayName")
			return
		}
		clean, problem := cleanProfileName(text)
		if problem != "" {
			writeAPIError(w, http.StatusBadRequest, "invalid_name", problem, 0, "displayName")
			return
		}
		name = clean
	}
	prefs, err := s.store.UpdateProfile(r.Context(), auth.Session.ServerID, auth.Session.UserID, name, expected)
	if errors.Is(err, store.ErrConflict) {
		writeAPIError(w, http.StatusConflict, "conflict", "Your profile name changed on another device.", 0, "")
		return
	}
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "internal", "Could not save your profile name.", 0, "")
		return
	}
	writeJSON(w, http.StatusOK, newProfilePreferences(prefs))
}

// profileNameRuneAllowed reports whether char may appear in a profile name
// before whitespace is collapsed. Controls are refused here, so only Unicode
// space separators survive to the collapse step.
func profileNameRuneAllowed(char rune) bool {
	switch char {
	case 0xfe0e, 0xfe0f:
		return true // text and emoji presentation selectors
	case 0x034f, // combining grapheme joiner
		0x115f, 0x1160, // Hangul Choseong / Jungseong fillers
		0x17b4, 0x17b5, // Khmer inherent vowels
		0x2800,         // Braille pattern blank
		0x3164, 0xffa0: // Hangul filler, halfwidth Hangul filler
		return false
	}
	if unicode.IsControl(char) || unicode.In(char, unicode.Cf, unicode.Zl, unicode.Zp, unicode.Cs, unicode.Co) {
		return false
	}
	if unicode.Is(unicode.Variation_Selector, char) || unicode.Is(unicode.Other_Default_Ignorable_Code_Point, char) {
		return false
	}
	if unicode.Is(unicode.Zs, char) {
		return true // collapsed to a single ASCII space below
	}
	// IsPrint refuses the remaining unassigned (Cn) code points.
	return unicode.IsPrint(char)
}

// cleanProfileName returns the stored form of a name. An empty result with no
// problem means "clear the name". problem is a safe, displayable message.
func cleanProfileName(raw string) (name, problem string) {
	if len(raw) > maxProfileNameInput || !utf8.ValidString(raw) {
		return "", profileNameInvalid
	}
	raw = norm.NFC.String(raw)
	for _, char := range raw {
		if !profileNameRuneAllowed(char) {
			return "", profileNameInvalid
		}
	}
	name = strings.Join(strings.Fields(raw), " ")
	if name == "" {
		return "", ""
	}
	if utf8.RuneCountInString(name) > maxProfileNameRunes {
		return "", profileNameTooLong
	}
	var base rune
	marks := 0
	for _, char := range name {
		switch {
		case char == ' ':
			base, marks = ' ', 0
		case unicode.Is(unicode.M, char):
			if base == 0 || base == ' ' {
				return "", profileNameInvalid
			}
			if marks++; marks > maxProfileNameMarks {
				return "", profileNameInvalid
			}
		default:
			base, marks = char, 0
		}
	}
	return name, ""
}

const (
	profileNameInvalid = "Use letters, numbers, symbols or emoji, without hidden or control characters."
	profileNameTooLong = "Use 40 characters or fewer."
)
