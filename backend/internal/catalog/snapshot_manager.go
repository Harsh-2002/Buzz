package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/jellyfin"
	"github.com/Harsh-2002/Buzz/backend/internal/store"
)

const (
	snapshotValidationTimeout = 5 * time.Second
	snapshotAccessTimeout     = 3 * time.Second
)

// SnapshotStore persists one validated, token-free projection per
// server/account/library key. It is implemented by the SQLite store.
type SnapshotStore interface {
	LoadCatalogSnapshot(ctx context.Context, serverID, userID, libraryKey string) (*store.CatalogSnapshot, error)
	SaveCatalogSnapshot(ctx context.Context, snapshot store.CatalogSnapshot) error
	DeleteCatalogSnapshot(ctx context.Context, serverID, userID, libraryKey string) error
}

type Option func(*Manager)

func WithSnapshotStore(snapshotStore SnapshotStore) Option {
	return func(m *Manager) {
		m.snapshots = snapshotStore
	}
}

func WithSnapshotLimits(maxBytes int, maxAge time.Duration) Option {
	return func(m *Manager) {
		if maxBytes > 0 {
			if maxBytes > store.MaxCatalogSnapshotBytes {
				maxBytes = store.MaxCatalogSnapshotBytes
			}
			m.snapshotMaxBytes = maxBytes
		}
		if maxAge > 0 {
			m.snapshotMaxAge = maxAge
		}
	}
}

type userPolicySource interface {
	Me(ctx context.Context, token, deviceID string) (*jellyfin.User, error)
}

// snapshotLibraryKey is the library part of a snapshot's key. The library is
// chosen automatically (see chooseMusicLibrary), so every snapshot uses the one
// key; the library it was built from is stored in the row itself.
func (m *Manager) snapshotLibraryKey() string {
	return "auto"
}

func (m *Manager) entryKey(user User) string {
	return user.ServerID + "\x00" + user.ID + "\x00" + m.snapshotLibraryKey()
}

// loadSnapshot returns a validated projection for this account and library.
// The stored JSON never contains an upstream token or a token-bearing URL. A
// failed validation removes only this account's row so it cannot be reused.
func (m *Manager) loadSnapshot(ctx context.Context, user User) *Projection {
	if m.snapshots == nil || user.ServerID == "" || user.ID == "" {
		return nil
	}
	key := m.entryKey(user)
	epoch := m.snapshotEpoch(key)

	m.snapshotMu.Lock()
	snapshot, err := m.snapshots.LoadCatalogSnapshot(ctx, user.ServerID, user.ID, m.snapshotLibraryKey())
	m.snapshotMu.Unlock()
	if err != nil {
		return nil
	}

	drop := func() {
		m.bumpSnapshotEpoch(key)
		m.deleteSnapshot(user)
	}
	if snapshot == nil || snapshot.LibraryID == "" || snapshot.LibrarySourceID == "" ||
		snapshot.BuiltAt.IsZero() || len(snapshot.Data) == 0 ||
		len(snapshot.Data) > m.snapshotMaxBytes ||
		(m.snapshotMaxAge > 0 && time.Since(snapshot.BuiltAt) > m.snapshotMaxAge) {
		drop()
		return nil
	}
	if m.libraryID != "" && snapshot.LibraryID != m.libraryID && snapshot.LibrarySourceID != m.libraryID {
		drop()
		return nil
	}
	accessCtx, cancel := context.WithTimeout(ctx, snapshotAccessTimeout)
	err = m.checkAccess(accessCtx, user, snapshot.LibrarySourceID, true)
	cancel()
	if err != nil {
		if shouldDeleteSnapshot(err) {
			drop()
		}
		return nil
	}
	var projection Projection
	if err := json.Unmarshal(snapshot.Data, &projection); err != nil {
		drop()
		return nil
	}
	if projection.Library.ID != snapshot.LibraryID || projection.Library.SourceID != snapshot.LibrarySourceID {
		drop()
		return nil
	}
	// An Invalidate or replacement that happened during the read or access
	// check must win over this older snapshot.
	if !m.snapshotEpochCurrent(key, epoch) {
		return nil
	}
	return &projection
}

func (m *Manager) snapshotEpoch(key string) uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.epochs[key]
}

func (m *Manager) snapshotEpochCurrent(key string, epoch uint64) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.epochs[key] == epoch
}

func (m *Manager) bumpSnapshotEpoch(key string) {
	m.mu.Lock()
	m.epochs[key]++
	m.mu.Unlock()
}

func (m *Manager) checkAccountPolicy(ctx context.Context, user User) error {
	validator, ok := m.source.(userPolicySource)
	if !ok {
		return nil
	}
	me, err := validator.Me(ctx, user.Token, user.DeviceID)
	if err != nil {
		return err
	}
	if me.ID != "" && me.ID != user.ID {
		return jellyfin.ErrUnauthorized
	}
	if me.Policy.IsDisabled || !me.Policy.EnableMediaPlayback {
		return jellyfin.ErrForbidden
	}
	return nil
}

// checkAccess revalidates the live account policy and music-library visibility.
// It is deliberately cheap (two metadata calls) and never scans the library.
func (m *Manager) checkAccess(ctx context.Context, user User, librarySourceID string, checkPolicy bool) error {
	if user.ID == "" || librarySourceID == "" {
		return ErrLibraryNotVisible
	}
	if checkPolicy {
		if err := m.checkAccountPolicy(ctx, user); err != nil {
			return err
		}
	}
	views, err := m.source.UserViews(ctx, user.Token, user.DeviceID, user.ID)
	if err != nil {
		return err
	}
	var music []jellyfin.BaseItem
	for _, view := range views {
		if strings.EqualFold(view.CollectionType, "music") {
			music = append(music, view)
		}
	}
	if len(music) == 0 {
		return ErrNoMusicLibrary
	}
	for _, view := range music {
		if view.ID == librarySourceID {
			return nil
		}
	}
	return ErrLibraryNotVisible
}

// Authorize revalidates the live account and library before an operation that
// depends on cached visibility, such as a favorite mutation, a media start or
// a download. A permanent denial also drops the cached entry and snapshot so
// later reads cannot keep serving the revoked account.
func (m *Manager) Authorize(ctx context.Context, user User, librarySourceID string) error {
	return m.authorize(ctx, user, librarySourceID, true)
}

// AuthorizeLibrary revalidates only the live library view. Callers use it when
// they have just checked the account policy themselves, such as the download
// routes that call the Jellyfin download-policy check first.
func (m *Manager) AuthorizeLibrary(ctx context.Context, user User, librarySourceID string) error {
	return m.authorize(ctx, user, librarySourceID, false)
}

func (m *Manager) authorize(ctx context.Context, user User, librarySourceID string, checkPolicy bool) error {
	if user.Token == "" {
		return jellyfin.ErrUnauthorized
	}
	err := m.checkAccess(ctx, user, librarySourceID, checkPolicy)
	if err == nil {
		return nil
	}
	// A rejected token is one session's problem while the account has other
	// live sessions: the caller revokes that session, and the shared cache
	// stays for the others.
	if shouldDeleteSnapshot(err) && !m.tokenIsSessionScoped(ctx, user, err) {
		m.discardEntryAndSnapshot(user, m.entryKey(user))
	}
	// A mutation has no valid "no library" success response; report a
	// visibility denial instead.
	if errors.Is(err, ErrNoMusicLibrary) {
		return ErrLibraryNotVisible
	}
	return err
}

func (m *Manager) saveSnapshot(user User, projection *Projection, epoch uint64) {
	if m.snapshots == nil || user.ServerID == "" || user.ID == "" || projection == nil ||
		projection.Truncated {
		return
	}
	if err := validateProjection(projection); err != nil {
		return
	}
	data, err := json.Marshal(projection)
	if err != nil || len(data) == 0 || len(data) > m.snapshotMaxBytes {
		return
	}
	key := m.entryKey(user)

	// Serialize durable mutations and re-check the generation only after the
	// slow JSON work. A superseded build or an invalidation must never
	// resurrect an older row.
	m.snapshotMu.Lock()
	defer m.snapshotMu.Unlock()
	m.mu.Lock()
	e := m.entries[key]
	valid := e != nil && e.buildEpoch == epoch && e.projection == projection &&
		m.epochs[key] == epoch
	m.mu.Unlock()
	if !valid {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), snapshotValidationTimeout)
	defer cancel()
	_ = m.snapshots.SaveCatalogSnapshot(ctx, store.CatalogSnapshot{
		ServerID:        user.ServerID,
		UserID:          user.ID,
		LibraryKey:      m.snapshotLibraryKey(),
		LibraryID:       projection.Library.ID,
		LibrarySourceID: projection.Library.SourceID,
		BuiltAt:         projection.BuiltAt,
		SyncedAt:        projection.SyncedAt,
		Data:            data,
	})
}

// discardSnapshotIfCurrent deletes the durable row only while the failing
// build still owns this account generation. It is safe to call after the
// state lock has been released and never blocks m.mu on SQLite work.
func (m *Manager) discardSnapshotIfCurrent(user User, key string, e *entry, epoch uint64) {
	if m.snapshots == nil || user.ServerID == "" || user.ID == "" {
		return
	}
	m.snapshotMu.Lock()
	defer m.snapshotMu.Unlock()
	m.mu.Lock()
	current := m.entries[key] == e && e.buildEpoch == epoch && m.epochs[key] == epoch
	if current {
		m.epochs[key]++
	}
	m.mu.Unlock()
	if current {
		m.deleteSnapshotLocked(user)
	}
}

// discardEntryAndSnapshot removes the account generation and its durable row
// as one ordered operation against saves, while keeping m.mu out of SQLite.
func (m *Manager) discardEntryAndSnapshot(user User, key string) {
	m.snapshotMu.Lock()
	defer m.snapshotMu.Unlock()
	m.mu.Lock()
	if e := m.entries[key]; e != nil {
		delete(m.entries, key)
		if e.cancel != nil {
			e.cancel()
		}
	}
	m.epochs[key]++
	m.mu.Unlock()
	if m.snapshots != nil && user.ServerID != "" && user.ID != "" {
		m.deleteSnapshotLocked(user)
	}
}

func (m *Manager) deleteSnapshot(user User) {
	if m.snapshots == nil || user.ServerID == "" || user.ID == "" {
		return
	}
	m.snapshotMu.Lock()
	defer m.snapshotMu.Unlock()
	m.deleteSnapshotLocked(user)
}

func (m *Manager) deleteSnapshotLocked(user User) {
	ctx, cancel := context.WithTimeout(context.Background(), snapshotValidationTimeout)
	defer cancel()
	_ = m.snapshots.DeleteCatalogSnapshot(ctx, user.ServerID, user.ID, m.snapshotLibraryKey())
}

func shouldDeleteSnapshot(err error) bool {
	return errors.Is(err, ErrNoMusicLibrary) ||
		errors.Is(err, ErrLibraryNotVisible) || errors.Is(err, jellyfin.ErrUnauthorized) ||
		errors.Is(err, jellyfin.ErrForbidden) || errors.Is(err, jellyfin.ErrNotFound)
}
