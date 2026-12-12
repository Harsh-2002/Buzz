package catalog

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/fixture"
	"github.com/Harsh-2002/Buzz/backend/internal/jellyfin"
	"github.com/Harsh-2002/Buzz/backend/internal/jellyfin/fake"
)

func canonicalProjection(t *testing.T) (*Projection, *Projection) {
	t.Helper()
	path := seedPath(t)
	seed, err := fake.LoadSeed(path)
	if err != nil {
		t.Fatal(err)
	}
	fx, err := fixture.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	handler, err := fake.NewHandler(seed)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client, err := jellyfin.New(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	authA, err := client.AuthenticateByName(ctx, "Demo A", "fixture-usr-a", "device-a")
	if err != nil {
		t.Fatal(err)
	}
	authB, err := client.AuthenticateByName(ctx, "Demo B", "fixture-usr-b", "device-b")
	if err != nil {
		t.Fatal(err)
	}
	manager := NewManager(client, fx, time.Minute)
	projectionA, stateA, err := manager.Get(ctx, User{ID: authA.User.ID, Name: authA.User.Name, Token: authA.AccessToken, DeviceID: "device-a"})
	if err != nil {
		t.Fatal(err)
	}
	if stateA != "ready" {
		t.Fatalf("user A projection state = %q", stateA)
	}
	projectionB, _, err := manager.Get(ctx, User{ID: authB.User.ID, Name: authB.User.Name, Token: authB.AccessToken, DeviceID: "device-b"})
	if err != nil {
		t.Fatal(err)
	}
	return projectionA, projectionB
}

func TestCanonicalProjectionAliasesAndVisibility(t *testing.T) {
	a, b := canonicalProjection(t)
	if a.Library.ID != "lib-music" || a.Library.Name != "Music" {
		t.Fatalf("library = %+v", a.Library)
	}
	if len(a.Albums) != 6 || len(a.Tracks) != 24 || len(a.Artists) != 6 || len(a.Genres) != 4 {
		t.Fatalf("user A counts = albums %d tracks %d artists %d genres %d", len(a.Albums), len(a.Tracks), len(a.Artists), len(a.Genres))
	}
	album := a.Albums["alb-1"]
	if album == nil || album.ArtistID != "art-1" || album.ArtistName != "Aster Vale" {
		t.Fatalf("album alb-1 = %+v", album)
	}
	track := a.Tracks["trk-101"]
	if track == nil || track.ArtistID != "art-1" || track.AlbumID != "alb-1" {
		t.Fatalf("track trk-101 = %+v", track)
	}
	if len(track.MediaSources) != 1 || track.MediaSources[0].ID != "src-101" {
		t.Fatalf("track media sources = %+v", track.MediaSources)
	}
	if !a.StateForTrack(track).Favorite {
		t.Fatal("trk-101 favorite state was not projected")
	}
	if genre := a.Genres["gen-1"]; genre == nil || genre.Name != "Ambient Pop" {
		t.Fatalf("gen-1 = %+v", genre)
	}
	if len(a.TracksByAlbum["alb-6"]) != 4 {
		t.Fatalf("alb-6 tracks = %d", len(a.TracksByAlbum["alb-6"]))
	}
	order := []string{}
	for _, track := range a.TracksByAlbum["alb-6"] {
		order = append(order, track.ID)
	}
	want := []string{"trk-121", "trk-122", "trk-123", "trk-124"}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("alb-6 order = %v, want %v", order, want)
		}
	}
	if _, ok := SupportedMediaSource(a.Tracks["trk-124"]); ok {
		t.Fatal("trk-124 ALAC source was accepted as direct play")
	}
	if _, ok := SupportedMediaSource(track); !ok {
		t.Fatal("trk-101 MP3 source was rejected")
	}

	if len(b.Albums) != 5 || len(b.Tracks) != 19 || len(b.Artists) != 5 {
		t.Fatalf("user B counts = albums %d tracks %d artists %d", len(b.Albums), len(b.Tracks), len(b.Artists))
	}
	if b.Albums["alb-5"] != nil || b.Tracks["trk-121"] != nil {
		t.Fatal("hidden user B items leaked into the projection")
	}
	if b.Tracks["trk-117"] != nil {
		t.Fatal("track from hidden album leaked into the projection")
	}
}
