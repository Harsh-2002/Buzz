/**
 * Pure room-state rules shared by the member and guest stores. Kept free of
 * imports so the reducers can be exercised directly (unit tests, race hunts)
 * without a browser or a server.
 */

export interface AnchorLike {
	entryId: string | null;
	playing: boolean;
	positionMs: number;
	anchoredAt: string;
}

/** A stable identity for one playback anchor: a new seek, pick or skip is a new anchor. */
export function anchorKey(playback: AnchorLike): string {
	return `${playback.entryId ?? ''}|${playback.anchoredAt}|${playback.positionMs}|${playback.playing ? 1 : 0}`;
}

export function sameAnchor(left: AnchorLike, right: AnchorLike): boolean {
	return anchorKey(left) === anchorKey(right);
}

/** Snapshots only move forwards: an older revision never replaces a newer one. */
export function shouldAcceptSnapshot(currentRevision: number | null, incomingRevision: number): boolean {
	if (!Number.isSafeInteger(incomingRevision) || incomingRevision < 0) return false;
	return currentRevision === null || incomingRevision >= currentRevision;
}

/** Entry ids present in `after` but not in `before`, in `after` order. */
export function newEntryIds(before: readonly string[], after: readonly string[]): string[] {
	const known = new Set(before);
	return after.filter((id) => !known.has(id));
}

/** Prune a tracked set of entry ids down to the ones still in the queue. */
export function keepLiveEntries(tracked: readonly string[], live: readonly string[]): string[] {
	const present = new Set(live);
	return tracked.filter((id) => present.has(id));
}

/**
 * Ids of the entries at or after the current one: the region the
 * no-duplicate rule covers. When nothing is current the whole queue waits.
 */
export function waitingEntryIds(
	entries: readonly { id: string }[],
	currentEntryId: string | null
): string[] {
	const at = entries.findIndex((entry) => entry.id === currentEntryId);
	return entries.slice(Math.max(0, at)).map((entry) => entry.id);
}

export function indexOfEntry(entries: readonly { id: string }[], entryId: string | null): number {
	if (!entryId) return -1;
	return entries.findIndex((entry) => entry.id === entryId);
}

/** The next entry after `index` for which `visible` holds, or null. */
export function nextVisible<T extends { id: string }>(
	entries: readonly T[],
	index: number,
	visible: (entry: T) => boolean
): T | null {
	if (index < 0) return null;
	return entries.slice(index + 1).find((entry) => visible(entry)) ?? null;
}

/** The nearest earlier entry for which `visible` holds, or null. */
export function previousVisible<T extends { id: string }>(
	entries: readonly T[],
	index: number,
	visible: (entry: T) => boolean
): T | null {
	if (index <= 0) return null;
	return [...entries.slice(0, index)].reverse().find((entry) => visible(entry)) ?? null;
}
