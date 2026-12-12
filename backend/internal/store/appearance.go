package store

import (
	"context"
	"database/sql"
	"errors"
)

// Accounts with no saved appearance row get Mono in both slots and System
// mode. A row exists only after an explicit PUT, so saved choices (including
// Classic) are kept. ModeSet records whether the account has ever explicitly
// saved a mode: a palette-only row (or no row) has ModeSet=false, which is
// what lets a browser seed the account once from its legacy local
// `music-theme` choice after this field shipped.
const (
	defaultPalette   = "mono"
	defaultThemeMode = "system"
)

type AppearancePreferences struct {
	Day     string
	Night   string
	Mode    string
	ModeSet bool
}

func (s *Store) GetAppearance(ctx context.Context, serverID, userID string) (AppearancePreferences, error) {
	var prefs AppearancePreferences
	var modeSet int
	err := s.db.QueryRowContext(ctx, `
		SELECT day, night, mode, mode_set FROM appearance_preferences WHERE server_id = ? AND user_id = ?`,
		serverID, userID).Scan(&prefs.Day, &prefs.Night, &prefs.Mode, &modeSet)
	if errors.Is(err, sql.ErrNoRows) {
		return AppearancePreferences{Day: defaultPalette, Night: defaultPalette, Mode: defaultThemeMode}, nil
	}
	if err != nil {
		return prefs, err
	}
	if prefs.Mode == "" {
		prefs.Mode = defaultThemeMode
	}
	prefs.ModeSet = modeSet != 0
	return prefs, nil
}

func (s *Store) UpdateAppearance(ctx context.Context, serverID, userID string, day, night, mode *string) (AppearancePreferences, error) {
	var prefs AppearancePreferences
	var modeSet int
	modeSetValue := 0
	if mode != nil {
		modeSetValue = 1
	}
	// Apply only supplied fields to the current row and return that write's
	// saved state. An omitted mode keeps the stored value and its ModeSet
	// flag; a supplied mode marks the choice explicit.
	err := s.db.QueryRowContext(ctx, `
		INSERT INTO appearance_preferences (server_id, user_id, day, night, mode, mode_set)
		VALUES (?1, ?2, COALESCE(?3, ?5), COALESCE(?4, ?5), COALESCE(?6, ?7), ?8)
		ON CONFLICT (server_id, user_id) DO UPDATE SET
			day = COALESCE(?3, appearance_preferences.day),
			night = COALESCE(?4, appearance_preferences.night),
			mode = COALESCE(?6, appearance_preferences.mode),
			mode_set = CASE WHEN ?6 IS NOT NULL THEN 1 ELSE appearance_preferences.mode_set END
		RETURNING day, night, mode, mode_set`,
		serverID, userID, day, night, defaultPalette, mode, defaultThemeMode, modeSetValue).
		Scan(&prefs.Day, &prefs.Night, &prefs.Mode, &modeSet)
	if err != nil {
		return prefs, err
	}
	if prefs.Mode == "" {
		prefs.Mode = defaultThemeMode
	}
	prefs.ModeSet = modeSet != 0
	return prefs, nil
}
