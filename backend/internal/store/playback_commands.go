package store

import "context"

type playbackCommandLock struct {
	token chan struct{}
	users int
}

// LockPlaybackCommands keeps app-session commands and their upstream reports
// ordered without holding a SQLite transaction during upstream I/O.
func (s *Store) LockPlaybackCommands(ctx context.Context, appSessionID string) (func(), error) {
	s.playbackMu.Lock()
	if s.playbackCommands == nil {
		s.playbackCommands = make(map[string]*playbackCommandLock)
	}
	lock := s.playbackCommands[appSessionID]
	if lock == nil {
		lock = &playbackCommandLock{token: make(chan struct{}, 1)}
		s.playbackCommands[appSessionID] = lock
	}
	lock.users++
	s.playbackMu.Unlock()

	releaseReference := func() {
		s.playbackMu.Lock()
		defer s.playbackMu.Unlock()
		lock.users--
		if lock.users == 0 {
			delete(s.playbackCommands, appSessionID)
		}
	}
	select {
	case lock.token <- struct{}{}:
		unlock := func() {
			<-lock.token
			releaseReference()
		}
		if err := ctx.Err(); err != nil {
			unlock()
			return nil, err
		}
		return unlock, nil
	case <-ctx.Done():
		releaseReference()
		return nil, ctx.Err()
	}
}
