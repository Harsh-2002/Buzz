import { ApiError, request } from '#lib/api/client.ts';
import type {
	AlbumSummary,
	FavoriteAlbumResponse,
	FavoriteTrackResponse,
	Track
} from '#lib/api/types.ts';
import { resetCatalogNavigationCache } from '#lib/cache/catalog.ts';
import { broadcast } from '#lib/state/broadcast.ts';
import { session } from '#lib/state/session.svelte.ts';

type Queued = { kind: 'track' | 'album'; next: boolean };

const OUTBOX_PREFIX = 'music.likes-outbox.';
const KNOWN_PREFIX = 'music.liked-known.';
const KNOWN_MAX = 1000;

function readKnown(accountKey: string): Record<string, boolean> {
	try {
		const raw = localStorage.getItem(KNOWN_PREFIX + accountKey);
		const value = raw ? (JSON.parse(raw) as Record<string, unknown>) : {};
		const clean: Record<string, boolean> = {};
		for (const [id, liked] of Object.entries(value)) if (typeof liked === 'boolean') clean[id] = liked;
		return clean;
	} catch {
		return {};
	}
}

function readOutbox(accountKey: string): Record<string, Queued> {
	try {
		const raw = localStorage.getItem(OUTBOX_PREFIX + accountKey);
		const value = raw ? (JSON.parse(raw) as Record<string, Queued>) : {};
		const clean: Record<string, Queued> = {};
		for (const [id, entry] of Object.entries(value)) {
			if (
				entry &&
				(entry.kind === 'track' || entry.kind === 'album') &&
				typeof entry.next === 'boolean'
			) {
				clean[id] = entry;
			}
		}
		return clean;
	} catch {
		return {};
	}
}

function saveOutbox(accountKey: string, outbox: Record<string, Queued>): void {
	try {
		if (Object.keys(outbox).length === 0) localStorage.removeItem(OUTBOX_PREFIX + accountKey);
		else localStorage.setItem(OUTBOX_PREFIX + accountKey, JSON.stringify(outbox));
	} catch {
		// Storage is blocked: the change still shows, but cannot outlive this tab.
	}
}

class FavoritesStore {
	/**
	 * Likes made while offline, kept on this device (per account) and sent when
	 * the connection returns. The heart shows the new state at once; the last
	 * choice for a song wins, and a song is never sent twice.
	 */
	outbox = $state<Record<string, Queued>>({});
	private outboxAccount: string | null = null;
	/**
	 * The last liked state this device saw for songs it plays from downloads,
	 * so their heart is right with no connection (a downloaded song carries no
	 * server read). Per account; the newest 1000 are kept.
	 */
	private known: Record<string, boolean> = {};
	private flushing = false;
	trackOverrides = $state<Record<string, boolean>>({});
	albumOverrides = $state<Record<string, boolean>>({});
	pending = $state<Record<string, boolean>>({});
	/** Bumped when the set of liked songs may have changed, here or in another tab. */
	likedRevision = $state(0);
	private failedId = $state<string | null>(null);

	effectiveTrack(track: Pick<Track, 'id' | 'favorite'>): boolean {
		return this.trackOverrides[track.id] ?? track.favorite;
	}

	effectiveAlbum(album: Pick<AlbumSummary, 'id' | 'favorite'>): boolean {
		return this.albumOverrides[album.id] ?? album.favorite;
	}

	isPending(id: string): boolean {
		return this.pending[id] === true;
	}

	remember(trackId: string, liked: boolean): void {
		const { accountKey } = session;
		if (!accountKey) return;
		if (this.outboxAccount !== accountKey) this.adopt(accountKey);
		if (this.known[trackId] === liked) return;
		const next = { ...this.known };
		delete next[trackId];
		next[trackId] = liked;
		const ids = Object.keys(next);
		for (const id of ids.slice(0, Math.max(0, ids.length - KNOWN_MAX))) delete next[id];
		this.known = next;
		try {
			localStorage.setItem(KNOWN_PREFIX + accountKey, JSON.stringify(next));
		} catch {
			// Storage is blocked: the state still holds for this tab.
		}
	}

	/** The last liked state seen for a song, or false when never seen. */
	knownLiked(trackId: string): boolean {
		return this.known[trackId] === true;
	}

	/** True when this like is saved on the device and waits for a connection. */
	isQueued(id: string): boolean {
		return this.outbox[id] !== undefined;
	}

	/** Loads this account's waiting likes (once per account) and shows them. */
	adopt(accountKey: string | null): void {
		if (this.outboxAccount === accountKey) return;
		this.outboxAccount = accountKey;
		this.outbox = accountKey ? readOutbox(accountKey) : {};
		this.known = accountKey ? readKnown(accountKey) : {};
		const tracks = { ...this.trackOverrides };
		const albums = { ...this.albumOverrides };
		for (const [id, entry] of Object.entries(this.outbox)) {
			if (entry.kind === 'track') tracks[id] = entry.next;
			else albums[id] = entry.next;
		}
		this.trackOverrides = tracks;
		this.albumOverrides = albums;
	}

	private queue(accountKey: string, kind: 'track' | 'album', id: string, next: boolean): boolean {
		if (this.outboxAccount !== accountKey) this.adopt(accountKey);
		this.outbox = { ...this.outbox, [id]: { kind, next } };
		saveOutbox(accountKey, this.outbox);
		if (kind === 'track') {
			this.trackOverrides = { ...this.trackOverrides, [id]: next };
			this.remember(id, next);
			this.likedRevision += 1;
		} else {
			this.albumOverrides = { ...this.albumOverrides, [id]: next };
		}
		return true;
	}

	private unqueue(accountKey: string, id: string): void {
		if (this.outbox[id] === undefined) return;
		const next = { ...this.outbox };
		delete next[id];
		this.outbox = next;
		saveOutbox(accountKey, next);
	}

	/** Sends the waiting likes, oldest first, once a write is possible. */
	async flush(): Promise<void> {
		const { accountKey } = session;
		if (this.flushing || !accountKey || !session.canMutate) return;
		if (this.outboxAccount !== accountKey) this.adopt(accountKey);
		this.flushing = true;
		try {
			for (const [id, entry] of Object.entries(this.outbox)) {
				if (session.accountKey !== accountKey || !session.canMutate) break;
				// The entry stays saved until the server confirms it (closing the app
				// mid-send loses nothing). A refusal that is not about the
				// connection drops it in the write, so it is never retried forever.
				if (entry.kind === 'track') await this.writeTrack(id, entry.next);
				else await this.writeAlbum(id, entry.next);
			}
		} finally {
			this.flushing = false;
		}
	}

	/**
	 * True when this session has written (or received from another tab) an
	 * unlike for the track. Liked Songs drops exactly these rows live; the
	 * server list still governs membership for everything else, so a stale
	 * `favorite` flag in cached page data cannot empty the list.
	 */
	likedRemoved(trackId: string): boolean {
		return this.trackOverrides[trackId] === false;
	}

	failureFor(id: string): string | null {
		return this.failedId === id ? 'Like couldn’t be updated. Try again.' : null;
	}

	async setTrack(track: Pick<Track, 'id' | 'favorite'>): Promise<boolean> {
		const next = !this.effectiveTrack(track);
		return this.writeTrack(track.id, next);
	}

	async writeTrack(trackId: string, next: boolean): Promise<boolean> {
		const { accountKey, csrf } = session;
		if (!accountKey || !session.signedIn) return false;
		if (!session.canMutate || !csrf) return this.queue(accountKey, 'track', trackId, next);
		const stillCurrent = () => session.accountKey === accountKey && session.csrf === csrf;
		if (this.pending[trackId]) return false;
		this.failedId = null;
		const previous = this.trackOverrides[trackId];
		this.trackOverrides = { ...this.trackOverrides, [trackId]: next };
		this.pending = { ...this.pending, [trackId]: true };
		try {
			const result = await request<FavoriteTrackResponse>(
				`/tracks/${encodeURIComponent(trackId)}/favorite`,
				{ method: next ? 'PUT' : 'DELETE', csrf }
			);
			if (!stillCurrent()) return false;
			this.trackOverrides = {
				...this.trackOverrides,
				[trackId]: result.favorite
			};
			this.unqueue(accountKey, trackId);
			this.remember(trackId, result.favorite);
			broadcast({ type: 'favorite-track', accountKey, trackId, favorite: result.favorite });
			// The override above already patched every visible heart in place.
			// Reconcile quietly: drop only the in-memory navigation reuse so the
			// next visit reads fresh server state. Never wipe the offline cache
			// or invalidate the current page — that refetched the whole route
			// and flashed every cover on it for one heart.
			resetCatalogNavigationCache();
			if (stillCurrent()) this.likedRevision += 1;
			return true;
		} catch (error) {
			if (!stillCurrent()) return false;
			// The connection dropped under the write: keep the choice and send it
			// when the connection returns.
			if (error instanceof ApiError && error.status === 0) {
				return this.queue(accountKey, 'track', trackId, next);
			}
			if (!(error instanceof ApiError && error.status === 401)) this.unqueue(accountKey, trackId);
			if (previous === undefined) {
				const nextOverrides = { ...this.trackOverrides };
				delete nextOverrides[trackId];
				this.trackOverrides = nextOverrides;
			} else {
				this.trackOverrides = { ...this.trackOverrides, [trackId]: previous };
			}
			if (error instanceof ApiError && error.status === 401) {
				session.markSignedOut();
			} else this.failedId = trackId;
			return false;
		} finally {
			if (session.accountKey === accountKey && (session.csrf === csrf || !session.csrf)) {
				const pending = { ...this.pending };
				delete pending[trackId];
				this.pending = pending;
			}
		}
	}

	async setAlbum(album: Pick<AlbumSummary, 'id' | 'favorite'>): Promise<boolean> {
		return this.writeAlbum(album.id, !this.effectiveAlbum(album));
	}

	async writeAlbum(albumId: string, next: boolean): Promise<boolean> {
		const { accountKey, csrf } = session;
		if (!accountKey || !session.signedIn) return false;
		if (!session.canMutate || !csrf) return this.queue(accountKey, 'album', albumId, next);
		const stillCurrent = () => session.accountKey === accountKey && session.csrf === csrf;
		if (this.pending[albumId]) return false;
		this.failedId = null;
		const previous = this.albumOverrides[albumId];
		this.albumOverrides = { ...this.albumOverrides, [albumId]: next };
		this.pending = { ...this.pending, [albumId]: true };
		try {
			const result = await request<FavoriteAlbumResponse>(
				`/albums/${encodeURIComponent(albumId)}/favorite`,
				{ method: next ? 'PUT' : 'DELETE', csrf }
			);
			if (!stillCurrent()) return false;
			this.albumOverrides = {
				...this.albumOverrides,
				[albumId]: result.favorite
			};
			this.unqueue(accountKey, albumId);
			broadcast({ type: 'favorite-album', accountKey, albumId, favorite: result.favorite });
			// Same quiet reconcile as tracks: the override patches every
			// visible heart; only the next navigation must re-read.
			resetCatalogNavigationCache();
			return true;
		} catch (error) {
			if (!stillCurrent()) return false;
			// The connection dropped under the write: keep the choice and send it
			// when the connection returns.
			if (error instanceof ApiError && error.status === 0) {
				return this.queue(accountKey, 'album', albumId, next);
			}
			if (!(error instanceof ApiError && error.status === 401)) this.unqueue(accountKey, albumId);
			if (previous === undefined) {
				const nextOverrides = { ...this.albumOverrides };
				delete nextOverrides[albumId];
				this.albumOverrides = nextOverrides;
			} else {
				this.albumOverrides = { ...this.albumOverrides, [albumId]: previous };
			}
			if (error instanceof ApiError && error.status === 401) {
				session.markSignedOut();
			} else this.failedId = albumId;
			return false;
		} finally {
			if (session.accountKey === accountKey && (session.csrf === csrf || !session.csrf)) {
				const pending = { ...this.pending };
				delete pending[albumId];
				this.pending = pending;
			}
		}
	}

	applyRemoteTrack(trackId: string, favorite: boolean): void {
		// Another tab's like patches this tab's hearts in place through the
		// same override; the page itself is not reloaded.
		this.trackOverrides = { ...this.trackOverrides, [trackId]: favorite };
		this.remember(trackId, favorite);
		resetCatalogNavigationCache();
		this.likedRevision += 1;
	}

	applyRemoteAlbum(albumId: string, favorite: boolean): void {
		this.albumOverrides = { ...this.albumOverrides, [albumId]: favorite };
		resetCatalogNavigationCache();
	}

	reset(): void {
		this.outbox = {};
		this.known = {};
		this.outboxAccount = null;
		this.trackOverrides = {};
		this.albumOverrides = {};
		this.pending = {};
		this.failedId = null;
	}
}

export const favorites = new FavoritesStore();
