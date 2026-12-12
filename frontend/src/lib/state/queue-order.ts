/**
 * Pure helpers for the player's queue model: play context, shuffle order,
 * repeat advance rules, and validation of queues restored from storage. The
 * player store owns the reactive state and the audio-session sequencing;
 * everything here is deterministic and testable without a browser.
 */

import type { Track } from '#lib/api/types.ts';
import { safeInternalHref } from '#lib/url.ts';

export type PlayContextKind =
	| 'album'
	| 'playlist'
	| 'search'
	| 'shelf'
	| 'songs'
	| 'liked'
	| 'artist'
	| 'genre'
	| 'download'
	| 'similar'
	| 'queue';

export interface PlayContext {
	kind: PlayContextKind;
	id?: string;
	title: string;
	href?: string;
}

export type RepeatMode = 'off' | 'all' | 'one';

export type TrackSource = 'album' | 'search' | 'queue' | 'shelf' | 'download';

export interface QueueItem {
	/** Stable per-entry identity for Devices queue commands; minted once per entry. */
	entryId?: string;
	id: string;
	title: string;
	subtitle: string;
	artUrl: string | null;
	durationMs: number | null;
	artistId: string | null;
	albumId: string | null;
	track: Track | null;
	source: TrackSource;
	renditionId?: string | null;
	artVersion?: string | null;
	offline?: boolean;
	unavailable?: boolean;
	disc?: number;
	no?: number;
}

export type DefaultContextSource = 'album' | 'search' | 'queue' | 'shelf' | 'download';

export function defaultPlayContext(source: DefaultContextSource): PlayContext {
	switch (source) {
		case 'album':
			return { kind: 'album', title: 'Album' };
		case 'search':
			return { kind: 'search', title: 'Search', href: '/search' };
		case 'shelf':
			return { kind: 'shelf', title: 'Home', href: '/' };
		case 'download':
			return { kind: 'download', title: 'Downloaded', href: '/library/downloads' };
		default:
			return { kind: 'queue', title: 'Queue', href: '/queue' };
	}
}

/**
 * Library lists name themselves: "Playing from" must read Songs or Liked
 * Songs, never the Search or Home label of the source they borrow a TrackSource
 * from, and the crumb links back to the list the queue came from.
 */
export const SONGS_PLAY_CONTEXT: PlayContext = {
	kind: 'songs',
	title: 'Songs',
	href: '/library/songs'
};

export const LIKED_PLAY_CONTEXT: PlayContext = {
	kind: 'liked',
	title: 'Liked Songs',
	href: '/library/liked'
};

/** Clamp a stored or dragged volume into the element's 0–1 range. */
export function clampVolume(value: number): number {
	if (!Number.isFinite(value)) return 1;
	return Math.min(1, Math.max(0, value));
}

function defaultRandom(): number {
	if (typeof crypto !== 'undefined' && typeof crypto.getRandomValues === 'function') {
		const values = new Uint32Array(1);
		crypto.getRandomValues(values);
		return values[0] / 2 ** 32;
	}
	return Math.random();
}

/**
 * Fisher–Yates over a copy. Shuffle only the upcoming slice so the played
 * prefix and the current track never move.
 */
export function shuffleUpcoming<T>(
	items: readonly T[],
	random: () => number = defaultRandom
): T[] {
	const shuffled = [...items];
	for (let index = shuffled.length - 1; index > 0; index -= 1) {
		const sample = Math.min(0.999999999, Math.max(0, random()));
		const target = Math.floor(sample * (index + 1));
		[shuffled[index], shuffled[target]] = [shuffled[target], shuffled[index]];
	}
	return shuffled;
}

function queueKey(item: unknown): unknown {
	if (item && typeof item === 'object') {
		const record = item as {
			id?: unknown;
			source?: unknown;
			renditionId?: unknown;
		};
		if (record.id !== undefined) {
			return `${String(record.source ?? '')}\u0000${String(record.id)}\u0000${String(
				record.renditionId ?? ''
			)}`;
		}
	}
	return item;
}

/**
 * True when the upcoming slice still holds exactly the items captured before
 * shuffling, regardless of order. Duplicate tracks keep their multiplicity.
 */
export function upcomingMatches<T>(
	current: readonly T[],
	restore: readonly T[] | null | undefined
): boolean {
	if (!restore || current.length !== restore.length) return false;
	const counts = new Map<unknown, number>();
	for (const item of restore) {
		const key = queueKey(item);
		counts.set(key, (counts.get(key) ?? 0) + 1);
	}
	for (const item of current) {
		const key = queueKey(item);
		const remaining = counts.get(key) ?? 0;
		if (remaining === 0) return false;
		counts.set(key, remaining - 1);
	}
	return true;
}

export interface AdvanceState {
	hasTrack: boolean;
	upNext: number;
	autoplay: boolean;
	online: boolean;
	repeat: RepeatMode;
	queueLength: number;
}

/**
 * Whether Next has anywhere to go:
 * an upcoming item; autoplay continuation with repeat off and a connection;
 * or a repeat-all wrap over a multi-item queue. Repeat one never enables Next
 * on its own.
 */
export function canAdvanceQueue(state: AdvanceState): boolean {
	if (!state.hasTrack) return false;
	if (state.upNext > 0) return true;
	if (state.repeat === 'all' && state.queueLength > 1) return true;
	return state.repeat === 'off' && state.autoplay && state.online;
}

export function nextRepeatMode(mode: RepeatMode): RepeatMode {
	if (mode === 'off') return 'all';
	if (mode === 'all') return 'one';
	return 'off';
}

export function isRepeatMode(value: unknown): value is RepeatMode {
	return value === 'off' || value === 'all' || value === 'one';
}

/** A stored context is only useful if it still has label text. */
export function sanitizePlayContext(value: unknown): PlayContext | null {
	if (!value || typeof value !== 'object') return null;
	const record = value as Record<string, unknown>;
	if (typeof record.title !== 'string' || record.title.trim() === '') return null;
	const kinds: PlayContextKind[] = [
		'album',
		'playlist',
		'search',
		'shelf',
		'songs',
		'liked',
		'artist',
		'genre',
		'download',
		'similar',
		'queue'
	];
	const kind = kinds.includes(record.kind as PlayContextKind)
		? (record.kind as PlayContextKind)
		: 'queue';
	const href = safeInternalHref(record.href);
	return {
		kind,
		title: record.title,
		...(typeof record.id === 'string' && record.id ? { id: record.id } : {}),
		...(href ? { href } : {})
	};
}

/** Upper bound for one restored queue. Storage is untrusted and can be huge. */
export const MAX_RESTORED_QUEUE_ITEMS = 1000;

const TRACK_SOURCES: readonly TrackSource[] = [
	'album',
	'search',
	'queue',
	'shelf',
	'download'
];

export function isTrackSource(value: unknown): value is TrackSource {
	return TRACK_SOURCES.includes(value as TrackSource);
}

function storedId(value: unknown): string | null {
	if (typeof value !== 'string') return null;
	const trimmed = value.trim();
	if (trimmed === '' || trimmed !== value) return null;
	return value;
}

function storedArtUrl(value: unknown): string | null {
	if (typeof value !== 'string') return null;
	return value.startsWith('/api/v1/art/') || value.startsWith('blob:') ? value : null;
}

function nonNegativeNumber(value: unknown): number | null {
	if (typeof value !== 'number' || !Number.isFinite(value) || value < 0) return null;
	return value;
}

function storedPosition(value: unknown): number | undefined {
	if (typeof value !== 'number' || !Number.isFinite(value) || value < 0) return undefined;
	return Math.floor(value);
}

function storedTrack(value: unknown): Track | null {
	if (!value || typeof value !== 'object' || Array.isArray(value)) return null;
	const track = value as Partial<Track>;
	if (typeof track.id !== 'string' || track.id === '' || typeof track.title !== 'string') {
		return null;
	}
	return track as Track;
}

/**
 * Validate one queue item from storage. Required identity and display fields
 * are preserved only when they have the exact shape the components render;
 * optional fields fall back instead of surfacing `NaN` or an unsafe URL.
 */
export function sanitizeQueueItem(value: unknown): QueueItem | null {
	if (!value || typeof value !== 'object' || Array.isArray(value)) return null;
	const record = value as Record<string, unknown>;
	const id = storedId(record.id);
	const title = typeof record.title === 'string' && record.title.trim() !== ''
		? record.title
		: null;
	if (!id || !title) return null;
	const subtitle = typeof record.subtitle === 'string' && record.subtitle.trim() !== ''
		? record.subtitle
		: 'Song';
	const disc = storedPosition(record.disc);
	const no = storedPosition(record.no);
	const renditionId = storedId(record.renditionId);
	const entryId = storedId(record.entryId);
	return {
		...(entryId ? { entryId } : {}),
		id,
		title,
		subtitle,
		artUrl: storedArtUrl(record.artUrl),
		durationMs: nonNegativeNumber(record.durationMs),
		artistId: storedId(record.artistId),
		albumId: storedId(record.albumId),
		track: storedTrack(record.track),
		source: isTrackSource(record.source) ? record.source : 'queue',
		...(renditionId ? { renditionId } : {}),
		...(typeof record.artVersion === 'string' ? { artVersion: record.artVersion } : {}),
		offline: record.offline === true,
		unavailable: record.unavailable === true,
		...(disc !== undefined ? { disc } : {}),
		...(no !== undefined ? { no } : {})
	};
}

export interface RestoredQueueSnapshot {
	items: QueueItem[];
	index: number;
	positionMs: number;
	trackEnded: boolean;
	context: PlayContext | null;
}

/**
 * Validate a persisted queue and re-anchor its current index. Items that do
 * not pass `sanitizeQueueItem` are dropped; the index follows the nearest
 * surviving item at or after the stored position. Malformed numbers become
 * safe defaults, the position is clamped to the selected track, and the queue
 * length is bounded.
 */
export function sanitizeStoredQueue(value: unknown): RestoredQueueSnapshot | null {
	if (!value || typeof value !== 'object' || Array.isArray(value)) return null;
	const record = value as Record<string, unknown>;
	if (!Array.isArray(record.items) || record.items.length === 0) return null;
	const raw = record.items;
	const requested =
		typeof record.index === 'number' && Number.isFinite(record.index)
			? Math.trunc(record.index)
			: 0;
	const target = Math.max(0, Math.min(requested, raw.length - 1));
	const entries: Array<{ at: number; item: QueueItem }> = [];
	for (let at = 0; at < raw.length && entries.length < MAX_RESTORED_QUEUE_ITEMS; at += 1) {
		const item = sanitizeQueueItem(raw[at]);
		if (item) entries.push({ at, item });
	}
	if (entries.length === 0) return null;
	let index = entries.findIndex((entry) => entry.at === target);
	if (index < 0) index = entries.findIndex((entry) => entry.at > target);
	if (index < 0) index = entries.length - 1;
	const items = entries.map((entry) => entry.item);
	const current = items[index];
	let positionMs = nonNegativeNumber(record.positionMs) ?? 0;
	if (current.durationMs && current.durationMs > 0) {
		positionMs = Math.min(positionMs, current.durationMs);
	}
	return {
		items,
		index,
		positionMs,
		trackEnded: record.trackEnded === true,
		context: sanitizePlayContext(record.context)
	};
}

/** Mint a stable Devices entry id (`ent_…`) for a queue entry that lacks one. */
export function ensureEntryId(item: QueueItem): string {
	if (!item.entryId) {
		try {
			item.entryId = `ent_${crypto.randomUUID()}`;
		} catch {
			item.entryId = `ent_${Date.now().toString(36)}${Math.random().toString(36).slice(2, 10)}`;
		}
	}
	return item.entryId;
}

export interface QueueScan<T> {
	queue: readonly T[];
	from: number;
}

/**
 * Run an async queue scan against one snapshot and revalidate it before the
 * caller uses the index. If the queue or the starting index changed while an
 * offline item check was pending, scan the current snapshot again; after the
 * attempts run out, callers stay put rather than applying a stale index.
 */
export async function findStableQueueIndex<T>(
	read: () => QueueScan<T>,
	scan: (queue: readonly T[], from: number) => Promise<number>,
	isCurrent: () => boolean,
	attempts = 2
): Promise<(QueueScan<T> & { index: number }) | null> {
	const tries = Math.max(1, Math.trunc(attempts));
	for (let attempt = 0; attempt < tries; attempt += 1) {
		if (!isCurrent()) return null;
		const start = read();
		const index = await scan(start.queue, start.from);
		if (!isCurrent()) return null;
		const latest = read();
		if (latest.queue === start.queue && latest.from === start.from) {
			return { queue: latest.queue, from: latest.from, index };
		}
	}
	return null;
}
