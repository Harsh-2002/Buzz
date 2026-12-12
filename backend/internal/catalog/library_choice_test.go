package catalog

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/jellyfin"
)

// libraryChoiceSource serves a fixed list of views and records which library
// each scan listed items under.
type libraryChoiceSource struct {
	mu      sync.Mutex
	views   []jellyfin.BaseItem
	parents []string
}

func (s *libraryChoiceSource) UserViews(context.Context, string, string, string) ([]jellyfin.BaseItem, error) {
	return s.views, nil
}

func (s *libraryChoiceSource) Items(_ context.Context, _, _ string, params jellyfin.ItemsParams) (*jellyfin.ItemsPage, error) {
	s.mu.Lock()
	s.parents = append(s.parents, params.ParentID)
	s.mu.Unlock()
	return &jellyfin.ItemsPage{Items: dateItems("2026-01-01T00:00:00Z", "2026-01-01T00:00:00Z")}, nil
}

func view(id, name, kind string) jellyfin.BaseItem {
	return jellyfin.BaseItem{ID: id, Name: name, CollectionType: kind}
}

// With one Music view that view is projected, whatever it is called. With
// several, the view named exactly "Music" (any case) wins, otherwise the first
// in Jellyfin's order. Nothing is asked of the user, and non-music views never
// count.
func TestLibraryIsChosenAutomatically(t *testing.T) {
	for _, tc := range []struct {
		name     string
		views    []jellyfin.BaseItem
		wantID   string
		wantName string
	}{
		{"one library, any name", []jellyfin.BaseItem{view("lib-a", "Songs", "music")}, "lib-a", "Songs"},
		{"one library, empty name", []jellyfin.BaseItem{view("lib-a", "", "music")}, "lib-a", "Music"},
		{"several, Music is not first", []jellyfin.BaseItem{
			view("lib-a", "Archive", "music"), view("lib-b", "Music", "music"), view("lib-c", "Live", "music"),
		}, "lib-b", "Music"},
		{"several, the name matches in any case and with spaces", []jellyfin.BaseItem{
			view("lib-a", "Archive", "music"), view("lib-b", "  mUSIC ", "music"),
		}, "lib-b", "mUSIC"},
		{"several, two named Music: the first of them", []jellyfin.BaseItem{
			view("lib-a", "Archive", "music"), view("lib-b", "Music", "music"), view("lib-c", "music", "music"),
		}, "lib-b", "Music"},
		{"several, none named Music: the first", []jellyfin.BaseItem{
			view("lib-a", "Studio", "music"), view("lib-b", "Archive", "music"),
		}, "lib-a", "Studio"},
		{"names that only contain Music do not count", []jellyfin.BaseItem{
			view("lib-a", "Old Music", "music"), view("lib-b", "Music Videos", "music"),
		}, "lib-a", "Old Music"},
		{"other kinds of view are ignored", []jellyfin.BaseItem{
			view("lib-m", "Music", "movies"), view("lib-a", "Studio", "music"), view("lib-b", "Music", "music"),
		}, "lib-b", "Music"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := &libraryChoiceSource{views: tc.views}
			manager := NewManager(source, nil, time.Hour)
			t.Cleanup(manager.Close)
			projection, _, err := manager.Get(context.Background(), User{ID: "u", Token: "t", DeviceID: "d"})
			if err != nil {
				t.Fatalf("Get = %v (several libraries must not be an error)", err)
			}
			if projection.Library.SourceID != tc.wantID || projection.Library.Name != tc.wantName ||
				projection.Library.ID != LibraryID(tc.wantID) {
				t.Fatalf("library = %+v, want source %s named %q", projection.Library, tc.wantID, tc.wantName)
			}
			if len(source.parents) == 0 || source.parents[0] != tc.wantID {
				t.Fatalf("items scanned under %v, want %s", source.parents, tc.wantID)
			}
		})
	}
}

func TestNoMusicViewIsStillNoLibrary(t *testing.T) {
	source := &libraryChoiceSource{views: []jellyfin.BaseItem{view("lib-m", "Movies", "movies")}}
	manager := NewManager(source, nil, time.Hour)
	t.Cleanup(manager.Close)
	if _, _, err := manager.Get(context.Background(), User{ID: "u", Token: "t", DeviceID: "d"}); !errors.Is(err, ErrNoMusicLibrary) {
		t.Fatalf("err = %v, want ErrNoMusicLibrary", err)
	}
}

// The same views always give the same library, in any later scan, and the live
// access check accepts the chosen library while any Music view still lists it.
func TestLibraryChoiceIsDeterministicAndStaysAuthorized(t *testing.T) {
	source := &libraryChoiceSource{views: []jellyfin.BaseItem{
		view("lib-a", "Archive", "music"), view("lib-b", "Music", "music"),
	}}
	manager := NewManager(source, nil, time.Hour)
	t.Cleanup(manager.Close)
	user := User{ID: "u", Token: "t", DeviceID: "d"}
	first, _, err := manager.Get(context.Background(), user)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		got, err := manager.build(context.Background(), user)
		if err != nil || got.Library != first.Library {
			t.Fatalf("scan %d chose %+v (%v), want %+v", i, got, err, first.Library)
		}
	}
	if err := manager.AuthorizeLibrary(context.Background(), user, first.Library.SourceID); err != nil {
		t.Fatalf("the chosen library must stay authorized: %v", err)
	}
	// The chosen library is hidden from the account: not visible any more.
	source.views = []jellyfin.BaseItem{view("lib-a", "Archive", "music")}
	if err := manager.AuthorizeLibrary(context.Background(), user, first.Library.SourceID); !errors.Is(err, ErrLibraryNotVisible) {
		t.Fatalf("authorize a vanished library = %v, want ErrLibraryNotVisible", err)
	}
}
