package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestGuestIdentityLifecycle(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()
	now := time.Now().UTC()

	if _, _, err := st.GetGuestIdentity(ctx, "missing", now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing identity: %v", err)
	}
	if err := st.CreateGuestIdentity(ctx, "h1", "Sam", now); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateGuestIdentity(ctx, "h1", "Other", now); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate hash: %v", err)
	}
	got, renewed, err := st.GetGuestIdentity(ctx, "h1", now.Add(time.Minute))
	if err != nil || got.Name != "Sam" || renewed {
		t.Fatalf("fresh read = %+v renewed=%v %v", got, renewed, err)
	}
	// A read an hour later renews the sliding expiry once.
	if _, renewed, err := st.GetGuestIdentity(ctx, "h1", now.Add(2*time.Hour)); err != nil || !renewed {
		t.Fatalf("renewal = %v, %v", renewed, err)
	}
	if err := st.RenameGuestIdentity(ctx, "h1", "Samantha", now.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := st.GetGuestIdentity(ctx, "h1", now.Add(2*time.Hour)); got.Name != "Samantha" {
		t.Fatalf("renamed = %+v", got)
	}
	if err := st.RenameGuestIdentity(ctx, "nope", "X", now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("rename of a missing identity: %v", err)
	}
	// Idle for the whole lifetime: gone, and the read deletes the row.
	late := now.Add(2*time.Hour + GuestIdentityTTL)
	if _, _, err := st.GetGuestIdentity(ctx, "h1", late); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expired identity: %v", err)
	}
	if n, _ := st.CountGuestIdentities(ctx); n != 0 {
		t.Fatalf("rows after an expired read = %d", n)
	}
	// Rename refuses an expired row even before it is purged.
	if err := st.CreateGuestIdentity(ctx, "h2", "Old", now); err != nil {
		t.Fatal(err)
	}
	if err := st.RenameGuestIdentity(ctx, "h2", "New", now.Add(GuestIdentityTTL+time.Hour)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("rename of an expired identity: %v", err)
	}
	if n, err := st.PurgeGuestIdentities(ctx, now.Add(GuestIdentityTTL+time.Hour)); err != nil || n != 1 {
		t.Fatalf("purge = %d, %v", n, err)
	}
	// Forget is idempotent.
	for range 2 {
		if err := st.DeleteGuestIdentity(ctx, "h2"); err != nil {
			t.Fatal(err)
		}
	}
}

// The migration is additive: opening an existing data directory twice keeps rows.
func TestGuestIdentityTableIsAdditive(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := st.CreateGuestIdentity(ctx, "h", "Sam", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	again, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = again.Close() })
	if n, _ := again.CountGuestIdentities(ctx); n != 1 {
		t.Fatalf("rows after reopening = %d", n)
	}
}
