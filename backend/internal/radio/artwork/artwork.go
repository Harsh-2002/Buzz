// Package artwork caches validated Jellyfin primary images for track artwork.
package artwork

import (
	"container/list"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
)

const (
	DefaultMaxBytes   = 128 << 20
	DefaultMaxEntries = 256
	DefaultMaxWidth   = 768
	DefaultMaxHeight  = 768
)

// ErrNoImage means the track has no usable image metadata.
var ErrNoImage = errors.New("artwork: no image")

// Image is a validated artwork payload.
type Image struct {
	Bytes []byte
	MIME  string
}

// Source fetches a primary image from the upstream.
type Source interface {
	GetImage(ctx context.Context, itemID, tag string, maxWidth, maxHeight int) ([]byte, string, error)
}

// Options configures the service/cache.
type Options struct {
	MaxBytes   int64
	MaxEntries int
	MaxWidth   int
	MaxHeight  int
}

// Service resolves image metadata and caches the result.
type Service struct {
	source    Source
	cache     *Cache
	maxWidth  int
	maxHeight int
}

// New builds the artwork service.
func New(source Source, options Options) (*Service, error) {
	if source == nil {
		return nil, errors.New("artwork: source is required")
	}
	maxWidth := options.MaxWidth
	if maxWidth <= 0 {
		maxWidth = DefaultMaxWidth
	}
	maxHeight := options.MaxHeight
	if maxHeight <= 0 {
		maxHeight = DefaultMaxHeight
	}
	cache, err := NewCache(options.MaxBytes, options.MaxEntries)
	if err != nil {
		return nil, err
	}
	return &Service{source: source, cache: cache, maxWidth: maxWidth, maxHeight: maxHeight}, nil
}

type imageMeta struct {
	ItemID          string `json:"itemId"`
	PrimaryTag      string `json:"primaryTag"`
	AlbumID         string `json:"albumId"`
	AlbumPrimaryTag string `json:"albumPrimaryTag"`
	MaxWidth        int    `json:"maxWidth"`
	MaxHeight       int    `json:"maxHeight"`
}

// Fetch returns artwork for one track. The item primary image is preferred;
// the album primary image is the fallback.
func (s *Service) Fetch(ctx context.Context, trackID, imageJSON string) (Image, error) {
	if trackID == "" || imageJSON == "" {
		return Image{}, ErrNoImage
	}
	var meta imageMeta
	if err := json.Unmarshal([]byte(imageJSON), &meta); err != nil {
		return Image{}, ErrNoImage
	}
	itemID, tag := "", ""
	if meta.ItemID != "" && meta.PrimaryTag != "" {
		itemID, tag = meta.ItemID, meta.PrimaryTag
	} else if meta.AlbumID != "" && meta.AlbumPrimaryTag != "" {
		itemID, tag = meta.AlbumID, meta.AlbumPrimaryTag
	}
	if itemID == "" || tag == "" {
		return Image{}, ErrNoImage
	}
	key := fmt.Sprintf("%s|%s|%s", trackID, itemID, tag)
	return s.cache.Get(ctx, key, func(ctx context.Context) (Image, error) {
		body, mime, err := s.source.GetImage(ctx, itemID, tag, s.maxWidth, s.maxHeight)
		if err != nil {
			return Image{}, err
		}
		return Image{Bytes: body, MIME: mime}, nil
	})
}

type cacheEntry struct {
	key   string
	image Image
	size  int64
}

type inflightCall struct {
	done  chan struct{}
	image Image
	err   error
}

// Cache is a bounded LRU with single-flight loading per key.
type Cache struct {
	mu         sync.Mutex
	maxBytes   int64
	maxEntries int
	bytes      int64
	lru        *list.List
	entries    map[string]*list.Element
	inflight   map[string]*inflightCall
}

// NewCache builds a bounded cache. Zero values use defaults.
func NewCache(maxBytes int64, maxEntries int) (*Cache, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxBytes
	}
	if maxEntries <= 0 {
		maxEntries = DefaultMaxEntries
	}
	return &Cache{
		maxBytes:   maxBytes,
		maxEntries: maxEntries,
		lru:        list.New(),
		entries:    make(map[string]*list.Element),
		inflight:   make(map[string]*inflightCall),
	}, nil
}

// Get returns a cached image or loads it once, coalescing concurrent misses.
func (c *Cache) Get(ctx context.Context, key string, load func(context.Context) (Image, error)) (Image, error) {
	c.mu.Lock()
	if element, ok := c.entries[key]; ok {
		c.lru.MoveToFront(element)
		image := element.Value.(*cacheEntry).image
		c.mu.Unlock()
		return image, nil
	}
	if call, ok := c.inflight[key]; ok {
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			return Image{}, ctx.Err()
		case <-call.done:
			return call.image, call.err
		}
	}
	call := &inflightCall{done: make(chan struct{})}
	c.inflight[key] = call
	c.mu.Unlock()

	image, err := load(ctx)

	c.mu.Lock()
	call.image = image
	call.err = err
	delete(c.inflight, key)
	if err == nil {
		c.addLocked(key, image)
	}
	close(call.done)
	c.mu.Unlock()
	return image, err
}

func (c *Cache) addLocked(key string, image Image) {
	if existing, ok := c.entries[key]; ok {
		c.removeLocked(existing)
	}
	size := int64(len(image.Bytes))
	if size > c.maxBytes {
		return
	}
	element := c.lru.PushFront(&cacheEntry{key: key, image: image, size: size})
	c.entries[key] = element
	c.bytes += size
	for (c.bytes > c.maxBytes || len(c.entries) > c.maxEntries) && c.lru.Len() > 0 {
		c.removeLocked(c.lru.Back())
	}
}

func (c *Cache) removeLocked(element *list.Element) {
	if element == nil {
		return
	}
	entry := element.Value.(*cacheEntry)
	c.lru.Remove(element)
	delete(c.entries, entry.key)
	c.bytes -= entry.size
}

// Stats returns retained entry and byte counts.
func (c *Cache) Stats() (int, int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries), c.bytes
}
