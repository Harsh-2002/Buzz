package radio

import (
	"bytes"
	"context"
	"net/http"
	"testing"

	"github.com/Harsh-2002/Buzz/backend/internal/radio/artwork"
)

type testArtworkSource struct{ calls int }

func (s *testArtworkSource) GetImage(_ context.Context, _, _ string, _, _ int) ([]byte, string, error) {
	s.calls++
	return []byte("fixture image"), "image/jpeg", nil
}

func TestStationArtworkRequiresProgramOrQueueEntry(t *testing.T) {
	env := newTestEnv(t)
	token, _, user := env.login(t, "Art listener")
	crowd := seedCrowd(t, env, user)
	source := &testArtworkSource{}
	var err error
	env.api.artwork, err = artwork.New(source, artwork.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.SQL().Exec(`
		UPDATE tracks SET image_json = '{"itemId":"image-1","primaryTag":"tag-1"}'
		WHERE id = 'trk1' OR id = 'trk2'`); err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.SQL().Exec("DELETE FROM entries WHERE id = ?", crowd.EntryIDs[1]); err != nil {
		t.Fatal(err)
	}
	art := func(id, cookie string) (int, []byte, string) {
		r := request(t, env.handler, http.MethodGet, "/api/v1/radio/tracks/"+id+"/art", nil, nil, cookie)
		return r.Code, r.Body.Bytes(), r.Header().Get("Cache-Control")
	}
	if status, _, _ := art("trk1", ""); status != http.StatusUnauthorized {
		t.Fatalf("art requested without a listener session = %d", status)
	}
	if status, _, _ := art("trk2", token); status != http.StatusNotFound {
		t.Fatalf("unprogrammed catalog art = %d", status)
	}
	for range 2 {
		status, body, cache := art("trk1", token)
		if status != http.StatusOK || !bytes.Equal(body, []byte("fixture image")) || cache != "private, no-store" {
			t.Fatalf("program art status = %d, body %q, cache %q", status, body, cache)
		}
	}
	if source.calls != 1 {
		t.Fatalf("upstream art calls = %d, want one", source.calls)
	}
}
