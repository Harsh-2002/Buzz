package catalog

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/Harsh-2002/Buzz/backend/internal/radio/jellyfin"
)

type artistRow struct {
	Key  string
	Name string
	Role string
}

type genreRow struct {
	Key    string
	Name   string
	Weight float64
}

type trackRecord struct {
	JellyfinID      string
	SourceID        string
	CatalogRevision string
	MediaRevision   string
	Title           string
	AlbumKey        string
	AlbumName       string
	ArtistsJSON     string
	GenresJSON      string
	ImageJSON       string
	RuntimeMS       int64
	Artists         []artistRow
	Genres          []genreRow
}

func (s *Service) publish(ctx context.Context, items []jellyfin.Item, nowMS int64) (int, error) {
	var active int
	err := s.store.WithTx(ctx, func(tx *sql.Tx) error {
		seen := make([]string, 0, len(items))
		for _, item := range items {
			if item.ID == "" {
				continue
			}
			seen = append(seen, item.ID)
			record, err := buildTrackRecord(item)
			if err != nil {
				// A malformed item is still "seen" so it is not aged; it just
				// cannot be used until the source supplies valid metadata.
				continue
			}
			if err := upsertTrack(ctx, tx, record, nowMS); err != nil {
				return err
			}
		}
		seenJSON, err := json.Marshal(seen)
		if err != nil {
			return fmt.Errorf("catalog: encode seen ids: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE tracks
			SET missed_scans = missed_scans + 1,
			    catalog_active = CASE WHEN missed_scans + 1 >= 2 THEN 0 ELSE catalog_active END
			WHERE NOT EXISTS (
				SELECT 1 FROM json_each(?) AS seen
				WHERE seen.value = tracks.jellyfin_id
			)`, string(seenJSON)); err != nil {
			return fmt.Errorf("catalog: age missing tracks: %w", err)
		}
		return tx.QueryRowContext(ctx, `
			SELECT COUNT(*) FROM tracks
			WHERE catalog_active = 1 AND suppressed_at_ms IS NULL`).Scan(&active)
	})
	if err != nil {
		return 0, err
	}
	return active, nil
}

func upsertTrack(ctx context.Context, tx *sql.Tx, record trackRecord, nowMS int64) error {
	var trackID string
	err := tx.QueryRowContext(ctx, "SELECT id FROM tracks WHERE jellyfin_id = ?", record.JellyfinID).Scan(&trackID)
	if errors.Is(err, sql.ErrNoRows) {
		trackID = randomTrackID()
	} else if err != nil {
		return fmt.Errorf("catalog: lookup track: %w", err)
	}

	var albumKey, albumName, sourceID, imageJSON any
	if record.AlbumKey != "" {
		albumKey = record.AlbumKey
	}
	if record.AlbumName != "" {
		albumName = record.AlbumName
	}
	if record.SourceID != "" {
		sourceID = record.SourceID
	}
	if record.ImageJSON != "" {
		imageJSON = record.ImageJSON
	}

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO tracks(
			id, jellyfin_id, source_id, catalog_revision, media_revision,
			title, album_key, album_name, artists_json, genres_json, image_json,
			runtime_ms, catalog_active, missed_scans, last_seen_ms
		) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1, 0, ?)
		ON CONFLICT(jellyfin_id) DO UPDATE SET
			source_id = excluded.source_id,
			catalog_revision = excluded.catalog_revision,
			media_revision = excluded.media_revision,
			title = excluded.title,
			album_key = excluded.album_key,
			album_name = excluded.album_name,
			artists_json = excluded.artists_json,
			genres_json = excluded.genres_json,
			image_json = excluded.image_json,
			runtime_ms = excluded.runtime_ms,
			catalog_active = 1,
			missed_scans = 0,
			last_seen_ms = excluded.last_seen_ms`,
		trackID, record.JellyfinID, sourceID, record.CatalogRevision, record.MediaRevision,
		record.Title, albumKey, albumName, record.ArtistsJSON, record.GenresJSON, imageJSON,
		record.RuntimeMS, nowMS); err != nil {
		return fmt.Errorf("catalog: upsert track: %w", err)
	}

	if _, err := tx.ExecContext(ctx, "DELETE FROM track_artists WHERE track_id = ?", trackID); err != nil {
		return fmt.Errorf("catalog: reset artists: %w", err)
	}
	for _, artist := range record.Artists {
		if _, err := tx.ExecContext(ctx, `
			INSERT OR IGNORE INTO track_artists(track_id, artist_key, role)
			VALUES(?, ?, ?)`, trackID, artist.Key, artist.Role); err != nil {
			return fmt.Errorf("catalog: insert artist: %w", err)
		}
	}

	if _, err := tx.ExecContext(ctx, "DELETE FROM track_genres WHERE track_id = ?", trackID); err != nil {
		return fmt.Errorf("catalog: reset genres: %w", err)
	}
	for _, genre := range record.Genres {
		if _, err := tx.ExecContext(ctx, `
			INSERT OR IGNORE INTO track_genres(track_id, genre_key, weight)
			VALUES(?, ?, ?)`, trackID, genre.Key, genre.Weight); err != nil {
			return fmt.Errorf("catalog: insert genre: %w", err)
		}
	}
	return nil
}

func buildTrackRecord(item jellyfin.Item) (trackRecord, error) {
	if item.ID == "" || strings.TrimSpace(item.Name) == "" {
		return trackRecord{}, errors.New("catalog: item missing identity or title")
	}
	source := selectedSource(item)
	runtimeTicks := item.RunTimeTicks
	if runtimeTicks <= 0 && source != nil {
		runtimeTicks = source.RunTimeTicks
	}
	runtimeMS := runtimeTicks / 10_000
	if runtimeMS <= 0 {
		return trackRecord{}, errors.New("catalog: item has no usable duration")
	}

	artists, names := buildArtists(item)
	genres, genreNames := buildGenres(item.Genres)
	albumKey := ""
	if item.AlbumID != "" {
		albumKey = "album:id:" + item.AlbumID
	} else if strings.TrimSpace(item.Album) != "" {
		albumKey = "album:name:" + strings.ToLower(strings.TrimSpace(item.Album))
	}
	imageJSON := buildImageJSON(item)
	sourceID := ""
	if source != nil {
		sourceID = source.ID
	}
	artistsJSON, _ := json.Marshal(names)
	genresJSON, _ := json.Marshal(genreNames)

	return trackRecord{
		JellyfinID:      item.ID,
		SourceID:        sourceID,
		CatalogRevision: catalogRevision(item),
		MediaRevision:   mediaRevision(item, source),
		Title:           strings.TrimSpace(item.Name),
		AlbumKey:        albumKey,
		AlbumName:       strings.TrimSpace(item.Album),
		ArtistsJSON:     string(artistsJSON),
		GenresJSON:      string(genresJSON),
		ImageJSON:       imageJSON,
		RuntimeMS:       runtimeMS,
		Artists:         artists,
		Genres:          genres,
	}, nil
}

func selectedSource(item jellyfin.Item) *jellyfin.MediaSource {
	for i := range item.MediaSources {
		if item.MediaSources[i].ID != "" {
			return &item.MediaSources[i]
		}
	}
	return nil
}

func buildArtists(item jellyfin.Item) ([]artistRow, []string) {
	primary := make([]artistRow, 0, len(item.ArtistItems))
	if len(item.ArtistItems) > 0 {
		for _, artist := range item.ArtistItems {
			name := strings.TrimSpace(artist.Name)
			if name == "" {
				continue
			}
			primary = append(primary, artistRow{Key: artistKey(artist.ID, name), Name: name, Role: "primary"})
		}
	} else {
		for _, name := range item.Artists {
			name = strings.TrimSpace(name)
			if name == "" {
				continue
			}
			primary = append(primary, artistRow{Key: artistKey("", name), Name: name, Role: "primary"})
		}
	}

	rows := append([]artistRow(nil), primary...)
	seenNames := make(map[string]bool, len(rows))
	display := make([]string, 0, len(rows))
	seenKeys := make(map[string]bool)
	addName := func(name string) {
		key := strings.ToLower(name)
		if name == "" || seenNames[key] {
			return
		}
		seenNames[key] = true
		display = append(display, name)
	}
	for _, artist := range primary {
		addName(artist.Name)
		seenKeys[artist.Key+"\x00primary"] = true
	}

	for _, name := range item.Artists {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		if seenNames[strings.ToLower(name)] {
			continue
		}
		key := artistKey("", name)
		if seenKeys[key+"\x00primary"] {
			continue
		}
		rows = append(rows, artistRow{Key: key, Name: name, Role: "featured"})
		addName(name)
	}
	for _, artist := range item.AlbumArtists {
		name := strings.TrimSpace(artist.Name)
		if name == "" {
			continue
		}
		key := artistKey(artist.ID, name)
		rows = append(rows, artistRow{Key: key, Name: name, Role: "album"})
		addName(name)
	}
	return uniqueArtists(rows), display
}

func uniqueArtists(rows []artistRow) []artistRow {
	seen := make(map[string]bool, len(rows))
	out := make([]artistRow, 0, len(rows))
	for _, row := range rows {
		key := row.Key + "\x00" + row.Role
		if row.Key == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, row)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Role != out[j].Role {
			return roleRank(out[i].Role) < roleRank(out[j].Role)
		}
		return out[i].Name < out[j].Name
	})
	return out
}

func roleRank(role string) int {
	switch role {
	case "primary":
		return 0
	case "featured":
		return 1
	case "album":
		return 2
	default:
		return 3
	}
}

func artistKey(id, name string) string {
	if strings.TrimSpace(id) != "" {
		return "id:" + strings.TrimSpace(id)
	}
	return "name:" + strings.ToLower(strings.TrimSpace(name))
}

func buildGenres(values []string) ([]genreRow, []string) {
	rows := make([]genreRow, 0, len(values))
	names := make([]string, 0, len(values))
	seen := make(map[string]bool)
	for _, value := range values {
		name := strings.TrimSpace(value)
		key := strings.ToLower(name)
		if name == "" || seen[key] {
			continue
		}
		seen[key] = true
		names = append(names, name)
		rows = append(rows, genreRow{Key: key, Name: name, Weight: 1})
	}
	return rows, names
}

func buildImageJSON(item jellyfin.Item) string {
	primaryTag := ""
	if item.ImageTags != nil {
		primaryTag = item.ImageTags["Primary"]
	}
	if primaryTag == "" && item.AlbumPrimaryImageTag == "" {
		return ""
	}
	payload := struct {
		ItemID          string `json:"itemId,omitempty"`
		PrimaryTag      string `json:"primaryTag,omitempty"`
		AlbumID         string `json:"albumId,omitempty"`
		AlbumPrimaryTag string `json:"albumPrimaryTag,omitempty"`
		MaxWidth        int    `json:"maxWidth"`
		MaxHeight       int    `json:"maxHeight"`
	}{
		ItemID:          item.ID,
		PrimaryTag:      primaryTag,
		AlbumID:         item.AlbumID,
		AlbumPrimaryTag: item.AlbumPrimaryImageTag,
		MaxWidth:        768,
		MaxHeight:       768,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return ""
	}
	return string(body)
}

func catalogRevision(item jellyfin.Item) string {
	artists := make([]string, 0, len(item.ArtistItems)+len(item.AlbumArtists)+len(item.Artists))
	for _, artist := range item.ArtistItems {
		artists = append(artists, artist.ID+"\x00"+artist.Name)
	}
	for _, artist := range item.AlbumArtists {
		artists = append(artists, "album\x00"+artist.ID+"\x00"+artist.Name)
	}
	artists = append(artists, item.Artists...)
	genres := append([]string(nil), item.Genres...)
	sort.Strings(artists)
	sort.Strings(genres)
	primaryTag := ""
	if item.ImageTags != nil {
		primaryTag = item.ImageTags["Primary"]
	}
	return hashJSON(struct {
		ID         string   `json:"id"`
		Etag       string   `json:"etag"`
		DateSaved  string   `json:"dateLastSaved"`
		Title      string   `json:"title"`
		AlbumID    string   `json:"albumId"`
		Album      string   `json:"album"`
		Artists    []string `json:"artists"`
		Genres     []string `json:"genres"`
		PrimaryTag string   `json:"primaryTag"`
		AlbumTag   string   `json:"albumPrimaryTag"`
	}{
		ID:         item.ID,
		Etag:       item.Etag,
		DateSaved:  item.DateLastSaved,
		Title:      item.Name,
		AlbumID:    item.AlbumID,
		Album:      item.Album,
		Artists:    artists,
		Genres:     genres,
		PrimaryTag: primaryTag,
		AlbumTag:   item.AlbumPrimaryImageTag,
	})
}

func mediaRevision(item jellyfin.Item, source *jellyfin.MediaSource) string {
	payload := struct {
		ItemID       string `json:"itemId"`
		ItemEtag     string `json:"itemEtag"`
		RuntimeTicks int64  `json:"runtimeTicks"`
		SourceID     string `json:"sourceId"`
		SourceETag   string `json:"sourceEtag"`
		Container    string `json:"container"`
		Size         int64  `json:"size"`
		SourceTicks  int64  `json:"sourceRuntimeTicks"`
	}{
		ItemID:       item.ID,
		ItemEtag:     item.Etag,
		RuntimeTicks: item.RunTimeTicks,
	}
	if source != nil {
		payload.SourceID = source.ID
		payload.SourceETag = source.ETag
		payload.Container = source.Container
		payload.Size = source.Size
		payload.SourceTicks = source.RunTimeTicks
	}
	return hashJSON(payload)
}

func hashJSON(value any) string {
	body, err := json.Marshal(value)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(body)
	return "rev_" + hex.EncodeToString(sum[:])
}

func randomTrackID() string {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		panic("catalog: crypto/rand failed: " + err.Error())
	}
	return "trk_" + hex.EncodeToString(raw[:])
}
