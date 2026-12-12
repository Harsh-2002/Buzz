package radio

import (
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/radio/artwork"
)

func (a *api) trackArt(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.mediaIdentity(w, r); !ok {
		return
	}
	trackID := r.PathValue("trackID")
	track, err := a.store.ArtworkTrack(r.Context(), trackID, a.epoch, time.Now().UTC().UnixMilli())
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		a.logger.Error("artwork track lookup failed")
		http.Error(w, "image unavailable", http.StatusServiceUnavailable)
		return
	}
	if !track.Eligible {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	if a.artwork == nil {
		http.Error(w, "image unavailable", http.StatusServiceUnavailable)
		return
	}
	image, err := a.artwork.Fetch(r.Context(), trackID, track.ImageJSON)
	if errors.Is(err, artwork.ErrNoImage) {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	if err != nil {
		a.logger.Warn("track artwork fetch failed")
		http.Error(w, "image unavailable", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", image.MIME)
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Length", strconv.Itoa(len(image.Bytes)))
	_, _ = w.Write(image.Bytes)
}
