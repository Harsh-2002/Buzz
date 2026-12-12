package store

import (
	"testing"
)

func TestAppearancePreferencesPersistAndAreServerScoped(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	day := "ocean"
	_, updateErr := st.UpdateAppearance(t.Context(), "server-a", "shared-user", &day, nil, nil)
	closeErr := st.Close()
	if updateErr != nil || closeErr != nil {
		t.Fatalf("saving preferences: update %v, close %v", updateErr, closeErr)
	}

	st, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	for serverID, want := range map[string]AppearancePreferences{
		"server-a": {Day: "ocean", Night: "mono", Mode: "system", ModeSet: false},
		"server-b": {Day: "mono", Night: "mono", Mode: "system", ModeSet: false},
	} {
		got, err := st.GetAppearance(t.Context(), serverID, "shared-user")
		if err != nil || got != want {
			t.Errorf("%s preferences = %+v, %v; want %+v", serverID, got, err, want)
		}
	}

	// A mode-only write marks the choice explicit without touching palettes,
	// and a later palette-only write keeps it.
	mode := "dark"
	got, err := st.UpdateAppearance(t.Context(), "server-a", "shared-user", nil, nil, &mode)
	if err != nil {
		t.Fatal(err)
	}
	if want := (AppearancePreferences{Day: "ocean", Night: "mono", Mode: "dark", ModeSet: true}); got != want {
		t.Fatalf("mode update = %+v, want %+v", got, want)
	}
	night := "lilac"
	got, err = st.UpdateAppearance(t.Context(), "server-a", "shared-user", nil, &night, nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := (AppearancePreferences{Day: "ocean", Night: "lilac", Mode: "dark", ModeSet: true}); got != want {
		t.Fatalf("palette update after mode = %+v, want %+v", got, want)
	}
	// A mode-only write on an account with no row creates it with the Mono
	// defaults and the explicit mode.
	got, err = st.UpdateAppearance(t.Context(), "server-b", "shared-user", nil, nil, ptr("light"))
	if err != nil {
		t.Fatal(err)
	}
	if want := (AppearancePreferences{Day: "mono", Night: "mono", Mode: "light", ModeSet: true}); got != want {
		t.Fatalf("mode-only new row = %+v, want %+v", got, want)
	}
}

// A database written before synced modes existed gains the columns in place:
// palettes survive untouched, the mode defaults to System, and nothing counts
// as an explicit mode choice yet.
func TestAppearanceModeColumnsMigrateExistingRows(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdateAppearance(t.Context(), "srv", "usr", ptr("ocean"), ptr("lilac"), ptr("dark")); err != nil {
		t.Fatal(err)
	}
	// Rewind the schema to the pre-mode shape, as an older binary left it.
	for _, statement := range []string{
		`ALTER TABLE appearance_preferences DROP COLUMN mode_set`,
		`ALTER TABLE appearance_preferences DROP COLUMN mode`,
	} {
		if _, err := st.db.ExecContext(t.Context(), statement); err != nil {
			t.Fatalf("rewind schema: %v", err)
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
	got, err := st.GetAppearance(t.Context(), "srv", "usr")
	if err != nil {
		t.Fatal(err)
	}
	if want := (AppearancePreferences{Day: "ocean", Night: "lilac", Mode: "system", ModeSet: false}); got != want {
		t.Fatalf("migrated preferences = %+v, want %+v", got, want)
	}
}
