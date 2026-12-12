package store

import (
	"context"
	"errors"
	"testing"
)

func TestLibraryPreferencesDefaultPersistAndStayPerAccount(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if got, err := st.GetLibraryPreferences(ctx, "srv", "usr-a"); err != nil || got != (LibraryPreferences{RefreshMinutes: 15}) {
		t.Fatalf("default = %+v, %v", got, err)
	}
	if _, ok := st.LibraryRefreshMinutes(ctx, "srv", "usr-a"); ok {
		t.Fatal("an unsaved account reported a saved interval")
	}
	saved, err := st.UpdateLibraryPreferences(ctx, "srv", "usr-a", 45, nil)
	if err != nil || saved != (LibraryPreferences{RefreshMinutes: 45, Revision: 1}) {
		t.Fatalf("save = %+v, %v", saved, err)
	}
	zero := int64(0)
	if _, err := st.UpdateLibraryPreferences(ctx, "srv", "usr-a", 5, &zero); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale revision = %v, want ErrConflict", err)
	}
	if _, err := st.UpdateLibraryPreferences(ctx, "srv", "usr-b", 5, &zero); err != nil {
		t.Fatal(err)
	}
	// The table itself refuses an interval outside 1–1440.
	for _, bad := range []int{0, 1441, -1} {
		if _, err := st.UpdateLibraryPreferences(ctx, "srv", "usr-c", bad, nil); err == nil {
			t.Fatalf("minutes %d was stored", bad)
		}
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if minutes, ok := st.LibraryRefreshMinutes(ctx, "srv", "usr-a"); !ok || minutes != 45 {
		t.Fatalf("after restart a = %d, %v", minutes, ok)
	}
	if minutes, ok := st.LibraryRefreshMinutes(ctx, "srv", "usr-b"); !ok || minutes != 5 {
		t.Fatalf("after restart b = %d, %v", minutes, ok)
	}
	if got, _ := st.GetLibraryPreferences(ctx, "srv", "usr-d"); got.RefreshMinutes != 15 {
		t.Fatalf("other account = %+v", got)
	}
}
