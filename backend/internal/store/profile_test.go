package store

import (
	"context"
	"errors"
	"testing"
)

func TestProfilePreferencesPersistAndStayPerAccount(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if got, err := st.GetProfile(ctx, "srv", "usr-a"); err != nil || got != (ProfilePreferences{}) {
		t.Fatalf("default = %+v, %v", got, err)
	}
	saved, err := st.UpdateProfile(ctx, "srv", "usr-a", "Harsh", nil)
	if err != nil || saved != (ProfilePreferences{DisplayName: "Harsh", Revision: 1}) {
		t.Fatalf("save = %+v, %v", saved, err)
	}
	zero := int64(0)
	if _, err := st.UpdateProfile(ctx, "srv", "usr-a", "Stale", &zero); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale revision error = %v, want ErrConflict", err)
	}
	// The same user id on another server, and another user, are separate rows.
	if _, err := st.UpdateProfile(ctx, "srv", "usr-b", "Bee", &zero); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.GetProfile(ctx, "other-srv", "usr-a"); got != (ProfilePreferences{}) {
		t.Fatalf("other server saw %+v", got)
	}
	// A revision for an account with no row is only ever 0.
	five := int64(5)
	if _, err := st.UpdateProfile(ctx, "srv", "usr-c", "Sea", &five); !errors.Is(err, ErrConflict) {
		t.Fatalf("future revision error = %v, want ErrConflict", err)
	}
	if got, _ := st.GetProfile(ctx, "srv", "usr-c"); got != (ProfilePreferences{}) {
		t.Fatalf("a rejected write created %+v", got)
	}
	// Clearing keeps the revision moving forward.
	if cleared, err := st.UpdateProfile(ctx, "srv", "usr-a", "", nil); err != nil || cleared != (ProfilePreferences{Revision: 2}) {
		t.Fatalf("clear = %+v, %v", cleared, err)
	}
	if _, err := st.UpdateProfile(ctx, "srv", "usr-a", "Again", nil); err != nil {
		t.Fatal(err)
	}

	// The preference survives a restart, and clearing listening data
	// (ClearUserData) does not reset a name.
	if err := st.ClearUserData(ctx, "usr-a"); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if got, _ := st.GetProfile(ctx, "srv", "usr-a"); got != (ProfilePreferences{DisplayName: "Again", Revision: 3}) {
		t.Fatalf("after restart = %+v", got)
	}
	if got, _ := st.GetProfile(ctx, "srv", "usr-b"); got != (ProfilePreferences{DisplayName: "Bee", Revision: 1}) {
		t.Fatalf("other user after restart = %+v", got)
	}
}

func TestDisplayNameLookupForParty(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()
	if name, ok := st.DisplayName("usr-a"); ok || name != "" {
		t.Fatalf("unset = %q, %v", name, ok)
	}
	if name, ok := st.DisplayName(""); ok || name != "" {
		t.Fatalf("empty id = %q, %v", name, ok)
	}
	if _, err := st.UpdateProfile(ctx, "srv", "usr-a", "Harsh", nil); err != nil {
		t.Fatal(err)
	}
	if name, ok := st.DisplayName("usr-a"); !ok || name != "Harsh" {
		t.Fatalf("set = %q, %v", name, ok)
	}
	if name, ok := st.DisplayName("usr-b"); ok || name != "" {
		t.Fatalf("other account = %q, %v", name, ok)
	}
	if _, err := st.UpdateProfile(ctx, "srv", "usr-a", "", nil); err != nil {
		t.Fatal(err)
	}
	if name, ok := st.DisplayName("usr-a"); ok || name != "" {
		t.Fatalf("cleared = %q, %v", name, ok)
	}
}

// Clearing listening data is about history, not preferences: like the
// palettes, the profile name and the library refresh interval survive it.
func TestClearUserDataKeepsPreferences(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()
	if _, err := st.UpdateProfile(ctx, "srv", "usr-a", "Harsh", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdateLibraryPreferences(ctx, "srv", "usr-a", 45, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdateAppearance(ctx, "srv", "usr-a", ptr("ocean"), nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := st.ClearUserData(ctx, "usr-a"); err != nil {
		t.Fatal(err)
	}
	if name, ok := st.DisplayName("usr-a"); !ok || name != "Harsh" {
		t.Fatalf("profile name after clear = %q, %v", name, ok)
	}
	if minutes, ok := st.LibraryRefreshMinutes(ctx, "srv", "usr-a"); !ok || minutes != 45 {
		t.Fatalf("refresh interval after clear = %d, %v", minutes, ok)
	}
	if got, _ := st.GetAppearance(ctx, "srv", "usr-a"); got.Day != "ocean" {
		t.Fatalf("appearance after clear = %+v", got)
	}
}

func ptr(s string) *string { return &s }
