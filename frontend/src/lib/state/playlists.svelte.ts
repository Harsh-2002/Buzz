import { ApiError, query, request } from '#lib/api/client.ts';
import type {
	ListResponse,
	PlaylistAddTracksRequest,
	PlaylistAddTracksResponse,
	PlaylistCreateRequest,
	PlaylistDetail,
	PlaylistEntry,
	PlaylistMoveRequest,
	PlaylistSummary,
	PlaylistUpdateRequest,
	Track
} from '#lib/api/types.ts';
import {
	loadCached,
	resetCatalogNavigationCache,
	type CachedLoaded
} from '#lib/cache/catalog.ts';
import { broadcast } from '#lib/state/broadcast.ts';
import { session } from '#lib/state/session.svelte.ts';

const LIST_LIMIT = 60;
const FRESH_MS = 30_000;
const RECENT_LIMIT = 5;
const NOTICE_MS = 6_000;
const DETAIL_MEMO_LIMIT = 20;
const CONTROL = /\p{Cc}/u;

export interface PlaylistNotice {
	id: number;
	message: string;
	actionLabel?: string;
	href?: string;
}

export interface PlaylistPickerRequest {
	tracks: Track[];
}

export interface PlaylistDialogCreate {
	kind: 'create';
	trackIds: string[];
	after: 'navigate' | 'stay';
	trigger?: HTMLElement | null;
}

export interface PlaylistDialogEdit {
	kind: 'edit';
	playlist: PlaylistSummary | PlaylistDetail;
}

export interface PlaylistDialogDelete {
	kind: 'delete';
	playlist: PlaylistSummary | PlaylistDetail;
}

export interface PlaylistDialogSave {
	kind: 'save';
	trackIds: string[];
	sourceTitle?: string;
}

export interface PlaylistDialogMove {
	kind: 'move';
	entryTitle: string;
	currentIndex: number;
	total: number;
	revision: string;
	move: (index: number) => Promise<void>;
}

export type PlaylistDialogRequest =
	| PlaylistDialogCreate
	| PlaylistDialogEdit
	| PlaylistDialogDelete
	| PlaylistDialogSave
	| PlaylistDialogMove;

/**
 * Account snapshot taken before an asynchronous step that will later open a
 * playlist dialog or picker. The step must be abandoned when this account is
 * no longer the signed-in one.
 */
export interface PlaylistGuard {
	readonly accountKey: string;
}

export function capturePlaylistGuard(): PlaylistGuard | null {
	return session.signedIn && session.accountKey
		? { accountKey: session.accountKey }
		: null;
}

export function playlistGuardCurrent(guard: PlaylistGuard | null): boolean {
	return Boolean(guard && session.signedIn && session.accountKey === guard.accountKey);
}

function activeElement(): HTMLElement | null {
	return typeof document !== 'undefined' && document.activeElement instanceof HTMLElement
		? document.activeElement
		: null;
}

function compareName(left: PlaylistSummary, right: PlaylistSummary): number {
	return left.name.localeCompare(right.name, undefined, { sensitivity: 'base' }) ||
		left.id.localeCompare(right.id);
}

function validateName(value: string): string {
	const name = value.trim();
	if ([...name].length < 1 || [...name].length > 100 || CONTROL.test(name)) {
		throw new ApiError(
			400,
			'invalid_request',
			'Give the playlist a name of 1–100 characters.',
			false,
			'name'
		);
	}
	return name;
}

function recentKey(accountKey: string): string {
	return `music.playlistPicker.recent.${accountKey}`;
}

function readRecent(accountKey: string): string[] {
	try {
		const raw = localStorage.getItem(recentKey(accountKey));
		const parsed: unknown = raw ? JSON.parse(raw) : [];
		if (!Array.isArray(parsed)) return [];
		return parsed
			.filter((value): value is string => typeof value === 'string' && /^pl-[0-9a-f]{12}$/.test(value))
			.slice(0, RECENT_LIMIT);
	} catch {
		return [];
	}
}

class PlaylistsStore {
	items = $state<PlaylistSummary[]>([]);
	total = $state(0);
	hasMore = $state(false);
	loading = $state(false);
	error = $state<string | null>(null);
	offline = $state(false);
	syncedAt = $state<string | null>(null);
	recentIds = $state<string[]>([]);
	notice = $state<PlaylistNotice | null>(null);

	private accountKey: string | null = null;
	private fetchedAt = 0;
	private inflight: Promise<void> | null = null;
	private noticeTimer: ReturnType<typeof setTimeout> | null = null;
	private noticeSeq = 0;
	private listSeq = 0;
	private detailMemo = new Map<
		string,
		{ accountKey: string; trackIds: Set<string> }
	>();

	/** Load the sidebar list, reusing a fresh read for 30 seconds. */
	ensureList(force = false): Promise<void> {
		const accountKey = session.accountKey;
		if (!session.signedIn || !accountKey) {
			this.reset();
			return Promise.resolve();
		}
		if (this.accountKey !== accountKey) {
			this.accountKey = accountKey;
			this.items = [];
			this.total = 0;
			this.hasMore = false;
			this.error = null;
			this.offline = false;
			this.syncedAt = null;
			this.fetchedAt = 0;
			this.inflight = null;
			this.listSeq += 1;
			this.detailMemo.clear();
			this.recentIds = readRecent(accountKey);
		}
		if (!force && this.inflight) return this.inflight;
		if (!force && !this.error && this.fetchedAt > 0 && Date.now() - this.fetchedAt < FRESH_MS) {
			return Promise.resolve();
		}
		if (force) {
			// A forced read supersedes an older request. Drop the shared
			// navigation cache's in-flight entry so this read cannot join a
			// response that was started before the mutation it must observe.
			resetCatalogNavigationCache();
		}
		const task = this.loadList(accountKey, ++this.listSeq);
		this.inflight = task;
		void task.finally(() => {
			if (this.inflight === task) this.inflight = null;
		});
		return task;
	}

	private async loadList(accountKey: string, seq: number): Promise<void> {
		this.loading = true;
		this.error = null;
		const current = () =>
			this.listSeq === seq &&
			this.accountKey === accountKey &&
			session.accountKey === accountKey;
		try {
			const path = `/playlists${query({
				sort: 'name',
				order: 'asc',
				limit: LIST_LIMIT,
				art: 0
			})}`;
			const result = await loadCached<ListResponse<PlaylistSummary>>(fetch, path);
			if (!current()) return;
			if (result.state === 'ok') {
				this.items = [...result.value.items].sort(compareName);
				this.total = result.value.total;
				this.hasMore = result.value.hasMore;
				this.offline = result.offline;
				this.syncedAt = result.syncedAt;
				this.fetchedAt = Date.now();
				this.error = null;
			} else if (result.state === 'unauthorized') {
				this.reset();
			} else {
				this.error = result.message;
			}
		} catch (error) {
			if (!current()) return;
			this.error = error instanceof Error ? error.message : "Couldn't load playlists.";
		} finally {
			if (current()) {
				this.loading = false;
			}
		}
	}

	refreshList(): void {
		void this.ensureList(true);
	}

	/** Another tab changed a playlist; drop the read cache and reload. */
	remoteChanged(): void {
		this.fetchedAt = 0;
		this.detailMemo.clear();
		this.refreshList();
	}

	/** The network returned; a list read from before the outage is not fresh. */
	refreshOnReconnect(): void {
		if (!session.signedIn || !session.accountKey) return;
		this.remoteChanged();
	}

	reset(): void {
		if (this.accountKey) {
			try {
				localStorage.removeItem(recentKey(this.accountKey));
			} catch {
				// Recents are a convenience.
			}
		}
		this.accountKey = null;
		this.items = [];
		this.total = 0;
		this.hasMore = false;
		this.loading = false;
		this.error = null;
		this.offline = false;
		this.syncedAt = null;
		this.fetchedAt = 0;
		this.inflight = null;
		this.listSeq += 1;
		this.detailMemo.clear();
		this.recentIds = [];
		if (this.noticeTimer) clearTimeout(this.noticeTimer);
		this.noticeTimer = null;
		this.notice = null;
	}

	/** Read one playlist detail through the shared offline-aware cache. */
	async fetchDetail(
		id: string,
		offset = 0,
		limit = 100
	): Promise<CachedLoaded<PlaylistDetail>> {
		const pageLimit = Math.max(1, Math.min(limit, 100));
		const result = await loadCached<PlaylistDetail>(
			fetch,
			`/playlists/${encodeURIComponent(id)}?limit=${pageLimit}&offset=${Math.max(0, offset)}`
		);
		if (result.state === 'ok') {
			this.patchFromDetail(result.value);
			this.rememberDetail(result.value);
			this.offline = result.offline;
		}
		return result;
	}

	/**
	 * Record a playlist detail that was already read elsewhere (for example by
	 * the detail route) so the picker can hint without one request per row.
	 * Only a complete first page proves membership; a later page proves only a
	 * slice and is ignored.
	 */
	noteDetail(detail: PlaylistDetail): void {
		if (!session.signedIn) return;
		this.rememberDetail(detail);
	}

	/** True only when a current, complete detail read proves every track is present. */
	containsTracks(id: string, trackIds: readonly string[]): boolean {
		if (trackIds.length === 0) return false;
		const memo = this.detailMemo.get(id);
		if (!memo || memo.accountKey !== session.accountKey) return false;
		return trackIds.every((trackId) => memo.trackIds.has(trackId));
	}

	private rememberDetail(detail: PlaylistDetail): void {
		if (detail.offset !== 0 || detail.hasMore) return;
		const accountKey = session.accountKey;
		if (!accountKey) return;
		this.detailMemo.delete(detail.id);
		this.detailMemo.set(detail.id, {
			accountKey,
			trackIds: new Set(detail.tracks.map((entry) => entry.id))
		});
		while (this.detailMemo.size > DETAIL_MEMO_LIMIT) {
			const oldest = this.detailMemo.keys().next();
			if (oldest.done) break;
			this.detailMemo.delete(oldest.value);
		}
	}

	private patchFromDetail(detail: PlaylistDetail): void {
		const index = this.items.findIndex((item) => item.id === detail.id);
		if (index < 0) return;
		const next = [...this.items];
		next[index] = {
			...next[index],
			name: detail.name,
			trackCount: detail.trackCount,
			isPublic: detail.isPublic,
			owner: detail.owner,
			canEdit: detail.canEdit,
			canDelete: detail.canDelete,
			artUrls: detail.artUrls.length > 0 ? detail.artUrls : next[index].artUrls
		};
		this.items = next.sort(compareName);
	}

	private upsert(summary: PlaylistSummary): void {
		const index = this.items.findIndex((item) => item.id === summary.id);
		const previous = index >= 0 ? this.items[index] : null;
		const merged: PlaylistSummary = {
			...summary,
			artUrls: summary.artUrls.length > 0 ? summary.artUrls : (previous?.artUrls ?? [])
		};
		const next = this.items.filter((item) => item.id !== summary.id);
		next.push(merged);
		this.items = next.sort(compareName);
		if (index < 0) this.total += 1;
	}

	private removeSummary(id: string): void {
		const next = this.items.filter((item) => item.id !== id);
		if (next.length !== this.items.length) {
			this.items = next;
			this.total = Math.max(0, this.total - 1);
		}
	}

	private patchCount(id: string, trackCount: number): void {
		const index = this.items.findIndex((item) => item.id === id);
		if (index < 0) return;
		const next = [...this.items];
		next[index] = { ...next[index], trackCount };
		this.items = next;
	}

	private assertWritable(): { accountKey: string; csrf: string } {
		const accountKey = session.accountKey;
		const csrf = session.csrf;
		if (!session.canMutate || !accountKey || !csrf) {
			throw new ApiError(0, 'offline', 'Connect to change.', false);
		}
		return { accountKey, csrf };
	}

	private published(accountKey: string): void {
		if (session.accountKey !== accountKey) return;
		this.detailMemo.clear();
		broadcast({ type: 'playlists', accountKey });
		this.fetchedAt = 0;
		this.refreshList();
	}

	/**
	 * One mutation request with the shared expiration rule: a revoked session
	 * clears local account state and asks the app to sign in instead of
	 * reporting a generic failure. A 403 is a permission result and stays.
	 */
	private async send<T>(
		accountKey: string,
		csrf: string,
		path: string,
		method: 'POST' | 'PUT' | 'DELETE',
		body?: unknown
	): Promise<T> {
		try {
			return await request<T>(path, { method, csrf, body });
		} catch (error) {
			if (
				error instanceof ApiError &&
				(error.status === 401 || error.code === 'session_revoked')
			) {
				session.markSignedOut();
				this.reset();
				throw new ApiError(
					401,
					'session_revoked',
					'Sign in again to change playlists.',
					false
				);
			}
			throw error;
		}
	}

	async create(input: PlaylistCreateRequest): Promise<PlaylistSummary> {
		const { accountKey, csrf } = this.assertWritable();
		const name = validateName(input.name);
		const summary = await this.send<PlaylistSummary>(accountKey, csrf, '/playlists', 'POST', {
			name,
			trackIds: input.trackIds ?? [],
			isPublic: input.isPublic === true
		});
		if (session.accountKey !== accountKey) throw new ApiError(0, 'cancelled', 'Account changed.');
		this.upsert(summary);
		this.published(accountKey);
		return summary;
	}

	async update(id: string, input: PlaylistUpdateRequest): Promise<PlaylistSummary> {
		const { accountKey, csrf } = this.assertWritable();
		const body: PlaylistUpdateRequest = {};
		if (input.name !== undefined) body.name = validateName(input.name);
		if (input.isPublic !== undefined) body.isPublic = input.isPublic;
		if (input.revision) body.revision = input.revision;
		if (body.name === undefined && body.isPublic === undefined) {
			throw new ApiError(400, 'invalid_request', 'Change the name or visibility.');
		}
		const summary = await this.send<PlaylistSummary>(
			accountKey,
			csrf,
			`/playlists/${encodeURIComponent(id)}`,
			'PUT',
			body
		);
		if (session.accountKey !== accountKey) throw new ApiError(0, 'cancelled', 'Account changed.');
		this.upsert(summary);
		this.published(accountKey);
		return summary;
	}

	async remove(id: string, revision?: string): Promise<void> {
		const { accountKey, csrf } = this.assertWritable();
		await this.send<void>(
			accountKey,
			csrf,
			`/playlists/${encodeURIComponent(id)}${query({ revision })}`,
			'DELETE'
		);
		if (session.accountKey !== accountKey) return;
		this.removeSummary(id);
		this.published(accountKey);
	}

	async addTracks(
		id: string,
		trackIds: string[],
		options: { position?: number; revision?: string } = {}
	): Promise<PlaylistAddTracksResponse> {
		const { accountKey, csrf } = this.assertWritable();
		if (trackIds.length < 1 || trackIds.length > 100) {
			throw new ApiError(400, 'invalid_request', 'Choose 1–100 songs.');
		}
		const body: PlaylistAddTracksRequest = { trackIds };
		if (options.position !== undefined) body.position = options.position;
		if (options.revision) body.revision = options.revision;
		const result = await this.send<PlaylistAddTracksResponse>(
			accountKey,
			csrf,
			`/playlists/${encodeURIComponent(id)}/tracks`,
			'POST',
			body
		);
		if (session.accountKey !== accountKey) throw new ApiError(0, 'cancelled', 'Account changed.');
		this.patchCount(id, result.trackCount);
		this.published(accountKey);
		return result;
	}

	async removeEntry(id: string, entryId: string, revision?: string): Promise<void> {
		const { accountKey, csrf } = this.assertWritable();
		await this.send<void>(
			accountKey,
			csrf,
			`/playlists/${encodeURIComponent(id)}/tracks/${encodeURIComponent(entryId)}${query({
				revision
			})}`,
			'DELETE'
		);
		if (session.accountKey !== accountKey) return;
		this.published(accountKey);
	}

	async moveEntry(
		id: string,
		entryId: string,
		index: number,
		revision?: string
	): Promise<void> {
		const { accountKey, csrf } = this.assertWritable();
		const body: PlaylistMoveRequest = { index };
		if (revision) body.revision = revision;
		await this.send<void>(
			accountKey,
			csrf,
			`/playlists/${encodeURIComponent(id)}/tracks/${encodeURIComponent(entryId)}/position`,
			'PUT',
			body
		);
		if (session.accountKey !== accountKey) return;
		this.published(accountKey);
	}

	markRecent(id: string): void {
		const accountKey = session.accountKey;
		if (!accountKey) return;
		const next = [id, ...this.recentIds.filter((value) => value !== id)].slice(0, RECENT_LIMIT);
		this.recentIds = next;
		try {
			localStorage.setItem(recentKey(accountKey), JSON.stringify(next));
		} catch {
			// Recents are a convenience.
		}
	}

	notify(message: string, action?: { label: string; href: string }): void {
		if (this.noticeTimer) clearTimeout(this.noticeTimer);
		this.noticeSeq += 1;
		this.notice = {
			id: this.noticeSeq,
			message,
			actionLabel: action?.label,
			href: action?.href
		};
		this.noticeTimer = setTimeout(() => {
			this.notice = null;
			this.noticeTimer = null;
		}, NOTICE_MS);
	}

	dismissNotice(): void {
		if (this.noticeTimer) clearTimeout(this.noticeTimer);
		this.noticeTimer = null;
		this.notice = null;
	}
}

export const playlists = new PlaylistsStore();

/**
 * Small shell hook: the app came back online, so a list read from before the
 * outage must not stay fresh for its 30 s window.
 */
export function refreshPlaylistsOnReconnect(): void {
	playlists.refreshOnReconnect();
}

class PlaylistPickerStore {
	request = $state.raw<PlaylistPickerRequest | null>(null);
	trigger: HTMLElement | null = null;

	open(tracks: Track[]): void {
		if (!session.canMutate) {
			playlists.notify('Connect to change playlists.');
			return;
		}
		if (this.request) return;
		this.trigger = activeElement();
		this.request = { tracks };
	}

	close(restoreFocus = true): void {
		if (!this.request) return;
		this.request = null;
		const trigger = this.trigger;
		this.trigger = null;
		if (restoreFocus) {
			queueMicrotask(() => trigger?.focus({ preventScroll: true }));
		}
	}
}

export const playlistPicker = new PlaylistPickerStore();

class PlaylistDialogStore {
	request = $state.raw<PlaylistDialogRequest | null>(null);
	trigger: HTMLElement | null = null;

	/**
	 * Take an account snapshot before an asynchronous step. Use
	 * `current()` after every await before opening a dialog; a changed or
	 * signed-out account must abandon the late open.
	 */
	guard(): PlaylistGuard | null {
		return capturePlaylistGuard();
	}

	current(guard: PlaylistGuard | null): boolean {
		return playlistGuardCurrent(guard);
	}

	private open(request: PlaylistDialogRequest, trigger?: HTMLElement | null): void {
		if (!session.signedIn || this.request) return;
		this.trigger = trigger ?? activeElement();
		this.request = request;
	}

	openCreate(
		options: { trackIds?: string[]; after?: 'navigate' | 'stay'; trigger?: HTMLElement | null } = {}
	): void {
		this.open(
			{
				kind: 'create',
				trackIds: options.trackIds ?? [],
				after: options.after ?? 'navigate'
			},
			options.trigger
		);
	}

	openEdit(playlist: PlaylistSummary | PlaylistDetail): void {
		this.open({ kind: 'edit', playlist });
	}

	openDelete(playlist: PlaylistSummary | PlaylistDetail): void {
		this.open({ kind: 'delete', playlist });
	}

	openSaveQueue(trackIds: string[], sourceTitle?: string): void {
		this.open({ kind: 'save', trackIds, sourceTitle });
	}

	openMove(options: {
		entryTitle: string;
		currentIndex: number;
		total: number;
		revision: string;
		move: (index: number) => Promise<void>;
	}): void {
		this.open({ kind: 'move', ...options });
	}

	close(restoreFocus = true): void {
		if (!this.request) return;
		this.request = null;
		const trigger = this.trigger;
		this.trigger = null;
		if (restoreFocus) {
			queueMicrotask(() => trigger?.focus({ preventScroll: true }));
		}
	}
}

export const playlistDialogs = new PlaylistDialogStore();

/**
 * Jellyfin filters playlist entries by the caller's visibility before
 * returning them, and positional writes are only safe when the returned
 * entries are the whole playlist. A count mismatch or an entry this app cannot
 * render therefore turns reordering off instead of risking a 409.
 */
export function playlistReorderReason(
	detail: Pick<PlaylistDetail, 'trackCount' | 'total' | 'unavailableCount'>
): string | null {
	if (detail.trackCount !== detail.total) {
		return 'Some songs in this playlist are hidden from you, so reordering is off.';
	}
	if (detail.unavailableCount > 0) {
		return "Some songs in this playlist aren't available to this account, so reordering is off.";
	}
	return null;
}

/** Menu reorder helpers shared by the sidebar and the playlist page. */
export function moveEntry(list: PlaylistEntry[], entryId: string, index: number): PlaylistEntry[] {
	const source = list.findIndex((entry) => entry.entryId === entryId);
	if (source < 0) return list;
	const target = Math.max(0, Math.min(index, list.length - 1));
	if (target === source) return list;
	const next = [...list];
	const [entry] = next.splice(source, 1);
	next.splice(target, 0, entry);
	return next.map((item, position) => ({ ...item, position }));
}
