package artwork

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

type fakeSource struct {
	mu      sync.Mutex
	count   int
	itemID  string
	tag     string
	image   []byte
	mime    string
	block   chan struct{}
	release chan struct{}
}

func (f *fakeSource) GetImage(_ context.Context, itemID, tag string, _, _ int) ([]byte, string, error) {
	f.mu.Lock()
	f.count++
	f.itemID = itemID
	f.tag = tag
	block, release := f.block, f.release
	f.mu.Unlock()
	if block != nil {
		<-block
	}
	if release != nil {
		<-release
	}
	return f.image, f.mime, nil
}

func (f *fakeSource) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.count
}

func TestServiceCachesAndPrefersItemImage(t *testing.T) {
	source := &fakeSource{image: []byte("jpeg"), mime: "image/jpeg"}
	service, err := New(source, Options{})
	if err != nil {
		t.Fatal(err)
	}
	meta := `{"itemId":"item-1","primaryTag":"tag-1","albumId":"album-1","albumPrimaryTag":"album-tag"}`
	first, err := service.Fetch(context.Background(), "track-1", meta)
	if err != nil {
		t.Fatal(err)
	}
	second, err := service.Fetch(context.Background(), "track-1", meta)
	if err != nil {
		t.Fatal(err)
	}
	if string(first.Bytes) != "jpeg" || string(second.Bytes) != "jpeg" {
		t.Errorf("images = %q / %q", first.Bytes, second.Bytes)
	}
	if source.calls() != 1 {
		t.Errorf("source calls = %d", source.calls())
	}
	if source.itemID != "item-1" || source.tag != "tag-1" {
		t.Errorf("requested %q/%q", source.itemID, source.tag)
	}
}

func TestServiceFallsBackToAlbumImage(t *testing.T) {
	source := &fakeSource{image: []byte("png"), mime: "image/png"}
	service, _ := New(source, Options{})
	meta := `{"itemId":"item-1","albumId":"album-1","albumPrimaryTag":"album-tag"}`
	if _, err := service.Fetch(context.Background(), "track-1", meta); err != nil {
		t.Fatal(err)
	}
	if source.itemID != "album-1" || source.tag != "album-tag" {
		t.Errorf("requested %q/%q", source.itemID, source.tag)
	}
}

func TestServiceNoImage(t *testing.T) {
	service, _ := New(&fakeSource{}, Options{})
	if _, err := service.Fetch(context.Background(), "track-1", `{}`); !errors.Is(err, ErrNoImage) {
		t.Errorf("error = %v", err)
	}
	if _, err := service.Fetch(context.Background(), "track-1", ""); !errors.Is(err, ErrNoImage) {
		t.Errorf("empty error = %v", err)
	}
}

func TestCacheCoalescesConcurrentMisses(t *testing.T) {
	block := make(chan struct{})
	source := &fakeSource{image: []byte("jpg"), mime: "image/jpeg", block: block}
	service, _ := New(source, Options{})
	meta := `{"itemId":"item-1","primaryTag":"tag-1"}`
	results := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() {
			_, err := service.Fetch(context.Background(), "track-1", meta)
			results <- err
		}()
	}
	time.Sleep(20 * time.Millisecond)
	close(block)
	for i := 0; i < 2; i++ {
		if err := <-results; err != nil {
			t.Errorf("Fetch: %v", err)
		}
	}
	if source.calls() != 1 {
		t.Errorf("source calls = %d, want 1", source.calls())
	}
}

func TestCacheObeysByteAndEntryLimits(t *testing.T) {
	cache, err := NewCache(5, 2)
	if err != nil {
		t.Fatal(err)
	}
	for i, key := range []string{"a", "b", "c"} {
		_, err := cache.Get(context.Background(), key, func(context.Context) (Image, error) {
			return Image{Bytes: []byte{byte(i), byte(i)}}, nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	entries, bytes := cache.Stats()
	if entries > 2 || bytes > 5 {
		t.Errorf("entries=%d bytes=%d", entries, bytes)
	}
}
