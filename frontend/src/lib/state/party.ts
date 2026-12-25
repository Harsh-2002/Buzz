import { ApiError, request } from '#lib/api/client.ts';
import type { Track } from '#lib/api/types.ts';
import { guestLinkEntry } from '#lib/state/guest-link.js';
import type { PlayContext } from '#lib/state/queue-order.ts';

export interface PartyPlayback {
	entryId: string | null;
	playing: boolean;
	positionMs: number;
	anchoredAt: string;
	serverTime: string;
}

export type PartyVisibility = 'private' | 'public';
export type PartySource = 'queue' | 'radio';

export interface PartyMember {
	id: string;
	name: string;
	host: boolean;
	online: boolean;
	kind: 'member' | 'guest';
}

export interface PartySettings {
	membersCanAdd: boolean;
	membersCanControl: boolean;
	/** The host's phone-listening opt-in for guests. Default off. */
	guestAudio: boolean;
}

export interface PartyLimits {
	members: number;
	entries: number;
}

export interface PartyEntry {
	id: string;
	addedBy: string | null;
	addedByName: string | null;
	track: Track | null;
}

/** The host's view of a public room's link; never contains the invite. */
export interface PartyGuestMeta {
	expiresAt: string;
	joined: number;
	max: number;
}

export interface PartySnapshot {
	source: PartySource;
	radioListeningAllowed: boolean;
	/** Member-only display context (playlist/album label); never sent to guests. */
	context: PlayContext | null;
	id: string;
	name: string;
	visibility: PartyVisibility;
	revision: number;
	host: boolean;
	you: string;
	members: PartyMember[];
	settings: PartySettings;
	limits: PartyLimits;
	entries: PartyEntry[];
	playback: PartyPlayback;
	/** Only the host of a public room receives this. */
	guest?: PartyGuestMeta;
}

/** One person in the host's joined list (GET /party/rooms/{id}/joined). */
export interface PartyJoinedPerson {
	id: string;
	kind: 'member' | 'guest';
	name: string;
	host: boolean;
	present: boolean;
	online: boolean;
	memberId: string | null;
	firstJoinedAt: string;
	lastSeenAt: string;
	removed: boolean;
}

export interface PartyJoinedList {
	revision: number;
	joined: PartyJoinedPerson[];
}

export interface PartyCapabilities {
	guestRooms: boolean;
	guestAudio: { host: boolean; room: boolean; service: boolean };
	maxGuests: number;
	maxEntries: number;
	minGuestLinkMinutes: number;
	guestLinkMinutes: number;
	maxGuestLinkMinutes: number;
}

/** What the host sees once: create, enable and rotate return it. */
export interface PartyGuestLinkResult {
	guestInvite: string;
	guestUrl: string;
	guestExpiresAt: string;
}

export interface PartyQueueSeed {
	trackIds: string[];
	currentIndex?: number | null;
	positionMs?: number;
	playing?: boolean;
	context?: PlayContext | null;
}

export interface PartyCreateOptions {
	name: string;
	visibility: PartyVisibility;
	/** Public rooms only; sent only when visibility is 'public'. */
	guestLinkMinutes?: number;
	guestAcknowledgement?: boolean;
	source?: PartySource;
	queue?: PartyQueueSeed;
}

export interface PartyBatchRequest {
	mode: 'replace' | 'append' | 'next';
	trackIds: string[];
	currentIndex?: number | null;
	positionMs?: number;
	playing?: boolean;
	context?: PlayContext | null;
	audioFormats?: string[];
	source?: 'queue';
}

/** The display-only snapshot a guest receives. It has no track identity. */
export interface PartyGuestEntry {
	id: string;
	title: string;
	artist: string | null;
	durationMs: number;
	/** The adder's display name, as the People list shows it. */
	by?: string;
	/** True when this guest added the song (so it can be removed after a reload). */
	mine?: boolean;
}

export interface PartyGuestSnapshot {
	source: PartySource;
	radioListeningAllowed: boolean;
	permissions: { add: boolean; controlPlayback: boolean };
	id: string;
	name: string;
	visibility: 'public';
	revision: number;
	you: string;
	members: PartyMember[];
	limits: { members: number; guests: number; entries: number };
	entries: PartyGuestEntry[];
	playback: PartyPlayback;
	guestAudio: { enabled: boolean; mode: 'host' | 'room'; message: string };
}

export interface PartyGuestSession {
	memberId: string;
	name: string;
	csrfToken: string;
	expiresAt: string;
	remembered?: boolean;
}

/** One Jam search result for a guest. `token` is opaque and room-scoped. */
export interface PartyGuestSearchItem {
	token: string;
	title: string;
	artist: string | null;
	album: string | null;
	durationMs: number;
}

const LIFETIME_STEPS = [15, 30, 60, 120, 240];

/** The link lifetimes a host can pick, inside the server's bounds. */
export function guestLifetimeOptions(caps: Pick<PartyCapabilities, 'minGuestLinkMinutes' | 'maxGuestLinkMinutes' | 'guestLinkMinutes'>): number[] {
	const steps = LIFETIME_STEPS.filter(
		(minutes) => minutes >= caps.minGuestLinkMinutes && minutes <= caps.maxGuestLinkMinutes
	);
	const preferred = caps.guestLinkMinutes;
	if (
		preferred > 0 &&
		preferred >= caps.minGuestLinkMinutes &&
		preferred <= caps.maxGuestLinkMinutes &&
		!steps.includes(preferred)
	) {
		steps.push(preferred);
	}
	return steps.sort((a, b) => a - b);
}

export function guestLifetimeLabel(minutes: number): string {
	if (minutes < 60 || minutes % 60 !== 0) return `${minutes} min`;
	const hours = minutes / 60;
	return `${hours} ${hours === 1 ? 'hour' : 'hours'}`;
}

/** “1 h 52 min”, “8 min”, or “under a minute”, for a time left. */
export function timeLeftLabel(ms: number): string {
	if (!Number.isFinite(ms) || ms < 60_000) return 'under a minute';
	const minutes = Math.floor(ms / 60_000);
	if (minutes < 60) return `${minutes} min`;
	const hours = Math.floor(minutes / 60);
	const rest = minutes % 60;
	return rest === 0 ? `${hours} h` : `${hours} h ${rest} min`;
}

export function isPublicRoom(
	room: Pick<PartySnapshot, 'visibility'> | Pick<PartyGuestSnapshot, 'visibility'> | null | undefined
): boolean {
	return room?.visibility === 'public';
}

/** “just now”, “5 min ago”, “2 h ago”, “3 days ago”, for a last-seen time. */
export function timeAgoLabel(iso: string, nowMs = Date.now()): string {
	const at = Date.parse(iso);
	if (!Number.isFinite(at)) return '';
	const diff = Math.max(0, nowMs - at);
	const minutes = Math.floor(diff / 60_000);
	if (minutes < 1) return 'just now';
	if (minutes < 60) return `${minutes} min ago`;
	const hours = Math.floor(minutes / 60);
	if (hours < 24) return `${hours} ${hours === 1 ? 'hour' : 'hours'} ago`;
	const days = Math.floor(hours / 24);
	return `${days} ${days === 1 ? 'day' : 'days'} ago`;
}

export type PartyAudioMode = 'direct' | 'progressive';

/** One member's negotiated room-audio path for the current entry. */
export interface PartyAudioStream {
	entryId: string;
	mode: PartyAudioMode;
	contentType: string;
	/** Absolute source offset of a progressive stream; 0 for direct. */
	basePositionMs: number;
	durationMs: number;
	streamUrl: string;
}

export function partyPath(id: string): string {
	return `/party/rooms/${encodeURIComponent(id)}`;
}

export function partyLink(origin: string, id: string, invite?: string): URL {
	const url = new URL('/party', origin);
	url.searchParams.set('room', id);
	if (invite) url.hash = encodeURIComponent(invite);
	return url;
}

export function partyDestination(url: URL): { id: string; invite: string } | null {
	const id = url.searchParams.get('room') ?? '';
	if (url.pathname !== '/party' || !/^[A-Za-z0-9_-]{1,128}$/.test(id)) return null;
	try {
		// The app's skip link uses this fragment too; it is never an invite.
		const invite = url.hash === '#main-content' ? '' : decodeURIComponent(url.hash.slice(1));
		return { id, invite };
	} catch {
		return null;
	}
}

const ROOM_ID = /^[A-Za-z0-9_-]{1,128}$/;

/**
 * `/party?room=<id>&guest=1` is a guest link; the secret is in the fragment.
 * app.html decides with the same function (guest-link.js) before the app runs.
 */
export function isGuestLinkUrl(url: Pick<URL, 'pathname' | 'search'>): boolean {
	return guestLinkEntry(url.pathname, url.search, '').guest;
}

export function guestLinkRoom(url: URL): string | null {
	if (!isGuestLinkUrl(url)) return null;
	const rooms = url.searchParams.getAll('room');
	return rooms.length === 1 && ROOM_ID.test(rooms[0]) ? rooms[0] : null;
}

/** The invite from a guest link fragment, or '' when absent or malformed. */
export function guestInviteFromHash(hash: string): string {
	return guestLinkEntry('/party', '?guest=1', hash).invite;
}

export interface ResolvedGuestLink {
	/** The address to copy or share. */
	url: string;
	/** A short, calm warning for the host, or ''. */
	note: string;
}

function loopbackHost(hostname: string): boolean {
	return hostname === 'localhost' || hostname === '127.0.0.1' || hostname === '[::1]' || hostname === '::1';
}

/**
 * The server builds a guest link from MUSIC_PUBLIC_ORIGIN, which defaults to a
 * loopback address. Such a link opens nothing for a guest. When the server's
 * origin is that default, share the address the host is using instead; when it
 * is a real address that differs from this browser's, keep it (it is what the
 * operator configured and what the guest cookie needs) and say so.
 */
export function resolveGuestLink(serverUrl: string, browserOrigin: string): ResolvedGuestLink {
	let link: URL;
	let here: URL;
	try {
		link = new URL(serverUrl);
		here = new URL(browserOrigin);
	} catch {
		return { url: serverUrl, note: '' };
	}
	if (link.origin === here.origin) return { url: serverUrl, note: '' };
	if (loopbackHost(link.hostname) && !loopbackHost(here.hostname)) {
		const fixed = new URL(`${link.pathname}${link.search}${link.hash}`, here.origin);
		return {
			url: fixed.href,
			note: 'This server has no public address set, so the link uses the address you’re on. Check that your guests can open it.'
		};
	}
	if (loopbackHost(link.hostname)) {
		return { url: serverUrl, note: '' };
	}
	return {
		url: serverUrl,
		note: `This link points to ${link.host}, not ${here.host}. Open it once yourself before you share it.`
	};
}

export function guestRoomPath(id: string): string {
	return `${partyPath(id)}/guest`;
}

/** The same address without its fragment: what stays in history and the bar. */
export function guestLinkWithoutSecret(url: URL): string {
	return `${url.pathname}${url.search}`;
}

export function roomPosition(playback: PartyPlayback, elapsedMs: number, durationMs?: number): number {
	const anchorAge = Date.parse(playback.serverTime) - Date.parse(playback.anchoredAt);
	const advance = playback.playing ? Math.max(0, anchorAge || 0) + elapsedMs : 0;
	return Math.round(Math.min(durationMs || Infinity, Math.max(0, playback.positionMs + advance)));
}

const PRESENCE_READ_FLOOR_MS = 3000;

// A stream carries invalidations only. Keep the latest member-specific snapshot
// and never treat an open TCP connection as proof that the room is current.
export function watchPartyRoom(
	id: string,
	callbacks: {
		onSnapshot: (snapshot: PartySnapshot, live: boolean, receivedAt: number) => void;
		/** A revision arrived; fetch a fresh snapshot but keep current audio. */
		onStale: () => void;
		/** The event connection was lost; hold room audio until fresh state. */
		onDisconnect: () => void;
		onUnavailable: (error: ApiError) => void;
	}
): { close: () => void; refresh: () => void } {
	const path = partyPath(id);
	const stream = new EventSource(`/api/v1${path}/events`);
	let closed = false;
	let announcedRevision: number | null = null;
	let active: AbortController | undefined;
	let presenceTimer: ReturnType<typeof setTimeout> | undefined;
	let lastPresenceRead = 0;

	function refresh(): void {
		if (closed) return;
		active?.abort();
		const controller = new AbortController();
		active = controller;
		void request<PartySnapshot>(path, { signal: controller.signal })
			.then((snapshot) => {
				if (controller.signal.aborted) return;
				callbacks.onSnapshot(
					snapshot,
					announcedRevision !== null && snapshot.revision >= announcedRevision,
					performance.now()
				);
			})
			.catch((error: unknown) => {
				if (controller.signal.aborted) return;
				callbacks.onStale();
				if (error instanceof ApiError && [401, 403, 404, 410].includes(error.status)) {
					close();
					callbacks.onUnavailable(error);
				}
			});
	}

	function close(): void {
		closed = true;
		stream.close();
		active?.abort();
		clearTimeout(presenceTimer);
	}

	stream.addEventListener('revision', (event: MessageEvent<string>) => {
		if (closed) return;
		const data = event.data.trim();
		const revision = Number(data);
		if (!/^(0|[1-9]\d*)$/.test(data) || !Number.isSafeInteger(revision)) return;
		if (announcedRevision !== null && revision <= announcedRevision) return;
		announcedRevision = revision;
		callbacks.onStale();
		refresh();
	});
	// Guest rooms announce presence apart from the revision: online dots may
	// have changed, the room did not. Read at most once every few seconds.
	stream.addEventListener('presence', (event: MessageEvent<string>) => {
		if (closed || presenceTimer || !/^(0|[1-9]\d*)$/.test(event.data.trim())) return;
		const wait = Math.max(0, lastPresenceRead + PRESENCE_READ_FLOOR_MS - Date.now());
		presenceTimer = setTimeout(() => {
			presenceTimer = undefined;
			lastPresenceRead = Date.now();
			refresh();
		}, wait);
	});
	stream.addEventListener('error', () => {
		if (closed) return;
		announcedRevision = null;
		callbacks.onDisconnect();
		// An ended/expired room closes the SSE stream as well. Check once on loss
		// of the connection; EventSource reconnects and sends a fresh revision.
		refresh();
	});
	return { close, refresh };
}
