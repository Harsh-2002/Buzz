package api_test

import (
	"context"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"
)

type suggestionItem struct {
	Type     string         `json:"type"`
	ID       string         `json:"id"`
	Title    string         `json:"title"`
	Subtitle string         `json:"subtitle"`
	Reason   string         `json:"reason"`
	Signals  []string       `json:"signals"`
	Track    map[string]any `json:"track"`
}

type suggestionResponse struct {
	Items       []suggestionItem `json:"items"`
	GeneratedAt string           `json:"generatedAt"`
}

func (h *harness) suggestions(t *testing.T, playlistID, query string) (int, suggestionResponse, []byte) {
	t.Helper()
	path := "/api/v1/playlists/" + playlistID + "/suggestions"
	if query != "" {
		path += "?" + query
	}
	resp, data := h.do(http.MethodGet, path, "", nil)
	if resp.StatusCode != http.StatusOK {
		return resp.StatusCode, suggestionResponse{}, data
	}
	return resp.StatusCode, decodeResponse[suggestionResponse](t, data), data
}

func suggestionIDs(items []suggestionItem) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, item.ID)
	}
	return out
}

func contains(values []string, want string) bool {
	for _, v := range values {
		if v == want {
			return true
		}
	}
	return false
}

func TestPlaylistSuggestionsContract(t *testing.T) {
	h := newHarnessMode(t, "hybrid")
	h.login("Demo A", "fixture-usr-a", "sugg-device-a")
	seeds := []string{"trk-101", "trk-102", "trk-105"}
	created := createPlaylist(t, h, "Morning Drive", seeds)

	status, got, raw := h.suggestions(t, created.ID, "")
	if status != http.StatusOK {
		t.Fatalf("status = %d: %s", status, raw)
	}
	if len(got.Items) == 0 {
		t.Fatalf("no suggestions: %s", raw)
	}
	if _, err := time.Parse(time.RFC3339Nano, got.GeneratedAt); err != nil {
		t.Fatalf("generatedAt = %q", got.GeneratedAt)
	}
	artists := map[string]int{}
	for _, item := range got.Items {
		if item.Type != "track" || item.Reason != "Fits “Morning Drive”." {
			t.Fatalf("item shape = %+v", item)
		}
		if len(item.Signals) == 0 || len(item.Signals) > 3 {
			t.Fatalf("%s signals = %v", item.ID, item.Signals)
		}
		if contains(seeds, item.ID) {
			t.Fatalf("%s is already in the playlist", item.ID)
		}
		if item.Track == nil || item.Track["id"] != item.ID {
			t.Fatalf("%s lacks its track object: %+v", item.ID, item.Track)
		}
		if artist, _ := item.Track["artist"].(map[string]any); artist != nil {
			artists[artist["id"].(string)]++
		}
	}
	for artist, n := range artists {
		if n > 2 {
			t.Fatalf("artist %s has %d suggestions", artist, n)
		}
	}

	// limit is honoured and capped; garbage is a 400.
	_, two, _ := h.suggestions(t, created.ID, "limit=2")
	if len(two.Items) > 2 {
		t.Fatalf("limit=2 returned %d", len(two.Items))
	}
	_, capped, _ := h.suggestions(t, created.ID, "limit=500")
	if len(capped.Items) > 20 {
		t.Fatalf("limit cap = %d", len(capped.Items))
	}
	for _, q := range []string{"limit=0", "limit=abc", "limit=-3"} {
		if status, _, _ := h.suggestions(t, created.ID, q); status != http.StatusBadRequest {
			t.Fatalf("%s status = %d", q, status)
		}
	}
	if status, _, _ := h.suggestions(t, "not-a-playlist", ""); status != http.StatusBadRequest {
		t.Fatalf("bad id status = %d", status)
	}
	if status, _, _ := h.suggestions(t, "pl-000000000000", ""); status != http.StatusNotFound {
		t.Fatalf("unknown playlist status = %d", status)
	}
	if status, _, _ := h.suggestions(t, created.ID, "exclude=bad%20id"); status != http.StatusBadRequest {
		t.Fatalf("bad exclude status = %d", status)
	}

	// Refresh: excluding what was shown yields different songs.
	shown := suggestionIDs(got.Items)
	_, next, _ := h.suggestions(t, created.ID, "exclude="+strings.Join(shown, ","))
	for _, id := range suggestionIDs(next.Items) {
		if contains(shown, id) {
			t.Fatalf("excluded %s came back", id)
		}
	}

	// Signed out is a 401 like every other read.
	anon := newHarnessMode(t, "hybrid")
	resp, _ := anon.do(http.MethodGet, "/api/v1/playlists/"+created.ID+"/suggestions", "", nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous status = %d", resp.StatusCode)
	}
}

func TestPlaylistSuggestionsRefreshAfterAdd(t *testing.T) {
	h := newHarnessMode(t, "hybrid")
	h.login("Demo A", "fixture-usr-a", "sugg-add-device")
	created := createPlaylist(t, h, "Add test", []string{"trk-101"})
	_, before, _ := h.suggestions(t, created.ID, "limit=20")
	if len(before.Items) == 0 {
		t.Fatal("no suggestions")
	}
	// Served from the 30 s cache: identical.
	_, again, _ := h.suggestions(t, created.ID, "limit=20")
	if !reflect.DeepEqual(suggestionIDs(before.Items), suggestionIDs(again.Items)) {
		t.Fatal("cached suggestions changed")
	}
	pick := before.Items[0].ID
	resp, data := h.do(http.MethodPost, "/api/v1/playlists/"+created.ID+"/tracks", h.csrf, map[string]any{"trackIds": []string{pick}})
	wantStatus(t, resp, data, http.StatusOK)
	_, after, _ := h.suggestions(t, created.ID, "limit=20")
	if contains(suggestionIDs(after.Items), pick) {
		t.Fatalf("%s was added to the playlist but is still suggested", pick)
	}
}

func TestPlaylistSuggestionsEmptyAndOffModes(t *testing.T) {
	h := newHarnessMode(t, "hybrid")
	h.login("Demo A", "fixture-usr-a", "sugg-empty-device")
	empty := createPlaylist(t, h, "Empty", nil)
	status, got, raw := h.suggestions(t, empty.ID, "")
	if status != http.StatusOK || got.Items == nil || len(got.Items) != 0 {
		t.Fatalf("empty playlist = %d %s", status, raw)
	}

	off := newHarnessMode(t, "off")
	off.login("Demo A", "fixture-usr-a", "sugg-off-device")
	p := createPlaylist(t, off, "Off", []string{"trk-101", "trk-102"})
	status, got, raw = off.suggestions(t, p.ID, "")
	if status != http.StatusOK || got.Items == nil || len(got.Items) != 0 {
		t.Fatalf("off mode = %d %s", status, raw)
	}

	// Heuristic mode is the non-personal formula and still answers.
	heur := newHarnessMode(t, "heuristic")
	heur.login("Demo A", "fixture-usr-a", "sugg-heur-device")
	p = createPlaylist(t, heur, "Heur", []string{"trk-101", "trk-102"})
	status, got, raw = heur.suggestions(t, p.ID, "")
	if status != http.StatusOK || len(got.Items) == 0 {
		t.Fatalf("heuristic mode = %d %s", status, raw)
	}
}

// Hidden tracks must never seed or appear. trk-117..121 are hidden for B.
func TestPlaylistSuggestionsNeverLeakHiddenTracks(t *testing.T) {
	h := newHarnessMode(t, "hybrid")
	h.login("Demo A", "fixture-usr-a", "sugg-leak-device-a")
	// A's playlist holds a track B cannot see, plus ones B can. It is public.
	pl := createPlaylist(t, h, "Mixed", []string{"trk-121", "trk-101", "trk-102"})
	detail := playlistDetail(t, h, pl.ID)
	resp, data := h.do(http.MethodPut, "/api/v1/playlists/"+pl.ID, h.csrf, map[string]any{
		"isPublic": true, "revision": detail.Revision,
	})
	wantStatus(t, resp, data, http.StatusOK)

	hidden := []string{"trk-117", "trk-118", "trk-119", "trk-120", "trk-121"}

	// A sees everything, so the hidden tracks may be suggested to A.
	_, forA, _ := h.suggestions(t, pl.ID, "limit=20")
	if len(forA.Items) == 0 {
		t.Fatal("no suggestions for A")
	}

	b := copyHarness(t, h)
	b.login("Demo B", "fixture-usr-b", "sugg-leak-device-b")
	status, forB, raw := b.suggestions(t, pl.ID, "limit=20")
	if status != http.StatusOK {
		t.Fatalf("B status = %d: %s", status, raw)
	}
	for _, id := range suggestionIDs(forB.Items) {
		if contains(hidden, id) {
			t.Fatalf("hidden track %s suggested to B", id)
		}
	}
	for _, needle := range []string{"Circuit Bloom", "Orchard Static", "Cider Moon", "Fallow Year", "trk-121"} {
		if strings.Contains(string(raw), needle) {
			t.Fatalf("hidden content %q leaked in B's response: %s", needle, raw)
		}
	}

	// A playlist whose only visible tracks are hidden gives B nothing to seed.
	only := createPlaylist(t, h, "Only hidden", []string{"trk-121"})
	d := playlistDetail(t, h, only.ID)
	resp, data = h.do(http.MethodPut, "/api/v1/playlists/"+only.ID, h.csrf, map[string]any{"isPublic": true, "revision": d.Revision})
	wantStatus(t, resp, data, http.StatusOK)
	status, got, raw := b.suggestions(t, only.ID, "")
	if status != http.StatusOK || len(got.Items) != 0 {
		t.Fatalf("hidden-only playlist = %d %s", status, raw)
	}

	// A private playlist is a 404 for B, never an empty 200.
	private := createPlaylist(t, h, "Private", []string{"trk-101"})
	if status, _, _ := b.suggestions(t, private.ID, ""); status != http.StatusNotFound {
		t.Fatalf("private playlist status for B = %d", status)
	}
}

// Another account's listening must not change what this account is offered.
// Two independent servers see identical data for A; only B differs.
func TestPlaylistSuggestionsIgnoreAnotherAccountsTaste(t *testing.T) {
	run := func(withB bool) []string {
		h := newHarnessMode(t, "hybrid")
		h.login("Demo A", "fixture-usr-a", "sugg-priv-device-a")
		now := time.Now().UTC().Truncate(time.Second)
		var events []map[string]any
		for i, id := range []string{"trk-101", "trk-102", "trk-105", "trk-106", "trk-109", "trk-110"} {
			at := now.Add(-time.Duration(i+1) * 24 * time.Hour)
			events = append(events, event("a-start-"+id, id, "start", at), event("a-done-"+id, id, "complete", at.Add(3*time.Minute)))
		}
		h.addHistory("fixture-usr-a", events)
		pl := createPlaylist(t, h, "Mine", []string{"trk-101", "trk-102", "trk-103"})
		h.homeShelves()
		h.waitProfilePlays("jf-user-a", 5)
		if withB {
			b := copyHarness(t, h)
			b.login("Demo B", "fixture-usr-b", "sugg-priv-device-b")
			var bEvents []map[string]any
			for i, id := range []string{"trk-122", "trk-123", "trk-124", "trk-113", "trk-114", "trk-115", "trk-116"} {
				at := now.Add(-time.Duration(i+1) * time.Hour)
				for k := 0; k < 3; k++ {
					bEvents = append(bEvents,
						event("b-start-"+id+"-"+string(rune('a'+k)), id, "start", at.Add(time.Duration(k)*time.Minute)),
						event("b-done-"+id+"-"+string(rune('a'+k)), id, "complete", at.Add(time.Duration(k)*time.Minute+30*time.Second)))
				}
			}
			b.addHistory("fixture-usr-b", bEvents)
			b.homeShelves()
			b.waitProfilePlays("jf-user-b", 5)
			// B also builds a public playlist of exactly the songs they love.
			bp := createPlaylist(t, b, "B loves", []string{"trk-122", "trk-123", "trk-124"})
			bd := playlistDetail(t, b, bp.ID)
			resp, data := b.do(http.MethodPut, "/api/v1/playlists/"+bp.ID, b.csrf, map[string]any{"isPublic": true, "revision": bd.Revision})
			wantStatus(t, resp, data, http.StatusOK)
		}
		status, got, raw := h.suggestions(t, pl.ID, "limit=12")
		if status != http.StatusOK {
			t.Fatalf("status = %d: %s", status, raw)
		}
		return suggestionIDs(got.Items)
	}
	alone := run(false)
	withB := run(true)
	if len(alone) == 0 {
		t.Fatal("no suggestions for A")
	}
	if !reflect.DeepEqual(alone, withB) {
		t.Fatalf("another account's taste changed A's suggestions:\nalone: %v\nwith B: %v", alone, withB)
	}
}

func TestPlaylistSuggestionsLogRenderedDecisions(t *testing.T) {
	h := newHarnessMode(t, "hybrid")
	h.login("Demo A", "fixture-usr-a", "sugg-log-device")
	pl := createPlaylist(t, h, "Log", []string{"trk-101", "trk-102"})
	_, got, _ := h.suggestions(t, pl.ID, "limit=6")
	if len(got.Items) == 0 {
		t.Fatal("no suggestions")
	}
	rendered := suggestionIDs(got.Items)
	// A cache hit must not log a second batch.
	h.suggestions(t, pl.ID, "limit=6")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var logged []string
	for ctx.Err() == nil {
		rows, err := h.app.Store.RecentRecDecisions(ctx, "jf-user-a", 100)
		if err != nil {
			t.Fatal(err)
		}
		logged = logged[:0]
		for _, row := range rows {
			if row.Surface == "playlist" {
				logged = append(logged, row.ItemID)
				if row.Signals == "" || row.Signals == "null" {
					t.Fatalf("decision for %s has no signals", row.ItemID)
				}
			}
		}
		if len(logged) >= len(rendered) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(logged) != len(rendered) {
		t.Fatalf("logged %d playlist decisions for %d rendered items", len(logged), len(rendered))
	}
	for _, id := range logged {
		if !contains(rendered, id) {
			t.Fatalf("logged %s was never rendered", id)
		}
	}
}
