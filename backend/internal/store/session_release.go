package store

// SetSessionReleaser registers a function that receives the upstream token and
// device ID of a session found expired. Expiry deletes the row, which holds the
// only copy of the token, so without this the Jellyfin device that sign-in
// registered would stay behind. The function runs on its own goroutine and must
// be best effort; set it once before serving requests.
func (s *Store) SetSessionReleaser(release func(token, deviceID string)) {
	if release == nil {
		s.sessionReleaser.Store(nil)
		return
	}
	s.sessionReleaser.Store(&release)
}

// releaseExpired hands an expired session's credentials to the releaser.
func (s *Store) releaseExpired(sess Session, tokenBlob []byte) {
	release := s.sessionReleaser.Load()
	if release == nil {
		return
	}
	plain, err := s.decrypt(tokenBlob, sessionAAD(sess.ServerID, sess.UserID, sess.DeviceID))
	if err != nil {
		return
	}
	token, device := string(plain), sess.DeviceID
	go (*release)(token, device)
}
