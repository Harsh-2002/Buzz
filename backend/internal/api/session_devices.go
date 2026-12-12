package api

import (
	"context"
	"time"
)

// newUpstreamDeviceID returns the Jellyfin DeviceId for one sign-in. Jellyfin
// registers a device per (user, DeviceId) and returns the same access token to
// a second sign-in from the same pair, so a stable browser-supplied ID would
// make two sessions of one account share a token: signing out of either would
// revoke both. Every sign-in therefore gets its own random ID, kept only in
// that app session and never reused. The browser's own deviceId is still
// validated and used for rate limiting; it is not sent to Jellyfin.
func newUpstreamDeviceID() string {
	return "music-" + randomToken(16)
}

// accountHasLiveSession reports whether the account still has an unexpired app
// session. An error counts as "yes": never purge shared state on a failed read.
func (s *Server) accountHasLiveSession(serverID, userID string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	sessions, err := s.store.LiveSessions(ctx, serverID, userID)
	return err != nil || len(sessions) > 0
}
