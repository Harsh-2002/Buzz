package store

import (
	"context"
	"testing"
	"time"
)

// Names are purely derived now: the legacy name_custom column is retained for
// additive-only migrations, but UpdateDeviceLabel (the only production write
// after registration) always clears it and overwrites the display name, so a
// row renamed by an older build reverts to its derived name on its next
// registration. This seeds such a legacy row with raw SQL.
func TestDeviceLegacyCustomRowRevertsOnLabelUpdate(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()
	now := time.Now().UTC()
	if _, err := st.db.ExecContext(ctx, `INSERT INTO devices
		(id, server_id, user_id, browser_key_hash, name, base_name, name_custom, name_ordinal, kind,
		 standalone, capabilities_json, created_at, last_seen_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"dev_legacy", "srv", "usr", "hash1", "Kitchen iPhone", "This iPhone", 1, 1, "phone", 0, "",
		nowMillis(now), nowMillis(now)); err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateDeviceLabel(ctx, "srv", "usr", "dev_legacy", "Music on iPhone", "Music on iPhone", 1, "phone", true); err != nil {
		t.Fatal(err)
	}
	row, err := st.DeviceByID(ctx, "srv", "usr", "dev_legacy")
	if err != nil {
		t.Fatal(err)
	}
	if row.Name != "Music on iPhone" || row.BaseName != "Music on iPhone" {
		t.Fatalf("legacy row not reverted to derived name: %+v", row)
	}
	var custom int
	if err := st.db.QueryRowContext(ctx, `SELECT name_custom FROM devices WHERE id = ?`, "dev_legacy").Scan(&custom); err != nil {
		t.Fatal(err)
	}
	if custom != 0 {
		t.Fatalf("legacy name_custom = %d, want cleared to 0", custom)
	}
}
