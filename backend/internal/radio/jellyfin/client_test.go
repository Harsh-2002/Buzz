package jellyfin

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/radio/secret"
)

const testToken = "test-token-value"

func baseOptions() Options {
	return Options{
		BaseURL:        "https://jellyfin.example",
		APIKey:         secret.New(testToken),
		InstallationID: "install1",
		LibraryID:      "library1",
		ClientName:     "Radio",
		DeviceName:     "Station",
		Version:        "test",
	}
}

func newTestClient(t *testing.T, baseURL string, mutate func(*Options)) *Client {
	t.Helper()
	options := baseOptions()
	options.BaseURL = baseURL
	options.AllowHTTP = true
	if mutate != nil {
		mutate(&options)
	}
	client, err := New(options)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return client
}

func expectedAuthorization() string {
	return `MediaBrowser Client="Radio", Device="Station", DeviceId="radio-install1", Version="test", Token="test-token-value"`
}

func TestSystemInfoPublic(t *testing.T) {
	var gotPath, gotAuth, gotAccept, gotUserAgent string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		gotAccept = r.Header.Get("Accept")
		gotUserAgent = r.Header.Get("User-Agent")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"Id":"server-1","ServerName":"Jellyfin","Version":"12.4.0","StartupWizardCompleted":true}`))
	}))
	defer server.Close()

	client := newTestClient(t, server.URL, nil)
	info, err := client.SystemInfoPublic(context.Background())
	if err != nil {
		t.Fatalf("SystemInfoPublic: %v", err)
	}
	if gotPath != "/System/Info/Public" {
		t.Errorf("path = %q", gotPath)
	}
	if gotAuth != expectedAuthorization() {
		t.Errorf("authorization = %q", gotAuth)
	}
	if gotAccept != "application/json" {
		t.Errorf("accept = %q", gotAccept)
	}
	if gotUserAgent != "Radio/test" {
		t.Errorf("user agent = %q", gotUserAgent)
	}
	if info.ID != "server-1" || info.Version != "12.4.0" || !info.StartupWizardCompleted {
		t.Errorf("info = %+v", info)
	}
}

func TestBasePathPrefixIsPreserved(t *testing.T) {
	var gotPath string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		_, _ = w.Write([]byte(`{"Id":"server-1"}`))
	}))
	defer server.Close()

	client := newTestClient(t, server.URL+"/jellyfin/", nil)
	if _, err := client.SystemInfoPublic(context.Background()); err != nil {
		t.Fatalf("SystemInfoPublic: %v", err)
	}
	if gotPath != "/jellyfin/System/Info/Public" {
		t.Errorf("path = %q", gotPath)
	}
}

func TestListItemsQuery(t *testing.T) {
	var gotQuery url.Values
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/Items" {
			t.Errorf("path = %q", r.URL.Path)
		}
		gotQuery = r.URL.Query()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"Items":[{"Id":"item1","Name":"Song","RunTimeTicks":2400000000,"Genres":["pop"],"AlbumId":"album1","Etag":"abc"}],
			"TotalRecordCount":1,
			"StartIndex":200
		}`))
	}))
	defer server.Close()

	client := newTestClient(t, server.URL, func(o *Options) { o.UserID = "user1" })
	page, err := client.ListItems(context.Background(), ListItemsOptions{StartIndex: 200, Limit: 100})
	if err != nil {
		t.Fatalf("ListItems: %v", err)
	}
	want := url.Values{
		"parentId":               {"library1"},
		"recursive":              {"true"},
		"includeItemTypes":       {"Audio"},
		"fields":                 {"Genres,DateLastSaved,MediaSources,ArtistItems,AlbumArtists,ImageTags,AlbumPrimaryImageTag"},
		"sortBy":                 {"SortName"},
		"sortOrder":              {"Ascending"},
		"startIndex":             {"200"},
		"limit":                  {"100"},
		"enableImages":           {"true"},
		"enableUserData":         {"false"},
		"enableTotalRecordCount": {"true"},
		"userId":                 {"user1"},
	}
	if !reflect.DeepEqual(gotQuery, want) {
		t.Errorf("query = %#v, want %#v", gotQuery, want)
	}
	if gotQuery.Get("api_key") != "" || strings.Contains(gotQuery.Encode(), testToken) {
		t.Error("credential leaked into the query string")
	}
	if len(page.Items) != 1 || page.Items[0].ID != "item1" || page.Items[0].Genres[0] != "pop" {
		t.Errorf("page = %+v", page)
	}
	if page.TotalRecordCount != 1 || page.StartIndex != 200 {
		t.Errorf("page counters = %+v", page)
	}
}

func TestListItemsAllAudioAndDefaultPageSize(t *testing.T) {
	var gotQuery url.Values
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.Query()
		_, _ = w.Write([]byte(`{"Items":[],"TotalRecordCount":0,"StartIndex":0}`))
	}))
	defer server.Close()

	client := newTestClient(t, server.URL, func(o *Options) {
		o.LibraryID = ""
		o.AllAudio = true
	})
	if _, err := client.ListItems(context.Background(), ListItemsOptions{}); err != nil {
		t.Fatalf("ListItems: %v", err)
	}
	if gotQuery.Has("parentId") {
		t.Errorf("all-audio query has parentId: %v", gotQuery)
	}
	if gotQuery.Get("limit") != "200" {
		t.Errorf("default limit = %q", gotQuery.Get("limit"))
	}
}

func TestListItemsRejectsInvalidPages(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		_, _ = w.Write([]byte(`{"Items":[],"TotalRecordCount":0}`))
	}))
	defer server.Close()
	client := newTestClient(t, server.URL, nil)

	for _, options := range []ListItemsOptions{
		{StartIndex: -1},
		{Limit: -1},
		{Limit: MaxPageSize + 1},
	} {
		if _, err := client.ListItems(context.Background(), options); err == nil {
			t.Errorf("options %+v unexpectedly accepted", options)
		}
	}
	if requests.Load() != 0 {
		t.Errorf("invalid pages reached the server %d times", requests.Load())
	}
}

func TestListItemsRejectsOverlongPage(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"Items":[{"Id":"a"},{"Id":"b"}],"TotalRecordCount":2}`))
	}))
	defer server.Close()

	client := newTestClient(t, server.URL, nil)
	if _, err := client.ListItems(context.Background(), ListItemsOptions{Limit: 1}); err == nil {
		t.Fatal("overlong page was accepted")
	}
}

func TestUpstreamStatusError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"detail":"bad credential"}`))
	}))
	defer server.Close()

	client := newTestClient(t, server.URL, nil)
	_, err := client.SystemInfoPublic(context.Background())
	if err == nil {
		t.Fatal("expected an error")
	}
	var statusErr *StatusError
	if !errors.As(err, &statusErr) {
		t.Fatalf("error type = %T", err)
	}
	if statusErr.StatusCode != http.StatusUnauthorized || !statusErr.Unauthorized() {
		t.Errorf("status error = %+v", statusErr)
	}
	if strings.Contains(err.Error(), "bad credential") {
		t.Errorf("upstream body leaked into the error: %v", err)
	}
}

func TestRedirectsAreNotFollowed(t *testing.T) {
	var targetHits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/target" {
			targetHits.Add(1)
			_, _ = w.Write([]byte(`{"Id":"followed"}`))
			return
		}
		http.Redirect(w, r, "/target", http.StatusFound)
	}))
	defer server.Close()

	client := newTestClient(t, server.URL, nil)
	_, err := client.SystemInfoPublic(context.Background())
	var statusErr *StatusError
	if !errors.As(err, &statusErr) || statusErr.StatusCode != http.StatusFound {
		t.Fatalf("error = %v", err)
	}
	if targetHits.Load() != 0 {
		t.Fatal("client followed the redirect")
	}
}

func TestTimeoutIsEnforced(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(150 * time.Millisecond)
		_, _ = w.Write([]byte(`{"Id":"slow"}`))
	}))
	defer server.Close()

	client := newTestClient(t, server.URL, func(o *Options) { o.Timeout = 20 * time.Millisecond })
	start := time.Now()
	_, err := client.SystemInfoPublic(context.Background())
	if err == nil {
		t.Fatal("expected a timeout")
	}
	if elapsed := time.Since(start); elapsed > 120*time.Millisecond {
		t.Errorf("timeout took %v", elapsed)
	}
}

func TestUniversalRequestAAC(t *testing.T) {
	client := newTestClient(t, "https://jellyfin.example/base", func(o *Options) { o.UserID = "user1" })
	req, err := client.UniversalRequest(context.Background(), ProfileAAC, "item1")
	if err != nil {
		t.Fatalf("UniversalRequest: %v", err)
	}
	if req.Method != http.MethodGet {
		t.Errorf("method = %s", req.Method)
	}
	if req.URL.Path != "/base/Audio/item1/universal" {
		t.Errorf("path = %q", req.URL.Path)
	}
	want := url.Values{
		"deviceId":                 {"radio-install1-aac"},
		"audioCodec":               {"aac"},
		"audioBitRate":             {"160000"},
		"maxStreamingBitrate":      {"160000"},
		"maxAudioChannels":         {"2"},
		"transcodingAudioChannels": {"2"},
		"maxAudioSampleRate":       {"44100"},
		"transcodingContainer":     {"aac"},
		"transcodingProtocol":      {"http"},
		"enableAudioVbrEncoding":   {"false"},
		"enableRemoteMedia":        {"false"},
		"enableRedirection":        {"false"},
		"userId":                   {"user1"},
	}
	if got := req.URL.Query(); !reflect.DeepEqual(got, want) {
		t.Errorf("query = %#v, want %#v", got, want)
	}
	if req.URL.Query().Has("container") {
		t.Error("container must be omitted")
	}
	if req.Header.Get("Accept") != "audio/aac" {
		t.Errorf("accept = %q", req.Header.Get("Accept"))
	}
	if req.Header.Get("Authorization") != expectedAuthorization() {
		t.Errorf("authorization = %q", req.Header.Get("Authorization"))
	}
	if strings.Contains(req.URL.String(), testToken) {
		t.Error("credential leaked into the URL")
	}
}

func TestUniversalURLMP3WithoutUser(t *testing.T) {
	client := newTestClient(t, "https://jellyfin.example", nil)
	rawURL, err := client.UniversalURL(ProfileMP3, "item-2")
	if err != nil {
		t.Fatalf("UniversalURL: %v", err)
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		t.Fatal(err)
	}
	query := parsed.Query()
	if query.Get("deviceId") != "radio-install1-mp3" {
		t.Errorf("deviceId = %q", query.Get("deviceId"))
	}
	if query.Get("audioCodec") != "mp3" || query.Get("transcodingContainer") != "mp3" {
		t.Errorf("codec query = %v", query)
	}
	if query.Has("userId") {
		t.Errorf("unexpected userId: %v", query)
	}
}

func TestUniversalURLCannotEscapeItemPath(t *testing.T) {
	client := newTestClient(t, "https://jellyfin.example", nil)
	for _, itemID := range []string{"", "../item", "item/other", "item?x=1", "item#fragment"} {
		if _, err := client.UniversalURL(ProfileAAC, itemID); err == nil {
			t.Errorf("item ID %q unexpectedly accepted", itemID)
		}
	}
	if _, err := client.UniversalURL(Profile("opus"), "item1"); err == nil {
		t.Error("unsupported profile unexpectedly accepted")
	}
	if _, err := (Profile("opus")).MIME(); err == nil {
		t.Error("unsupported MIME unexpectedly accepted")
	}
}

func TestOptionsValidation(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*Options)
	}{
		{name: "missing credential", mutate: func(o *Options) { o.APIKey = secret.Value{} }},
		{name: "bad installation", mutate: func(o *Options) { o.InstallationID = "bad id" }},
		{name: "bad user", mutate: func(o *Options) { o.UserID = "user/1" }},
		{name: "bad library", mutate: func(o *Options) { o.LibraryID = "lib/1" }},
		{name: "no library mode", mutate: func(o *Options) { o.LibraryID = "" }},
		{name: "library and all audio", mutate: func(o *Options) { o.AllAudio = true }},
		{name: "unsafe client name", mutate: func(o *Options) { o.ClientName = `bad"name` }},
		{name: "userinfo URL", mutate: func(o *Options) { o.BaseURL = "https://user:pass@jellyfin.example" }},
		{name: "query URL", mutate: func(o *Options) { o.BaseURL = "https://jellyfin.example?x=1" }},
		{name: "plain http rejected", mutate: func(o *Options) { o.BaseURL = "http://jellyfin.example"; o.AllowHTTP = false }},
		{name: "unsupported scheme", mutate: func(o *Options) { o.BaseURL = "ftp://jellyfin.example" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			options := baseOptions()
			tt.mutate(&options)
			if _, err := New(options); err == nil {
				t.Fatal("New unexpectedly succeeded")
			}
		})
	}
}

func TestSuppliedHTTPClientIsNotMutated(t *testing.T) {
	supplied := &http.Client{}
	options := baseOptions()
	options.HTTPClient = supplied
	if _, err := New(options); err != nil {
		t.Fatalf("New: %v", err)
	}
	if supplied.CheckRedirect != nil {
		t.Fatal("New mutated the supplied client")
	}
}

func TestStatusErrorClassification(t *testing.T) {
	for status, want := range map[int]bool{
		401: true,
		403: true,
		404: false,
		429: false,
		500: false,
	} {
		got := (&StatusError{StatusCode: status}).Unauthorized()
		if got != want {
			t.Errorf("Unauthorized(%d) = %v", status, got)
		}
	}
	for status, want := range map[int]bool{
		400: false,
		401: false,
		429: true,
		500: true,
		503: true,
	} {
		got := (&StatusError{StatusCode: status}).Retryable()
		if got != want {
			t.Errorf("Retryable(%d) = %v", status, got)
		}
	}
}

func ExampleProfile_MIME() {
	for _, profile := range []Profile{ProfileAAC, ProfileMP3} {
		mime, _ := profile.MIME()
		fmt.Println(profile, mime)
	}
	// Output:
	// aac audio/aac
	// mp3 audio/mpeg
}
