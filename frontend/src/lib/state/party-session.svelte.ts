import { ApiError, request } from '#lib/api/client.ts';
import {
	adoptRadioPlayback,
	radio,
	releaseRadioToStation,
	retainRadio,
	stopRadioPlayback,
	stopStationPlayback,
	toggleRadioPlayback
} from '#lib/radio/index.ts';
import {
	attachPartyAudio,
	PartyAudioUnavailableError,
	type PartyAudioController,
	type PartyAudioEnd,
	type PartyAudioState
} from '#lib/party/audio.ts';
import {
	isPublicRoom,
	partyPath,
	resolveGuestLink,
	roomPosition,
	watchPartyRoom,
	type PartyAudioStream,
	type PartyBatchRequest,
	type PartyCapabilities,
	type PartyCreateOptions,
	type PartyEntry,
	type PartyGuestLinkResult,
	type PartyJoinedList,
	type PartyJoinedPerson,
	type PartySource,
	type PartySnapshot,
	type PartyVisibility
} from '#lib/state/party.ts';
import { anchorKey, shouldAcceptSnapshot } from '#lib/state/party-snapshot.ts';
import { network } from '#lib/state/network.svelte.ts';
import {
	detectAudioFormats,
	player,
	trackArtUrl,
	type PersonalHandoff,
	type PlayerAudioLease,
	type QueueItem,
	type PlayContext
} from '#lib/state/player.svelte.ts';
import { setPartyPlaybackBridge } from '#lib/state/party-bridge.ts';
import { shuffleUpcoming } from '#lib/state/queue-order.ts';
import { session } from '#lib/state/session.svelte.ts';

function partyEntryItem(entry: PartyEntry): QueueItem {
	const track = entry.track;
	return {
		entryId: entry.id,
		id: track?.id ?? entry.id,
		title: track?.title ?? 'Unavailable song',
		subtitle: track
			? [track.artist?.name, track.album?.title].filter(Boolean).join(' · ') || 'Song'
			: 'Not available to your library',
		artUrl: track ? trackArtUrl(track.album?.id ?? null, track.id) : null,
		durationMs: track?.durationMs ?? entry.track?.durationMs ?? 0,
		artistId: track?.artist?.id ?? null,
		albumId: track?.album?.id ?? null,
		track,
		source: 'queue',
		unavailable: !track
	};
}

export type PartyPhase = 'idle' | 'opening' | 'joining' | 'joined' | 'ended' | 'unavailable';

type WriteOptions = {
	/** Use an older anchor revision, e.g. the one an ended track was reported on. */
	revision?: number;
	requireLive?: boolean;
	/** A conflict just refreshes quietly instead of raising an error line. */
	quiet?: boolean;
};

type WriteResult<T = PartySnapshot> = { ok: true; room: T | null } | { ok: false };

/** The one-time guest link a host can copy. Held in memory only. */
export interface HostGuestLink {
	url: string;
	expiresAt: string;
	/** A warning about the link's address, or ''. */
	note: string;
}

// The host sees a new link at least this long even if the browser's clock
// disagrees with the server's about when it expires.
const MIN_LINK_SHOWN_MS = 60_000;
const MAX_TIMER_MS = 2_147_000_000;

/** A listener's end-of-entry hint the server has not acknowledged yet. */
interface PendingEnded {
	roomId: string;
	entryId: string;
	token: number;
	anchor: string;
}

function messageFor(error: unknown): string {
	return error instanceof ApiError ? error.message : 'Could not reach the party. Try again.';
}

function retryableFor(error: unknown): boolean {
	return !(error instanceof ApiError) || error.status === 0 || error.status >= 500;
}

/**
 * The room lives outside the /party route so one snapshot, one event stream,
 * and one audio lease survive navigation. The personal player stays untouched
 * apart from its public lease handoff.
 */
class PartySessionStore {
	room = $state.raw<PartySnapshot | null>(null);
	phase = $state<PartyPhase>('idle');
	live = $state(false);
	busy = $state(false);
	notice = $state('');
	error = $state('');
	retryable = $state(false);
	lastStatus = $state<number | null>(null);
	/** The host's invite secret. Never persisted; rotation replaces it. */
	invite = $state('');
	/** The host's guest link, shown once. Never persisted, never in a snapshot. */
	guestLink = $state.raw<HostGuestLink | null>(null);
	capabilities = $state.raw<PartyCapabilities | null>(null);
	/** The host's joined list; refreshed while the host views the room. */
	joined = $state.raw<PartyJoinedPerson[] | null>(null);
	audioState = $state<PartyAudioState>('idle');
	listening = $state(false);
	leased = $state(false);
	clock = $state(0);

	targetId: string | null = null;
	private account: string | null = null;
	private guestLinkTimer: ReturnType<typeof setTimeout> | undefined;
	private watcher: ReturnType<typeof watchPartyRoom> | undefined;
	private controller: PartyAudioController | null = null;
	private lease: PlayerAudioLease | null = null;
	private readonly radioOwner = Symbol('party');
	private releaseRadio: (() => void) | null = null;
	private radioRequested = $state(false);
	private openRequest: AbortController | undefined;
	private writeRequest: AbortController | undefined;
	private watchGeneration = 0;
	private playbackAt = 0;
	private snapshotAt = 0;
	private snapshotFresh = false;
	private clockTimer: ReturnType<typeof setInterval> | undefined;
	private pendingEnded: PendingEnded | null = null;
	private endedToken = 0;
	private endedAttempt = 0;
	private endedTimer: ReturnType<typeof setTimeout> | undefined;
	private endedInFlight = false;
	private endedSentAnchor: string | null = null;
	private mappedRoom: PartySnapshot | null = null;
	private mappedItems: QueueItem[] = [];
	private restoringFor: string | null = null;

	get active(): boolean {
		return this.room !== null;
	}

	get canWrite(): boolean {
		return Boolean(
			this.room && session.canMutate && network.online && !session.offline && this.live && !this.busy
		);
	}

	get radioListening(): boolean {
		return this.radioRequested && radio.player.audioElement !== null;
	}
	/** The listener's own playback problem, never a room-wide failure. */
	get audioProblem(): string | null {
		switch (this.audioState) {
			case 'unavailable':
				return 'This song can’t play on this device.';
			case 'error':
				return 'Audio stopped. Press play to retry.';
			case 'blocked':
				return 'Tap to listen.';
			case 'missing':
				return 'This song is no longer in the queue.';
			default:
				return null;
		}
	}

	get currentIndex(): number {
		return this.room?.entries.findIndex((entry) => entry.id === this.room?.playback.entryId) ?? -1;
	}

	get currentEntry() {
		const room = this.room;
		return room && this.currentIndex >= 0 ? room.entries[this.currentIndex] : null;
	}

	get currentTrack() {
		return this.currentEntry?.track ?? null;
	}

	get nextEntry() {
		const room = this.room;
		if (!room || this.currentIndex < 0) return null;
		return room.entries.slice(this.currentIndex + 1).find((entry) => entry.track) ?? null;
	}

	get previousEntry() {
		const room = this.room;
		if (!room || this.currentIndex <= 0) return null;
		return room.entries.slice(0, this.currentIndex).reverse().find((entry) => entry.track) ?? null;
	}

	get positionMs(): number {
		const room = this.room;
		if (!room) return 0;
		const elapsed = Math.max(0, this.clock - this.playbackAt);
		return roomPosition(room.playback, elapsed, this.currentTrack?.durationMs);
	}

	get canAdd(): boolean {
		return Boolean(this.room && (this.room.host || this.room.settings.membersCanAdd));
	}

	get canControl(): boolean {
		return Boolean(this.room && (this.room.host || this.room.settings.membersCanControl));
	}

	get canReplaceQueue(): boolean {
		const room = this.room;
		if (!room) return false;
		if (room.host) return true;
		return room.source !== 'radio' && room.settings.membersCanControl && room.settings.membersCanAdd;
	}

	get queueItems(): QueueItem[] {
		const room = this.room;
		if (!room) return [];
		if (this.mappedRoom !== room) {
			this.mappedRoom = room;
			this.mappedItems = room.entries.map(partyEntryItem);
		}
		return this.mappedItems;
	}

	get currentItem(): QueueItem | null {
		const at = this.currentIndex;
		return at >= 0 ? (this.queueItems[at] ?? null) : null;
	}

	get upNextItems(): QueueItem[] {
		const room = this.room;
		if (!room) return [];
		const at = this.currentIndex;
		return at >= 0 ? this.queueItems.slice(at + 1) : this.queueItems;
	}

	get previousItem(): QueueItem | null {
		const at = this.currentIndex;
		return at > 0 ? (this.queueItems[at - 1] ?? null) : null;
	}

	get playContext(): PlayContext | null {
		const room = this.room;
		if (!room) return null;
		if (room.context) return room.context;
		if (room.source === 'radio') {
			return { kind: 'queue', title: 'Live Radio', href: '/radio' };
		}
		return {
			kind: 'queue',
			title: room.name ? `Party · ${room.name}` : 'Party',
			href: '/party'
		};
	}

	get durationMs(): number {
		return this.currentItem?.durationMs ?? this.currentTrack?.durationMs ?? 0;
	}

	get playing(): boolean {
		return Boolean(this.room?.source === 'queue' && this.room.playback.playing);
	}

	isTrackQueued(trackId: string): boolean {
		const room = this.room;
		if (!room) return false;
		const at = Math.max(0, this.currentIndex);
		return room.entries.slice(at).some((entry) => entry.track?.id === trackId);
	}

	get me() {
		const room = this.room;
		return room ? (room.members.find((member) => member.id === room.you) ?? null) : null;
	}

	get spotsLeft(): number {
		const room = this.room;
		return room ? Math.max(0, room.limits.members - room.members.length) : 0;
	}

	get queueFull(): boolean {
		return Boolean(this.room && this.room.entries.length >= this.room.limits.entries);
	}

	async open(id: string): Promise<boolean> {
		this.targetId = id;
		if (this.room?.id === id && this.phase === 'joined') return true;
		this.clearSession();
		this.phase = 'opening';
		const requestController = new AbortController();
		this.openRequest?.abort();
		this.openRequest = requestController;
		try {
			const snapshot = await request<PartySnapshot>(partyPath(id), {
				signal: requestController.signal
			});
			if (requestController.signal.aborted) return false;
			if (snapshot.source === 'radio') this.stopPersonalOutput();
			this.accept(snapshot, true, performance.now());
			this.watch();
			return true;
		} catch (cause) {
			if (requestController.signal.aborted) return false;
			this.failToOpen(cause);
			return false;
		} finally {
			if (this.openRequest === requestController) this.openRequest = undefined;
		}
	}

	async join(id: string, invite: string): Promise<boolean> {
		this.targetId = id;
		if (this.room?.id === id && this.phase === 'joined') return true;
		this.clearSession();
		this.phase = 'joining';
		const requestController = new AbortController();
		this.openRequest?.abort();
		this.openRequest = requestController;
		try {
			const snapshot = await request<PartySnapshot>(`${partyPath(id)}/join`, {
				method: 'POST',
				body: { invite },
				csrf: session.csrf,
				signal: requestController.signal
			});
			if (requestController.signal.aborted) return false;
			this.accept(snapshot, true, performance.now(), { keepPersonal: true });
			this.watch();
			return true;
		} catch (cause) {
			if (requestController.signal.aborted) return false;
			this.phase = 'idle';
			this.error = messageFor(cause);
			this.retryable = false;
			this.lastStatus = cause instanceof ApiError ? cause.status : null;
			if (cause instanceof ApiError && cause.status === 401) void session.refresh(true);
			return false;
		} finally {
			if (this.openRequest === requestController) this.openRequest = undefined;
		}
	}

	/** Link lifetimes and caps. Public rooms are always available (per-room choice). */
	async loadCapabilities(): Promise<void> {
		try {
			this.capabilities = await request<PartyCapabilities>('/party/capabilities');
		} catch {
			// Without it the panel falls back to the server's fixed defaults.
			this.capabilities = null;
		}
	}

	async create(options: PartyCreateOptions): Promise<PartySnapshot | null> {
		const { name, visibility } = options;
		this.clearSession();
		this.phase = 'opening';
		const requestController = new AbortController();
		this.openRequest?.abort();
		this.openRequest = requestController;
		try {
			const body: Record<string, unknown> = name.trim() ? { name: name.trim() } : {};
			body.visibility = visibility;
			if (visibility === 'public') {
				body.guestLinkMinutes = options.guestLinkMinutes ?? 120;
				body.guestAcknowledgement = true;
			}
			if (options.source) body.source = options.source;
			if (options.queue) body.queue = options.queue;
			const result = await request<
				{ room: PartySnapshot; invite: string } & Partial<PartyGuestLinkResult>
			>('/party/rooms', {
				method: 'POST',
				body,
				csrf: session.csrf,
				signal: requestController.signal
			});
			if (requestController.signal.aborted) return null;
			// The create contract does not require accepting a name; apply the
			// requested one through settings when the server used its default.
			let snapshot = result.room;
			const wanted = name.trim();
			if (wanted && snapshot.name !== wanted) {
				try {
					snapshot = await request<PartySnapshot>(`${partyPath(snapshot.id)}/settings`, {
						method: 'PUT',
						body: { name: wanted, revision: snapshot.revision },
						csrf: session.csrf,
						signal: requestController.signal
					});
				} catch {
					// Keep the server's name; the host can rename it in Room settings.
				}
			}
			if (requestController.signal.aborted) return null;
			this.targetId = snapshot.id;
			this.accept(snapshot, true, performance.now(), { keepPersonal: true });
			this.invite = result.invite;
			if (result.guestUrl && result.guestExpiresAt) {
				this.holdGuestLink(result.guestUrl, result.guestExpiresAt);
			}
			this.watch();
			return snapshot;
		} catch (cause) {
			if (requestController.signal.aborted) return null;
			this.phase = 'idle';
			this.error = messageFor(cause);
			this.lastStatus = cause instanceof ApiError ? cause.status : null;
			if (cause instanceof ApiError && cause.status === 401) void session.refresh(true);
			return null;
		} finally {
			if (this.openRequest === requestController) this.openRequest = undefined;
		}
	}

	accept(
		snapshot: PartySnapshot,
		fresh = true,
		receivedAt = performance.now(),
		options: { keepPersonal?: boolean } = {}
	): void {
		if (this.room && this.room.id !== snapshot.id) return;
		if (!shouldAcceptSnapshot(this.room?.revision ?? null, snapshot.revision)) return;
		// A secret only belongs to the host tenure that minted it. Losing the
		// seat (or the room) must never leave an old invite on offer.
		if (!snapshot.host) {
			this.invite = '';
			this.setGuestLink(null);
			this.joined = null;
		}
		if (!isPublicRoom(snapshot)) {
			this.setGuestLink(null);
		}
		const wasRadio = this.room?.source === 'radio';
		this.room = snapshot;
		this.rememberRoom(snapshot.id);
		this.phase = 'joined';
		this.live = fresh;
		this.playbackAt = receivedAt;
		this.clock = performance.now();
		this.snapshotAt = receivedAt;
		this.snapshotFresh = fresh;
		this.syncClock();
		if (snapshot.source === 'radio') {
			if (!wasRadio) this.stopListening();
			this.clearEnded();
			if (snapshot.radioListeningAllowed) this.releaseRadio ??= retainRadio();
			else this.releasePartyRadio();
		} else {
			if (wasRadio) this.releasePartyRadio();
			if (!this.leased && !options.keepPersonal) {
				// Entering a shared queue must not leave a hidden personal
				// stream (or radio) playing under the Party player bar. This
				// device listens only after its own Listen/Play gesture.
				this.stopPersonalOutput();
			}
			this.controller?.update(snapshot, { receivedAt, live: fresh });
		}
		// Fresh state is the best moment to retry an unacknowledged end hint.
		void this.flushEndedHint();
	}

	reconnect(): void {
		if (!this.room || !network.online || session.offline) return;
		this.error = '';
		this.watch();
		this.watcher?.refresh();
		void this.flushEndedHint();
	}

	async updatePlayback(
		entryId: string | null,
		playing: boolean,
		positionMs: number,
		options: { ended?: boolean } = {}
	): Promise<void> {
		if (this.room?.source === 'radio') return;
		if (!this.canControl) {
			this.notice = 'Only the host controls playback.';
			return;
		}
		const body: Record<string, unknown> = { entryId, playing, positionMs };
		if (options.ended) body.ended = true;
		const result = await this.send('/playback', 'PUT', body);
		if (result.ok && result.room) this.acceptFromWrite(result.room);
	}

	/**
	 * The play/pause gesture from any player surface. It starts this device's
	 * room listener where needed, toggles the shared anchor when the caller
	 * may control it, and otherwise only pauses or resumes local listening.
	 * A Live Radio room has no shared playhead: the button controls the local
	 * radio stream.
	 */
	toggleForListener(): void {
		const room = this.room;
		if (!room) return;
		if (room.source === 'radio') {
			if (!this.radioListening) {
				this.listen();
				return;
			}
			if (radio.player.playing) radio.player.pause();
			else radio.player.toggle();
			return;
		}
		if (!this.leased) {
			this.listen();
			if (this.canControl && !this.playing && this.currentTrack) {
				void this.togglePlayback();
			}
			return;
		}
		if (!this.canControl) {
			if (this.listening) this.pauseListening();
			return;
		}
		if (this.audioState === 'blocked' || this.audioState === 'error' || this.audioState === 'unavailable') {
			this.retryListening();
			return;
		}
		void this.togglePlayback();
	}
	async togglePlayback(): Promise<void> {
		const room = this.room;
		if (room?.source === 'radio') {
			this.toggleForListener();
			return;
		}
		const track = this.currentTrack;
		if (!room || !track || !room.playback.entryId) return;
		let position = this.positionMs;
		if (!room.playback.playing && this.durationMs > 0 && position >= this.durationMs - 1000) {
			position = 0;
		}
		await this.updatePlayback(room.playback.entryId, !room.playback.playing, position);
	}

	async playEntry(entryId: string): Promise<void> {
		if (!this.canControl) {
			this.notice = 'Only the host controls playback.';
			return;
		}
		await this.updatePlayback(entryId, true, 0);
	}

	async seek(positionMs: number): Promise<void> {
		const room = this.room;
		if (!room || !room.playback.entryId) return;
		const max = Math.max(0, this.durationMs);
		const clamped = max > 0 ? Math.min(max, Math.max(0, Math.round(positionMs))) : Math.max(0, Math.round(positionMs));
		await this.updatePlayback(room.playback.entryId, room.playback.playing, clamped);
	}

	async next(): Promise<void> {
		const room = this.room;
		const next = this.nextEntry;
		if (!room || !next) return;
		await this.updatePlayback(next.id, room.playback.playing, 0);
	}

	async previous(): Promise<void> {
		const room = this.room;
		if (!room) return;
		if (this.positionMs > 3000 || !this.previousEntry) {
			if (room.playback.entryId) {
				await this.updatePlayback(room.playback.entryId, room.playback.playing, 0);
			}
			return;
		}
		await this.updatePlayback(this.previousEntry.id, room.playback.playing, 0);
	}

	async selectEntry(entryId: string): Promise<void> {
		await this.playEntry(entryId);
	}

	private async batch(request: PartyBatchRequest): Promise<boolean> {
		const room = this.room;
		if (!room) return false;
		const result = await this.send('/queue/batch', 'POST', { ...request });
		if (result.ok && result.room) {
			this.acceptFromWrite(result.room);
			return true;
		}
		return false;
	}

	async playTracks(
		trackIds: string[],
		options: {
			startIndex?: number;
			positionMs?: number;
			context?: PlayContext | null;
			shuffle?: boolean;
		} = {}
	): Promise<boolean> {
		const room = this.room;
		if (!room || !this.canReplaceQueue) return false;
		const ids = trackIds.filter(Boolean).slice(0, room.limits.entries);
		if (ids.length === 0) return false;
		const requested = Math.max(0, Math.min(options.startIndex ?? 0, ids.length - 1));
		let ordered = ids;
		if (options.shuffle && ids.length > 1) {
			const first = ids[requested];
			const rest = ids.filter((_, index) => index !== requested);
			ordered = [first, ...shuffleUpcoming(rest)];
		}
		const wasRadio = room.source === 'radio';
		const ok = await this.batch({
			mode: 'replace',
			trackIds: ordered,
			currentIndex: options.shuffle && ids.length > 1 ? 0 : requested,
			positionMs: Math.max(0, options.positionMs ?? 0),
			playing: true,
			context: options.context ?? room.context ?? null,
			audioFormats: detectAudioFormats(),
			...(wasRadio && room.host ? { source: 'queue' as const } : {})
		});
		if (ok) {
			const title = options.context?.title ?? room.context?.title;
			this.notice = title ? `Playing from ${title}.` : 'Playing in the party.';
			// Playing an album/playlist from Radio preempts the station and
			// starts this host's room listener in the same gesture.
			if (wasRadio && room.host) this.listen();
		}
		return ok;
	}

	async appendTracks(trackIds: string[]): Promise<boolean> {
		const room = this.room;
		if (!room || !this.canAdd) {
			this.notice = 'Only the host can add songs.';
			return false;
		}
		const ids = trackIds.filter(Boolean);
		if (ids.length === 0) return false;
		// Queue entries are distinct even when they name the same track: an
		// album or playlist can legitimately contain a song twice.
		const ok = await this.batch({ mode: 'append', trackIds: ids });
		if (ok) {
			this.notice = ids.length === 1 ? 'Added to the queue.' : `Added ${ids.length} songs.`;
		}
		return ok;
	}

	async insertNextTracks(trackIds: string[]): Promise<boolean> {
		const room = this.room;
		if (!room || !this.canAdd) {
			this.notice = 'Only the host can add songs.';
			return false;
		}
		const ids = trackIds.filter(Boolean);
		if (ids.length === 0) return false;
		const ok = await this.batch({ mode: 'next', trackIds: ids });
		if (ok) this.notice = 'Playing next.';
		return ok;
	}

	async addTrack(trackId: string, title: string): Promise<boolean> {
		const result = await this.send('/queue', 'POST', { trackId });
		if (result.ok && result.room) {
			this.acceptFromWrite(result.room);
			this.notice = `Added ${title}.`;
			return true;
		}
		return false;
	}

	async removeEntry(entryId: string, title: string): Promise<void> {
		const result = await this.send(`/queue/${encodeURIComponent(entryId)}`, 'DELETE', {});
		if (result.ok && result.room) {
			this.acceptFromWrite(result.room);
			this.notice = `Removed ${title}.`;
		}
	}

	async removeAt(index: number): Promise<void> {
		const room = this.room;
		const item = this.queueItems[index];
		if (!room || !item?.entryId) return;
		const entry = room.entries[index];
		if (!entry) return;
		if (!room.host && (entry.id === room.playback.entryId || entry.addedBy !== room.you)) {
			this.notice = 'You can only remove songs you added.';
			return;
		}
		await this.removeEntry(entry.id, item.title);
	}

	async moveEntry(entryId: string, index: number): Promise<void> {
		const result = await this.send(`/queue/${encodeURIComponent(entryId)}/position`, 'PUT', { index });
		if (result.ok && result.room) this.acceptFromWrite(result.room);
	}

	async moveAt(index: number, direction: -1 | 1): Promise<void> {
		const room = this.room;
		if (!room?.host) return;
		const target = index + direction;
		const entry = room.entries[index];
		if (!entry || target < 0 || target >= room.entries.length) return;
		await this.moveEntry(entry.id, target);
	}

	async clearUpcoming(): Promise<void> {
		this.notice = 'Clear queue is not available in a party.';
	}

	async rename(name: string): Promise<boolean> {
		const result = await this.send('/settings', 'PUT', { name });
		if (result.ok && result.room) {
			this.acceptFromWrite(result.room);
			this.notice = 'Party renamed.';
			return true;
		}
		return false;
	}

	async setMembersCanAdd(value: boolean): Promise<void> {
		const result = await this.send('/settings', 'PUT', { membersCanAdd: value });
		if (result.ok && result.room) {
			this.acceptFromWrite(result.room);
			this.notice = value ? 'Members can add songs.' : 'Only you can add songs.';
		}
	}

	async setMembersCanControl(value: boolean): Promise<void> {
		const result = await this.send('/settings', 'PUT', { membersCanControl: value });
		if (result.ok && result.room) {
			this.acceptFromWrite(result.room);
			this.notice = value ? 'Members can control playback.' : 'Only you control playback.';
		}
	}

	async setSource(source: PartySource): Promise<void> {
		if (!this.room?.host || this.room.source === source) return;
		const result = await this.send('/settings', 'PUT', { source });
		if (result.ok && result.room) this.acceptFromWrite(result.room);
	}

	async rotateInvite(): Promise<boolean> {
		const room = this.room;
		if (!room || !room.host || this.busy) return false;
		if (!session.canMutate || !network.online || session.offline || !this.live) {
			this.error = 'Reconnecting to the party. Try again in a moment.';
			return false;
		}
		const requestController = new AbortController();
		this.writeRequest?.abort();
		this.writeRequest = requestController;
		this.busy = true;
		this.error = '';
		this.notice = '';
		try {
			const result = await request<{ invite: string; revision?: number }>(
				`${partyPath(room.id)}/invite`,
				{
					method: 'POST',
					body: { revision: room.revision },
					csrf: session.csrf,
					signal: requestController.signal
				}
			);
			if (requestController.signal.aborted) return false;
			this.invite = result.invite;
			// Rotation is a room change: adopt the bumped revision so the next
			// write does not conflict while the event stream catches up.
			if (
				typeof result.revision === 'number' &&
				Number.isSafeInteger(result.revision) &&
				this.room &&
				result.revision > this.room.revision
			) {
				this.room = { ...this.room, revision: result.revision };
			}
			this.notice = 'New invite link ready. The old link no longer works.';
			return true;
		} catch (cause) {
			if (requestController.signal.aborted) return false;
			if (cause instanceof ApiError && cause.status === 409) {
				// Never retry blindly with the secret already rotated on the
				// server. Drop live state, refresh, and let the host retry.
				this.lastStatus = cause.status;
				this.live = false;
				this.syncClock();
				this.error = 'The party changed. Check the latest state and make a new link again.';
				this.watcher?.refresh();
				return false;
			}
			this.error = messageFor(cause);
			return false;
		} finally {
			if (!requestController.signal.aborted) this.busy = false;
		}
	}

	/** Make a private room public. The acknowledgement is the contract's text. */
	async makePublic(minutes: number): Promise<boolean> {
		return this.writeGuestLink(
			'POST',
			'/guest',
			{ guestAcknowledgement: true, guestLinkMinutes: minutes },
			'Guest link ready.'
		);
	}

	/** A new link. The old one admits nobody; current guests stay. */
	async rotateGuestLink(minutes?: number): Promise<boolean> {
		return this.writeGuestLink(
			'POST',
			'/guest/invite',
			minutes === undefined ? {} : { guestLinkMinutes: minutes },
			'New guest link ready. The old link no longer works.'
		);
	}

	/** Guests may listen on their own phones (off unless the host opts in). */
	async setGuestAudio(value: boolean): Promise<void> {
		const result = await this.send('/settings', 'PUT', { guestAudio: value });
		if (result.ok && result.room) {
			this.acceptFromWrite(result.room);
			this.notice = value ? 'Guests can listen on their phones.' : 'Guests listen from your speaker.';
		}
	}

	/** Make the room private: every guest is removed, members keep the room. */
	async makePrivate(): Promise<boolean> {
		const result = await this.send('/guest', 'DELETE', {});
		if (!result.ok) return false;
		this.setGuestLink(null);
		this.notice = 'The party is private. Guests were removed.';
		this.watcher?.refresh();
		return true;
	}

	/** Switch visibility in an open room (either direction). */
	async setVisibility(visibility: PartyVisibility, minutes?: number): Promise<boolean> {
		if (visibility === 'public') return this.makePublic(minutes ?? 120);
		return this.makePrivate();
	}

	/** Everyone who has joined this room. Host only on the server. */
	async loadJoined(): Promise<void> {
		const room = this.room;
		if (!room || !room.host) return;
		try {
			const list = await request<PartyJoinedList>(`${partyPath(room.id)}/joined`);
			if (this.room?.id === room.id && this.room.host) this.joined = list.joined;
		} catch {
			// The list is a host aid; a failed read leaves the last one shown.
		}
	}

	/** Lift a ban so that person may rejoin. */
	async liftBan(joinedId: string, name: string): Promise<boolean> {
		const room = this.room;
		if (!room || !room.host || !session.canMutate || !network.online || session.offline) return false;
		try {
			await request<void>(`${partyPath(room.id)}/joined/${encodeURIComponent(joinedId)}/ban`, {
				method: 'DELETE',
				csrf: session.csrf
			});
			this.notice = `${name} can rejoin.`;
			await this.loadJoined();
			this.watcher?.refresh();
			return true;
		} catch (cause) {
			this.error = messageFor(cause);
			return false;
		}
	}

	dismissGuestLink(): void {
		this.setGuestLink(null);
	}

	/**
	 * Keep a new link for the host to copy. It is dropped when it expires, so a
	 * stale secret is never left on screen, and whenever the room view closes.
	 */
	private holdGuestLink(serverUrl: string, expiresAt: string): void {
		const origin = typeof window === 'undefined' ? serverUrl : window.location.origin;
		const resolved = resolveGuestLink(serverUrl, origin);
		this.setGuestLink({ url: resolved.url, expiresAt, note: resolved.note });
	}

	private setGuestLink(link: HostGuestLink | null): void {
		clearTimeout(this.guestLinkTimer);
		this.guestLinkTimer = undefined;
		this.guestLink = link;
		if (!link) return;
		const left = Date.parse(link.expiresAt) - Date.now();
		const delay = Math.min(MAX_TIMER_MS, Math.max(MIN_LINK_SHOWN_MS, Number.isFinite(left) ? left : 0));
		this.guestLinkTimer = setTimeout(() => {
			this.guestLinkTimer = undefined;
			this.guestLink = null;
		}, delay);
	}

	private async writeGuestLink(
		method: 'POST',
		suffix: string,
		body: Record<string, unknown>,
		notice: string
	): Promise<boolean> {
		const result = await this.send<PartyGuestLinkResult & { revision?: number }>(
			suffix,
			method,
			body
		);
		if (!result.ok || !result.room) return false;
		const link = result.room;
		if (typeof link.guestUrl !== 'string' || typeof link.guestExpiresAt !== 'string') return false;
		this.holdGuestLink(link.guestUrl, link.guestExpiresAt);
		// The write bumped the revision; adopt it so the next write is not a
		// conflict while the event stream catches up, then fetch the new meta.
		if (
			typeof link.revision === 'number' &&
			Number.isSafeInteger(link.revision) &&
			this.room &&
			link.revision > this.room.revision
		) {
			this.room = { ...this.room, revision: link.revision };
		}
		this.notice = notice;
		this.watcher?.refresh();
		return true;
	}

	async transferHost(memberId: string, name: string): Promise<void> {
		const result = await this.send('/host', 'PUT', { memberId });
		if (result.ok && result.room) {
			this.acceptFromWrite(result.room);
			this.notice = `${name} is now the host.`;
		}
	}

	async removeMember(memberId: string, name: string): Promise<void> {
		const result = await this.send(`/members/${encodeURIComponent(memberId)}`, 'DELETE', {});
		if (result.ok) {
			this.notice = `Removed ${name}.`;
			this.watcher?.refresh();
			await this.loadJoined();
		}
	}

	async leave(): Promise<boolean> {
		const result = await this.send('/members/me', 'DELETE', {});
		if (!result.ok) return false;
		this.reset('You left this party.');
		return true;
	}

	async endRoom(): Promise<boolean> {
		const snapshot = this.room;
		if (!snapshot) return false;
		const position = this.positionMs;
		const wasPlaying = Boolean(snapshot.playback.playing);
		let handoff: PersonalHandoff | null = null;
		let fallbackTracks: NonNullable<PartyEntry['track']>[] = [];
		let fallbackIndex = 0;
		if (snapshot.source === 'queue') {
			const entries = snapshot.entries.filter(
				(entry): entry is PartyEntry & { track: NonNullable<PartyEntry['track']> } =>
					Boolean(entry.track)
			);
			if (entries.length > 0) {
				const items = entries.map(partyEntryItem);
				let startIndex = entries.findIndex((entry) => entry.id === snapshot.playback.entryId);
				if (startIndex < 0) startIndex = 0;
				fallbackTracks = entries.map((entry) => entry.track);
				fallbackIndex = startIndex;
				// Resolve the personal stream while the party audio still plays,
				// so ending the room swaps sources without a network pause.
				handoff = await player.prepareQueueHandoff(
					items,
					startIndex,
					position,
					snapshot.context ?? undefined
				);
			}
		}
		const result = await this.send('', 'DELETE', null);
		if (!result.ok) {
			handoff?.cancel();
			return false;
		}
		if (snapshot.source === 'radio' && releaseRadioToStation(this.radioOwner)) {
			// Ending a Radio party leaves the adopted station playing on this
			// device as ordinary personal Radio, without restarting the stream.
			this.radioRequested = false;
			player.retagLeaseMode('station');
		}
		this.reset('Party ended.');
		if (handoff) {
			// Commit synchronously after the room lease and controller are gone.
			handoff.commit({ playing: wasPlaying });
		} else if (fallbackTracks.length > 0 && wasPlaying) {
			// Fallback when handoff preparation was unavailable (for example
			// while offline without a downloaded rendition).
			void player.playFromTracks(
				fallbackTracks,
				fallbackIndex,
				'queue',
				position,
				snapshot.context ?? undefined
			);
		}
		return true;
	}

	/** Release the room without a request, e.g. account switch or sign-out. */
	clear(): void {
		this.reset('');
	}

	listen(): void {
		const room = this.room;
		if (!room || !session.signedIn) return;
		if (room.source === 'radio') {
			if (!room.radioListeningAllowed) {
				this.error = 'Live Radio isn’t available in this party.';
				return;
			}
			if (!this.live || !network.online) return;
			if (adoptRadioPlayback(this.radioOwner)) {
				// Starting a party from Live Radio keeps the same stream. If the
				// station was paused, the explicit gesture starts it.
				if (!radio.player.playing && radio.player.audioElement?.paused) radio.player.toggle();
				this.radioRequested = true;
				this.error = '';
			} else if (toggleRadioPlayback(this.radioOwner)) {
				this.radioRequested = true;
				this.error = '';
			} else {
				this.error = 'Couldn’t start Live Radio. Stop any other audio and try again.';
			}
			return;
		}
		if (this.controller && !this.lease) this.stopListening();
		if (!this.controller) {
			const acquired = player.acquireAudioLease('party', { deferred: true });
			if (!acquired) {
				this.error = 'The player is busy. Try again in a moment.';
				return;
			}
			this.lease = acquired;
			this.leased = true;
			this.audioState = 'idle';
			this.controller = attachPartyAudio(acquired.audio, {
				roomId: room.id,
				resolve: (entryId, positionMs, signal) => this.resolveAudio(entryId, positionMs, signal),
				beforeSwap: () => {
					// Release a station lease only at the instant the party
					// stream replaces it, so Radio keeps playing while the
					// party plan resolves.
					if (player.leaseMode === 'station') stopStationPlayback();
					this.lease?.activate();
				},
				onStateChange: (state) => (this.audioState = state),
				onEnded: (end) => this.endedHint(end)
			});
		}
		this.controller.update(room, {
			receivedAt: this.snapshotAt || performance.now(),
			live: this.snapshotFresh
		});
		this.controller.listen();
		this.listening = true;
		this.error = '';
	}

	pauseListening(): void {
		this.controller?.pause();
		this.listening = false;
	}

	retryListening(): void {
		if (!this.controller) {
			this.listen();
			return;
		}
		this.controller.listen();
		this.listening = true;
	}

	stopListening(): void {
		this.stopPartyRadio();
		const active = this.controller;
		this.controller = null;
		if (active) active.dispose();
		const held = this.lease;
		this.lease = null;
		if (held) held.release();
		this.leased = false;
		this.listening = false;
		this.audioState = 'idle';
	}

	private stopPartyRadio(): void {
		if (!this.radioRequested) return;
		this.radioRequested = false;
		stopRadioPlayback(this.radioOwner);
	}
	private stopPersonalOutput(): void {
		stopStationPlayback();
		if (player.playbackActive) player.pause();
	}

	private releasePartyRadio(): void {
		this.stopPartyRadio();
		this.releaseRadio?.();
		this.releaseRadio = null;
	}

	/**
	 * Called from the shell whenever connection or account state changes.
	 * Offline stops audio and the event stream but keeps the snapshot so the
	 * room can reconnect; a new account or sign-out drops the room entirely.
	 */
	syncEnvironment(online: boolean, signedIn: boolean, accountKey: string | null): void {
		if (!signedIn) {
			if (this.room || this.leased || this.phase !== 'idle') this.reset('');
			this.account = null;
			return;
		}
		if (this.account && this.account !== accountKey) this.reset('');
		this.account = accountKey;
		if (!this.room) return;
		if (!online) {
			if (this.leased || this.radioRequested) this.stopListening();
			this.releasePartyRadio();
			this.unwatch();
			this.live = false;
			this.phase = 'joined';
			this.syncClock();
			return;
		}
		if (!this.watcher) this.watch();
		void this.flushEndedHint();
	}

	private acceptFromWrite(snapshot: PartySnapshot): void {
		this.accept(snapshot, this.live, performance.now());
	}

	private async resolveAudio(
		entryId: string,
		positionMs: number,
		signal: AbortSignal
	): Promise<PartyAudioStream> {
		const room = this.room;
		if (!room) throw new Error('Party closed.');
		const params = new URLSearchParams();
		// Always send formats, including an empty list. An omitted list means
		// the server's legacy MP3/AAC-only contract.
		params.set('formats', detectAudioFormats().join(','));
		params.set('positionMs', String(Math.max(0, Math.round(positionMs))));
		try {
			return await request<PartyAudioStream>(
				`${partyPath(room.id)}/entries/${encodeURIComponent(entryId)}/audio?${params}`,
				{ signal }
			);
		} catch (error) {
			if (error instanceof ApiError && error.status === 415) {
				throw new PartyAudioUnavailableError(error.message || undefined);
			}
			throw error;
		}
	}

	private async send<T = PartySnapshot>(
		suffix: string,
		method: 'POST' | 'PUT' | 'DELETE',
		body: Record<string, unknown> | null,
		options: WriteOptions = {}
	): Promise<WriteResult<T>> {
		const room = this.room;
		if (!room || !session.canMutate || !network.online || session.offline || this.busy) {
			return { ok: false };
		}
		if ((options.requireLive ?? true) && !this.live) {
			this.error = 'Reconnecting to the party. Try again in a moment.';
			return { ok: false };
		}
		const requestController = new AbortController();
		this.writeRequest?.abort();
		this.writeRequest = requestController;
		this.busy = true;
		this.error = '';
		this.notice = '';
		try {
			const payload =
				body === null ? undefined : {
					...body,
					revision: options.revision ?? room.revision,
					...(suffix === '/playback' ? { audioFormats: detectAudioFormats() } : {})
				};
			const updated = await request<T | undefined>(`${partyPath(room.id)}${suffix}`, {
				method,
				body: payload,
				csrf: session.csrf,
				signal: requestController.signal
			});
			if (requestController.signal.aborted) return { ok: false };
			return { ok: true, room: updated ?? null };
		} catch (cause) {
			if (requestController.signal.aborted) return { ok: false };
			this.lastStatus = cause instanceof ApiError ? cause.status : null;
			if (cause instanceof ApiError && cause.status === 409) {
				this.live = false;
				this.syncClock();
				if (!options.quiet) {
					this.error = `${cause.message} The room was refreshed; check the latest queue.`;
				}
				this.watcher?.refresh();
			} else if (
				cause instanceof ApiError &&
				(cause.status === 401 || cause.status === 403 || cause.status === 404 || cause.status === 410)
			) {
				if (cause.status === 401 || cause.status === 404 || cause.status === 410) {
					this.lost(cause);
				} else {
					this.error = cause.message;
				}
			} else {
				this.error = messageFor(cause);
			}
			return { ok: false };
		} finally {
			if (!requestController.signal.aborted) this.busy = false;
		}
	}

	/**
	 * Any listener's local stream may reach the end of the current entry
	 * before the server's own timer fires. That is only a hint: send
	 * `ended:true` once per room anchor, with the freshest revision, and let
	 * the server confirm or refuse it. A refusal (409) just refreshes; a
	 * fresh snapshot on a new anchor drops the hint, so the room can never
	 * advance twice from one client. The server advances on its own even
	 * when no listener is here, so a lost hint is never fatal.
	 */
	private endedHint(end: PartyAudioEnd): boolean {
		const room = this.room;
		if (!room || room.id !== end.roomId) return false;
		if (room.playback.entryId !== end.entryId || !room.playback.playing) return true;
		// Without playback permission the server refuses this hint. The room
		// still advances on its own clock, so silence is the right fallback.
		if (!this.canControl) return false;
		const anchor = anchorKey(room.playback);
		if (this.endedSentAnchor === anchor) return true;
		const token = ++this.endedToken;
		this.pendingEnded = { roomId: end.roomId, entryId: end.entryId, token, anchor };
		this.endedAttempt = 0;
		this.clearEndedTimer();
		void this.flushEndedHint();
		return true;
	}

	private async flushEndedHint(): Promise<void> {
		const pending = this.pendingEnded;
		if (!pending) return;
		const room = this.room;
		if (!room || room.id !== pending.roomId) {
			this.clearEnded(pending);
			return;
		}
		if (
			room.playback.entryId !== pending.entryId ||
			!room.playback.playing ||
			anchorKey(room.playback) !== pending.anchor ||
			this.endedSentAnchor === pending.anchor
		) {
			// The anchor moved (the server or someone else advanced) or this
			// client already hinted on it: the end is resolved.
			this.clearEnded(pending);
			return;
		}
		if (this.endedInFlight) return;
		if (!this.canControl) {
			this.clearEnded(pending);
			return;
		}
		if (!session.canMutate || !network.online || session.offline || !this.live || this.busy) {
			this.scheduleEndedHint(pending);
			return;
		}
		this.clearEndedTimer();
		this.endedInFlight = true;
		try {
			const result = await this.send(
				'/playback',
				'PUT',
				{ entryId: pending.entryId, playing: true, positionMs: 0, ended: true },
				{ revision: room.revision, requireLive: false, quiet: true }
			);
			if (this.pendingEnded?.token !== pending.token) return;
			if (result.ok) {
				this.endedSentAnchor = pending.anchor;
				this.pendingEnded = null;
				this.endedAttempt = 0;
				this.clearEndedTimer();
				if (result.room) this.acceptFromWrite(result.room);
				else this.watcher?.refresh();
				return;
			}
			this.scheduleEndedHint(pending);
		} finally {
			this.endedInFlight = false;
		}
	}

	private scheduleEndedHint(pending: PendingEnded): void {
		if (this.pendingEnded?.token !== pending.token || this.endedTimer) return;
		this.endedAttempt += 1;
		const delay = Math.min(30_000, 750 * 2 ** Math.min(this.endedAttempt - 1, 6));
		this.endedTimer = setTimeout(() => {
			this.endedTimer = undefined;
			if (this.pendingEnded?.token === pending.token) void this.flushEndedHint();
		}, delay);
	}

	private clearEnded(pending?: PendingEnded): void {
		if (pending && this.pendingEnded?.token !== pending.token) return;
		this.pendingEnded = null;
		this.endedAttempt = 0;
		this.clearEndedTimer();
	}

	private clearEndedTimer(): void {
		if (!this.endedTimer) return;
		clearTimeout(this.endedTimer);
		this.endedTimer = undefined;
	}

	private watch(): void {
		this.unwatch();
		const room = this.room;
		if (!room) return;
		const generation = ++this.watchGeneration;
		this.live = false;
		this.watcher = watchPartyRoom(room.id, {
			onSnapshot: (snapshot, current, receivedAt) => {
				if (generation !== this.watchGeneration) return;
				this.accept(snapshot, current, receivedAt);
			},
			onStale: () => {
				if (generation !== this.watchGeneration) return;
				this.live = false;
				this.resetSnapshotFreshness();
				this.controller?.markStale();
				this.syncClock();
			},
			onDisconnect: () => {
				if (generation !== this.watchGeneration) return;
				this.live = false;
				this.resetSnapshotFreshness();
				this.controller?.disconnect();
				this.syncClock();
			},
			onUnavailable: (cause) => {
				if (generation !== this.watchGeneration) return;
				this.lost(cause);
			}
		});
	}

	private unwatch(): void {
		this.watchGeneration += 1;
		this.watcher?.close();
		this.watcher = undefined;
	}

	private resetSnapshotFreshness(): void {
		this.snapshotFresh = false;
	}

	private lost(cause: ApiError): void {
		const wasMember = Boolean(this.room);
		this.lastStatus = cause.status;
		this.forgetRoom();
		this.unwatch();
		this.stopListening();
		this.releasePartyRadio();
		this.clearEnded();
		this.endedSentAnchor = null;
		this.room = null;
		this.invite = '';
		this.joined = null;
		this.setGuestLink(null);
		this.live = false;
		this.syncClock();
		if (!wasMember && this.phase === 'idle') return;
		if (cause.status === 401) {
			this.phase = 'unavailable';
			this.error = 'Your Buzz session expired. Sign in again and reopen the party.';
			this.retryable = false;
			void session.refresh(true);
		} else if (cause.status === 403) {
			this.phase = 'unavailable';
			this.error = "You don’t have access to this party.";
			this.retryable = false;
		} else {
			this.phase = 'ended';
			this.error = "This party has ended, or you’re no longer a member.";
			this.retryable = false;
		}
	}

	private failToOpen(cause: unknown): void {
		this.lastStatus = cause instanceof ApiError ? cause.status : null;
		this.phase = cause instanceof ApiError && cause.status === 401 ? 'unavailable' : 'ended';
		if (cause instanceof ApiError && cause.status === 401) {
			this.error = 'Your Buzz session expired. Sign in again and reopen the invite.';
			void session.refresh(true);
		} else if (cause instanceof ApiError && (cause.status === 404 || cause.status === 410)) {
			this.error = 'This party has ended or the invite has expired.';
		} else {
			this.phase = 'unavailable';
			this.error = messageFor(cause);
			this.retryable = retryableFor(cause);
		}
	}

	private roomStorageKey(): string | null {
		const key = session.accountKey;
		return key ? `music.party.room.${key}` : null;
	}

	private rememberRoom(id: string): void {
		try {
			const key = this.roomStorageKey();
			if (key) localStorage.setItem(key, id);
		} catch {
			// Storage may be unavailable; the room still works in this tab.
		}
	}

	private forgetRoom(): void {
		try {
			const key = this.roomStorageKey();
			if (key) localStorage.removeItem(key);
		} catch {
			// Ignore storage failures.
		}
	}

	/** Reattach the signed-in account's active party after reload/new tab. */
	async restoreForAccount(accountKey: string): Promise<void> {
		if (!accountKey || this.room || this.phase !== 'idle' || this.restoringFor === accountKey) return;
		let id: string | null = null;
		try {
			id = localStorage.getItem(`music.party.room.${accountKey}`);
		} catch {
			return;
		}
		if (!id) return;
		this.restoringFor = accountKey;
		try {
			const snapshot = await request<PartySnapshot>(partyPath(id));
			if (this.room || this.phase !== 'idle' || session.accountKey !== accountKey) return;
			this.targetId = snapshot.id;
			if (snapshot.source === 'radio') this.stopPersonalOutput();
			this.accept(snapshot, true, performance.now());
			this.watch();
		} catch (error) {
			if (error instanceof ApiError && (error.status === 404 || error.status === 410 || error.status === 403)) {
				try {
					localStorage.removeItem(`music.party.room.${accountKey}`);
				} catch {
					// Ignore.
				}
			}
		} finally {
			if (this.restoringFor === accountKey) this.restoringFor = null;
		}
	}

	private reset(notice: string): void {
		this.openRequest?.abort();
		this.openRequest = undefined;
		this.writeRequest?.abort();
		this.writeRequest = undefined;
		this.forgetRoom();
		this.unwatch();
		this.stopListening();
		this.releasePartyRadio();
		this.clearEnded();
		this.endedSentAnchor = null;
		this.room = null;
		this.phase = 'idle';
		this.live = false;
		this.busy = false;
		this.notice = notice;
		this.error = '';
		this.retryable = false;
		this.lastStatus = null;
		this.invite = '';
		this.joined = null;
		this.setGuestLink(null);
		this.targetId = null;
		this.playbackAt = 0;
		this.snapshotAt = 0;
		this.snapshotFresh = false;
		this.clock = 0;
		this.syncClock();
	}

	private clearSession(): void {
		this.unwatch();
		this.writeRequest?.abort();
		this.writeRequest = undefined;
		this.busy = false;
		this.forgetRoom();
		this.stopListening();
		this.releasePartyRadio();
		this.clearEnded();
		this.room = null;
		this.invite = '';
		this.joined = null;
		this.setGuestLink(null);
		this.live = false;
		this.notice = '';
		this.error = '';
		this.retryable = false;
		this.lastStatus = null;
		this.playbackAt = 0;
		this.snapshotAt = 0;
		this.snapshotFresh = false;
		this.clock = 0;
		this.syncClock();
	}

	private syncClock(): void {
		const running = Boolean(this.room?.playback.playing && this.live);
		if (running && !this.clockTimer) {
			this.clock = performance.now();
			this.clockTimer = setInterval(() => {
				this.clock = performance.now();
			}, 1000);
		} else if (!running && this.clockTimer) {
			clearInterval(this.clockTimer);
			this.clockTimer = undefined;
		}
	}
}

export const partySession = new PartySessionStore();

setPartyPlaybackBridge({
	active: () => Boolean(partySession.room),
	canReplaceQueue: () => partySession.canReplaceQueue,
	canAppendQueue: () => partySession.canAdd,
	canControl: () => partySession.canControl,
	playTracks: (trackIds, options) => partySession.playTracks(trackIds, options),
	playEntry: (entryId) => partySession.playEntry(entryId),
	appendTracks: (trackIds) => partySession.appendTracks(trackIds),
	insertNextTracks: (trackIds) => partySession.insertNextTracks(trackIds),
	togglePlayback: () => partySession.togglePlayback(),
	toggleForListener: () => partySession.toggleForListener(),
	next: () => partySession.next(),
	previous: () => partySession.previous(),
	seek: (positionMs) => partySession.seek(positionMs),
	removeAt: (index) => partySession.removeAt(index),
	moveAt: (index, direction) => partySession.moveAt(index, direction),
	clearUpcoming: () => partySession.clearUpcoming(),
	playing: () => partySession.playing
});
