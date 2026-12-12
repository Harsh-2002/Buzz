package catalog

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/jellyfin"
	"github.com/Harsh-2002/Buzz/backend/internal/store"
)

func othersFor(users ...User) Option {
	return WithSessionFallback(func(_ context.Context, _, _, excludeToken string) []User {
		var out []User
		for _, user := range users {
			if user.Token != excludeToken {
				out = append(out, user)
			}
		}
		return out
	})
}

// A scan started with a dead token retries with another live session of the
// same account instead of failing or dropping the shared projection.
func TestScanRetriesWithAnotherLiveSessionWhenItsTokenIsDead(t *testing.T) {
	source := newSnapshotSource()
	// token-dead has no account upstream (revoked); token-live is valid.
	source.accounts["token-live"] = snapshotAccountFor("jf-a", "lib-a", "a", "Track A")
	dead := snapshotUser("jf-a", "srv-a", "token-dead")
	live := snapshotUser("jf-a", "srv-a", "token-live")

	manager := NewManager(source, nil, time.Hour, othersFor(dead, live))
	t.Cleanup(manager.Close)
	projection, _, err := manager.Get(context.Background(), dead)
	if err != nil || projection == nil || projection.TrackBySource["trk-a"] == nil {
		t.Fatalf("scan with a dead token and a live fallback = %v, %v", projection, err)
	}
}

// With no other session, a dead token is the account being denied, as before.
func TestScanWithNoOtherSessionStillFailsOnDeadToken(t *testing.T) {
	source := newSnapshotSource()
	manager := NewManager(source, nil, time.Hour, othersFor())
	t.Cleanup(manager.Close)
	_, _, err := manager.Get(context.Background(), snapshotUser("jf-a", "srv-a", "token-dead"))
	if !errors.Is(err, jellyfin.ErrUnauthorized) {
		t.Fatalf("err = %v, want unauthorized", err)
	}
}

// Only a 401 falls back; other failures are reported, not retried elsewhere.
func TestScanFallbackIgnoresNonAuthFailures(t *testing.T) {
	source := newSnapshotSource()
	account := snapshotAccountFor("jf-a", "lib-a", "a", "Track A")
	account.viewErr = jellyfin.ErrUnreachable
	source.accounts["token-a"] = account
	source.accounts["token-b"] = snapshotAccountFor("jf-a", "lib-a", "a", "Track A")
	manager := NewManager(source, nil, time.Hour,
		othersFor(snapshotUser("jf-a", "srv-a", "token-b")))
	t.Cleanup(manager.Close)
	_, _, err := manager.Get(context.Background(), snapshotUser("jf-a", "srv-a", "token-a"))
	if !errors.Is(err, jellyfin.ErrUnreachable) {
		t.Fatalf("err = %v, want unreachable", err)
	}
}

// A rejected token in the live access check keeps the shared cache while the
// account has another session, and drops it when it does not.
func TestAuthorizeKeepsCacheForOneDeadSessionOnly(t *testing.T) {
	for _, tc := range []struct {
		name      string
		hasOthers bool
		wantKept  bool
	}{
		{"another live session", true, true},
		{"last session", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st, err := store.Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = st.Close() })
			source := newSnapshotSource()
			source.accounts["token-live"] = snapshotAccountFor("jf-a", "lib-a", "a", "Track A")
			live := snapshotUser("jf-a", "srv-a", "token-live")
			dead := snapshotUser("jf-a", "srv-a", "token-dead")
			var opts []Option
			opts = append(opts, WithSnapshotStore(st))
			if tc.hasOthers {
				opts = append(opts, othersFor(live, dead))
			}
			manager := NewManager(source, nil, time.Hour, opts...)
			t.Cleanup(manager.Close)
			if _, _, err := manager.Get(context.Background(), live); err != nil {
				t.Fatal(err)
			}
			waitFor(t, func() bool {
				row, err := st.LoadCatalogSnapshot(context.Background(), "srv-a", "jf-a", "auto")
				return err == nil && row != nil
			}, "snapshot was not saved")

			err = manager.Authorize(context.Background(), dead, "lib-a")
			if !errors.Is(err, jellyfin.ErrUnauthorized) {
				t.Fatalf("authorize with a dead token = %v, want unauthorized", err)
			}
			manager.mu.Lock()
			_, kept := manager.entries[manager.entryKey(live)]
			manager.mu.Unlock()
			row, rowErr := st.LoadCatalogSnapshot(context.Background(), "srv-a", "jf-a", "auto")
			rowKept := rowErr == nil && row != nil
			if kept != tc.wantKept || rowKept != tc.wantKept {
				t.Fatalf("entry kept = %v, snapshot kept = %v, want %v", kept, rowKept, tc.wantKept)
			}
		})
	}
}
