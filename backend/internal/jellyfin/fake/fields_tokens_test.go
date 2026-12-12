package fake

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"testing"
)

// loginDevice signs a user in from one device ID.
func (f *fixture) loginDevice(t *testing.T, username, password, device string) string {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"Username": username, "Pw": password})
	req, err := http.NewRequest(http.MethodPost, f.server.URL+"/Users/AuthenticateByName", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", `MediaBrowser Client="Music", Device="test", DeviceId="`+device+`", Version="0.1"`)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login = %d: %s", resp.StatusCode, data)
	}
	return decode[authResult](t, data).AccessToken
}

// Real Jellyfin keeps one token per (user, device): a second sign-in from the
// same device returns the first token, and signing out revokes it for both.
func TestTokensAreKeyedByUserAndDevice(t *testing.T) {
	f := newFixture(t)
	first := f.loginDevice(t, "Test One", "fixture-usr-1", "browser-a")
	again := f.loginDevice(t, "Test One", "fixture-usr-1", "browser-a")
	other := f.loginDevice(t, "Test One", "fixture-usr-1", "browser-b")
	user2 := f.loginDevice(t, "Test Two", "fixture-usr-2", "browser-a")
	if first != again {
		t.Fatal("the same user and device must share one token")
	}
	if other == first || user2 == first {
		t.Fatal("a different device or user must get its own token")
	}
	if got := f.handler.ActiveTokens(); got != 3 {
		t.Fatalf("active tokens = %d, want 3", got)
	}
	resp, _ := do(t, http.MethodPost, f.server.URL+"/Sessions/Logout", first, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("logout = %d", resp.StatusCode)
	}
	// "again" is the same string as "first": it is dead too.
	resp, _ = do(t, http.MethodGet, f.server.URL+"/Users/Me", again, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("shared token after logout = %d, want 401", resp.StatusCode)
	}
	resp, _ = do(t, http.MethodGet, f.server.URL+"/Users/Me", other, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("another device's token = %d, want 200", resp.StatusCode)
	}
}

// Real Jellyfin sends DateCreated, Genres, MediaSources, ParentId, SortName,
// ChildCount, RecursiveItemCount and Etag only when `fields` names them.
func TestItemsOmitOptionalFieldsUnlessRequested(t *testing.T) {
	f := newFixture(t)
	token, userID := f.login(t, "Test One", "fixture-usr-1")
	list := func(fields string) []itemDTO {
		q := url.Values{
			"userId": {userID}, "parentId": {"jf-lib"}, "recursive": {"true"},
			"includeItemTypes": {"MusicAlbum,Audio"}, "limit": {"100"},
		}
		if fields != "" {
			q.Set("fields", fields)
		}
		resp, data := do(t, http.MethodGet, f.server.URL+"/Items?"+q.Encode(), token, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("items = %d: %s", resp.StatusCode, data)
		}
		return decode[itemsResult](t, data).Items
	}
	for _, item := range list("") {
		if item.DateCreated != "" || len(item.Genres) != 0 || len(item.MediaSources) != 0 ||
			item.ParentID != "" || item.SortName != "" || item.ChildCount != 0 || item.Etag != "" {
			t.Fatalf("%s %q carries an unrequested field: %+v", item.Type, item.Name, item)
		}
		// Always-present members stay.
		if item.Type == "Audio" && (item.RunTimeTicks == 0 || item.AlbumID == "" || item.IndexNumber == 0) {
			t.Fatalf("always-present members missing on %q: %+v", item.Name, item)
		}
	}
	for _, item := range list("DateCreated,Genres,MediaSources") {
		if item.DateCreated == "" || len(item.Genres) == 0 {
			t.Fatalf("%s %q is missing requested fields: %+v", item.Type, item.Name, item)
		}
		if item.Type == "Audio" && len(item.MediaSources) == 0 {
			t.Fatalf("track %q lost its requested MediaSources", item.Name)
		}
	}
}
