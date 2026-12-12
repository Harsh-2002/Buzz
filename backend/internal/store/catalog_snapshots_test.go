package store

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestCatalogSnapshotRoundTripAndIsolation(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	built := time.Now().UTC().Truncate(time.Millisecond)
	data := []byte(`{"Version":1,"Title":"Track A"}`)
	snapshot := CatalogSnapshot{
		ServerID: "srv-a", UserID: "jf-a", LibraryKey: "lib-1",
		LibraryID: "lib-app", LibrarySourceID: "lib-1",
		BuiltAt: built, SyncedAt: built, Data: data,
	}
	if err := st.SaveCatalogSnapshot(ctx, snapshot); err != nil {
		t.Fatal(err)
	}
	loaded, err := st.LoadCatalogSnapshot(ctx, "srv-a", "jf-a", "lib-1")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.LibraryID != "lib-app" || loaded.LibrarySourceID != "lib-1" ||
		string(loaded.Data) != string(data) ||
		!loaded.BuiltAt.Equal(built) || !loaded.SyncedAt.Equal(built) {
		t.Fatalf("loaded snapshot = %+v", loaded)
	}

	// The same upstream user on another server and another account on the
	// same server must not see this row.
	if _, err := st.LoadCatalogSnapshot(ctx, "srv-b", "jf-a", "lib-1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-server load = %v", err)
	}
	if _, err := st.LoadCatalogSnapshot(ctx, "srv-a", "jf-b", "lib-1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-account load = %v", err)
	}

	// A row whose stored length disagrees with its blob is rejected.
	if _, err := st.db.ExecContext(ctx, `UPDATE catalog_snapshots SET bytes = bytes + 1
		WHERE server_id = ? AND user_id = ?`, "srv-a", "jf-a"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.LoadCatalogSnapshot(ctx, "srv-a", "jf-a", "lib-1"); err == nil ||
		!strings.Contains(err.Error(), "invalid catalog snapshot") {
		t.Fatalf("corrupt snapshot error = %v", err)
	}

	if err := st.DeleteCatalogSnapshot(ctx, "srv-a", "jf-a", "lib-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.LoadCatalogSnapshot(ctx, "srv-a", "jf-a", "lib-1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted snapshot error = %v", err)
	}
}

func TestCatalogSnapshotRejectsIncompleteRows(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	valid := CatalogSnapshot{
		ServerID: "srv-a", UserID: "jf-a", LibraryKey: "lib-1",
		LibraryID: "lib-app", LibrarySourceID: "lib-1",
		BuiltAt: time.Now().UTC(), SyncedAt: time.Now().UTC(), Data: []byte("{}"),
	}
	cases := map[string]CatalogSnapshot{}
	missingServer := valid
	missingServer.ServerID = ""
	cases["server"] = missingServer
	missingUser := valid
	missingUser.UserID = ""
	cases["user"] = missingUser
	missingLibrary := valid
	missingLibrary.LibraryID = ""
	cases["library"] = missingLibrary
	missingData := valid
	missingData.Data = nil
	cases["data"] = missingData
	missingBuilt := valid
	missingBuilt.BuiltAt = time.Time{}
	cases["built"] = missingBuilt
	missingSynced := valid
	missingSynced.SyncedAt = time.Time{}
	cases["synced"] = missingSynced
	for name, snapshot := range cases {
		if err := st.SaveCatalogSnapshot(ctx, snapshot); err == nil {
			t.Fatalf("%s: incomplete snapshot was accepted", name)
		}
	}
}
