// Package eligibility holds the station's track selection limits.
package eligibility

// MaxTrackRuntimeMS caps one station track at 20 minutes. Normal songs stay
// well below this; long DJ mixes would monopolize the station and require a
// full normalized rendition plus MP3 fallback far beyond the 512 MiB
// production memory budget.
const MaxTrackRuntimeMS int64 = 20 * 60 * 1000

// Playable reports whether a track runtime fits the station playout limits.
func Playable(runtimeMS int64) bool {
	return runtimeMS > 0 && runtimeMS <= MaxTrackRuntimeMS
}
