import { RadioApi, RadioApiError, RadioEventStream } from '../api/client.ts';
import type { RadioStreamHandlers } from '../api/client.ts';
import { RadioPlayer } from '../player/radioPlayer.svelte.ts';
import type {
	ProgramChangedData,
	ProgramSlot,
	QueueChangedData,
	RadioEvent,
	RadioState,
	ResetData,
	StationInfo,
	StationStatusData,
	Track,
	VoteChangedData
} from '../api/types.ts';

export type ConnectionState =
	| 'idle'
	| 'connecting'
	| 'live'
	| 'reconnecting'
	| 'degraded'
	| 'signed_out'
	| 'forbidden'
	| 'unavailable'
	| 'error';

type UnknownRecord = Record<string, unknown>;

function record(value: unknown): UnknownRecord | null {
	return typeof value === 'object' && value !== null ? (value as UnknownRecord) : null;
}

function finiteNumber(value: unknown): number | null {
	return typeof value === 'number' && Number.isFinite(value) ? value : null;
}

function nonEmptyString(value: unknown): string | null {
	return typeof value === 'string' && value.length > 0 ? value : null;
}

function isAuthFailure(error: unknown): boolean {
	return (
		error instanceof RadioApiError &&
		(error.status === 401 || (error.status === 403 && error.code === 'forbidden'))
	);
}

function isCsrfFailure(error: unknown): boolean {
	return error instanceof RadioApiError && error.status === 403 && error.code === 'csrf_invalid';
}

function eventPayload(data: unknown): UnknownRecord | null {
	const outer = record(data);
	if (!outer) return null;
	return record(outer.state) ?? outer;
}

/**
 * Owns the live station state, SSE subscription, and optimistic mutations.
 */
export class RadioStore {
	snapshot = $state<RadioState | null>(null);
	nowMs = $state(0);
	connection = $state<ConnectionState>('idle');
	connectionMessage = $state('');
	lastUpdatedMs = $state<number | null>(null);
	notice = $state('');
	pendingVotes = $state<string[]>([]);
	/**
	 * In-flight optimistic mutations, keyed by track/entry. These are guards,
	 * not rendered state: the optimistic value itself is the feedback, so a
	 * pending like/vote never disables a control. While a mutation is in
	 * flight, a background snapshot refresh reapplies the intent instead of
	 * overwriting the optimistic value (see `reapplyPendingLikes`).
	 */
	private pendingLikes = new Map<string, { liked: boolean; previousLiked: boolean }>();
	private pendingVoteIntents = new Map<string, boolean>();
	retryAttempt = $state(0);
	retryDelayMs = $state(0);

	private readonly api = new RadioApi();
	readonly player = new RadioPlayer({
		api: this.api,
		getState: () => this.snapshot,
		getServerNow: () => this.baseServerMs + Date.now() - this.baseRealMs,
		onAuthFailure: (error) => this.handleAuthFailure(error),
		onNotice: (message) => this.announce(message)
	});
	private stream: RadioEventStream | null = null;
	private clockTimer: ReturnType<typeof setInterval> | null = null;
	private noticeTimer: ReturnType<typeof setTimeout> | null = null;
	private refreshTimer: ReturnType<typeof setTimeout> | null = null;
	private baseRealMs = 0;
	private baseServerMs = 0;
	private connectSeq = 0;
	private refreshInFlight = false;
	private refreshAgain = false;
	private restartAfterRefresh = false;
	private degradeAfterRefresh = false;

	get listeningSlot(): ProgramSlot | null {
		const state = this.snapshot;
		if (!state) return null;
		const playhead = this.player.playheadTimeMs;
		if (playhead === undefined || !Number.isFinite(playhead)) {
			const target = this.nowMs - this.player.joinDelayMs;
			if (state.current && target >= state.current.startAtMs) return state.current;
			return state.recent.find((slot) => slot.startAtMs <= target && target < slot.endAtMs) ?? state.current;
		}
		if (state.current && playhead >= state.current.startAtMs) return state.current;
		return state.recent.find((slot) => slot.startAtMs <= playhead && playhead < slot.endAtMs) ?? state.current;
	}

	get currentTrack(): Track | null {
		return this.listeningSlot?.track ?? null;
	}

	get nextListeningSlot(): ProgramSlot | null {
		const state = this.snapshot;
		if (!state) return null;
		const listening = this.listeningSlot;
		if (listening && state.current?.id !== listening.id) {
			// Recent slots are newest first. A buffered client may be more
			// than one handoff behind; show the first song it will hear next.
			const upcoming = state.recent.findLast(
				(slot) => slot.state !== 'aborted' && slot.startAtMs > listening.startAtMs
			);
			return upcoming ?? state.current ?? state.next ?? null;
		}
		return state.next ?? null;
	}

	get currentSlotId(): string | null {
		return this.snapshot?.current?.id ?? null;
	}

	get isLiked(): boolean {
		const track = this.currentTrack;
		return !!track && this.isTrackLiked(track.id);
	}

	isTrackLiked(trackId: string): boolean {
		return !!this.snapshot?.me.likes.includes(trackId);
	}

	get votesUsed(): number {
		return this.snapshot?.me.votes.length ?? 0;
	}

	get voteCap(): number {
		return this.snapshot?.me.voteCap ?? 3;
	}

	get gated(): boolean {
		return this.connection === 'signed_out' || this.connection === 'forbidden';
	}

	get isConnectionWarning(): boolean {
		return this.connection === 'reconnecting' || this.connection === 'degraded';
	}

	isVotePending(entryId: string): boolean {
		return this.pendingVotes.includes(entryId);
	}

	/* ---- lifecycle ------------------------------------------------------- */

	/**
	 * Load authenticated station state, then subscribe to live updates.
	 * Never falls back to demo data on failure.
	 */
	async connect(): Promise<void> {
		const seq = ++this.connectSeq;
		document.addEventListener('visibilitychange', this.onResumeClock);
		window.addEventListener('pageshow', this.onResumeClock);
		window.addEventListener('online', this.onResumeClock);
		this.closeStream();
		this.player.release();
		this.stopClock();
		this.clearRefreshTimer();
		this.snapshot = null;
		this.connection = 'connecting';
		this.connectionMessage = '';
		this.lastUpdatedMs = null;
		this.pendingVotes = [];
		this.pendingLikes.clear();
		this.pendingVoteIntents.clear();
		this.refreshAgain = false;
		this.restartAfterRefresh = false;
		this.degradeAfterRefresh = false;
		this.api.setCsrfToken(null);

		try {
			const state = await this.api.getState();
			if (seq !== this.connectSeq) return;
			this.applyState(state);
			this.connection = 'live';
			this.connectionMessage = '';
			this.startStream(state.eventCursor);
		} catch (error) {
			if (seq !== this.connectSeq) return;
			this.handleInitialFailure(error);
		}
	}

	retryConnection(): void {
		if (!this.snapshot) {
			void this.connect();
			return;
		}

		this.connection = 'reconnecting';
		this.connectionMessage = 'Reconnecting to the station…';
		this.closeStream();
		void this.refreshState({ silent: true, restartStream: true, degradeOnFailure: true });
	}

	destroy(): void {
		if (typeof window !== 'undefined') {
			document.removeEventListener('visibilitychange', this.onResumeClock);
			window.removeEventListener('pageshow', this.onResumeClock);
			window.removeEventListener('online', this.onResumeClock);
		}
		this.connectSeq += 1;
		this.closeStream();
		this.player.release();
		this.stopClock();
		this.clearRefreshTimer();
		this.refreshAgain = false;
		this.restartAfterRefresh = false;
		this.degradeAfterRefresh = false;
		if (this.noticeTimer) clearTimeout(this.noticeTimer);
		this.noticeTimer = null;
		this.api.setCsrfToken(null);
		this.pendingVotes = [];
		this.pendingLikes.clear();
		this.pendingVoteIntents.clear();
		this.snapshot = null;
		this.connection = 'idle';
		this.connectionMessage = '';
		this.notice = '';
	}

	startClock(): void {
		this.stopClock();
		this.baseRealMs = Date.now();
		this.baseServerMs = this.nowMs;
		this.clockTimer = setInterval(() => {
			this.nowMs = this.baseServerMs + (Date.now() - this.baseRealMs);
		}, 1_000);
	}

	/**
	 * The 1s clock interval may have been suspended while the app was
	 * backgrounded, locked, or frozen. Recompute the station time from the
	 * absolute base pair (correct regardless of missed firings) and restart
	 * the interval from that fresh value, instead of leaving the display
	 * clock at whatever it last showed. No state is fetched here: SSE
	 * reconciliation on reconnect remains the only refresh path.
	 */
	private onResumeClock = (): void => {
		if (typeof document !== 'undefined' && document.hidden) return;
		if (!this.snapshot) return;
		this.nowMs = this.baseRealMs > 0
			? this.baseServerMs + (Date.now() - this.baseRealMs)
			: Date.now();
		this.startClock();
	};

	stopClock(): void {
		if (this.clockTimer) clearInterval(this.clockTimer);
		this.clockTimer = null;
	}

	/* ---- state application ---------------------------------------------- */

	private preserveArtwork(slot: ProgramSlot | null, state: RadioState): ProgramSlot | null {
		if (!slot || slot.track.artUrl !== undefined) return slot;
		const known = [state.current?.track, ...state.recent.map((item) => item.track),
			...(state.round?.entries.map((entry) => entry.track) ?? [])]
			.find((track) => track?.id === slot.track.id && track.artUrl);
		return known ? { ...slot, track: { ...slot.track, artUrl: known.artUrl } } : slot;
	}

	private applyState(state: RadioState): void {
		const previous = this.snapshot;
		if (previous && previous.epoch === state.epoch) {
			state.current = this.preserveArtwork(state.current, previous);
			state.recent = state.recent.map((slot) => this.preserveArtwork(slot, previous) ?? slot);
		}
		// A refresh that lands while an optimistic like/vote is still in
		// flight would otherwise carry the pre-mutation server value and
		// visibly flip the control back; reapply the pending intent so the
		// settled mutation is the only state change the user sees.
		this.reapplyPendingLikes(state);
		this.reapplyPendingVotes(state);
		this.snapshot = state;
		this.nowMs = state.serverTimeMs;
		this.api.setCsrfToken(state.csrfToken);
		this.lastUpdatedMs = Date.now();
		this.startClock();
		this.player.syncState(state);
	}

	private reapplyPendingLikes(state: RadioState): void {
		for (const [trackId, intent] of this.pendingLikes) {
			this.setTrackLiked(state, trackId, intent.liked);
		}
	}

	private reapplyPendingVotes(state: RadioState): void {
		if (!state.round) return;
		for (const [entryId, active] of this.pendingVoteIntents) {
			const entry = state.round.entries.find((item) => item.id === entryId);
			if (!entry || entry.votedByMe === active) continue;
			entry.votedByMe = active;
			entry.voteCount = Math.max(0, entry.voteCount + (active ? 1 : -1));
			state.me.votes = active
				? state.me.votes.includes(entryId)
					? state.me.votes
					: [...state.me.votes, entryId]
				: state.me.votes.filter((id) => id !== entryId);
		}
	}

	private setTrackLiked(state: RadioState, trackId: string, liked: boolean): void {
		if (state.me.likes.includes(trackId) === liked) return;
		state.me.likes = liked
			? [...state.me.likes, trackId]
			: state.me.likes.filter((id) => id !== trackId);
	}

	private applyProgramData(data: ProgramChangedData | unknown): boolean {
		const payload = eventPayload(data);
		if (!payload || !this.snapshot) return false;

		let current: ProgramSlot | null | undefined;
		if ('current' in payload) {
			current = (payload.current as ProgramSlot | null) ?? null;
		} else if (payload.slot) {
			current = payload.slot as ProgramSlot;
		} else if (payload.id && payload.track) {
			current = payload as unknown as ProgramSlot;
		}

		if (current === undefined) return false;
		if (current && (!current.id || !current.track)) return false;

		const previous = this.snapshot.current;
		const previousSlotId = previous?.id ?? null;
		const changedSlot = previousSlotId !== (current?.id ?? null);
		this.snapshot.current = this.preserveArtwork(current, this.snapshot);
		if ('next' in payload) {
			this.snapshot.next = this.preserveArtwork((payload.next as ProgramSlot | null) ?? null, this.snapshot);
		} else if (changedSlot) {
			this.snapshot.next = null;
		}

		if (Array.isArray(payload.recent)) {
			this.snapshot.recent = payload.recent as ProgramSlot[];
		} else if (changedSlot && previous) {
			this.snapshot.recent = [previous, ...this.snapshot.recent.filter((slot) => slot.id !== previous.id)].slice(0, 10);
		}
		if (changedSlot) {
			// Refresh complete track details and recent history after a handoff.
			this.scheduleStateRefresh(150);
		}

		this.player.syncState(this.snapshot);
		this.lastUpdatedMs = Date.now();
		return true;
	}

	private applyQueueData(data: QueueChangedData | unknown): boolean {
		const payload = eventPayload(data);
		if (!payload || !this.snapshot) return false;

		const roundRaw =
			'round' in payload ? payload.round : Array.isArray(payload.entries) ? payload : undefined;
		if (roundRaw === undefined) return false;

		if (roundRaw === null) {
			// A handoff can emit an empty queue before the next round is ready.
			// Keep the existing rows until the next event or authoritative refresh.
			this.scheduleStateRefresh(350);
			return true;
		} else {
			const round = record(roundRaw);
			if (!round || !Array.isArray(round.entries)) return false;
			const next = roundRaw as NonNullable<RadioState['round']>;
			const previous = this.snapshot.round;
			const votedTracks = new Set(previous?.entries.filter((entry) => entry.votedByMe).map((entry) => entry.trackId));
			for (const entry of next.entries) {
				entry.votedByMe ||= entry.voteCount > 0 && votedTracks.has(entry.trackId);
			}
			this.snapshot.me.votes = next.entries.filter((entry) => entry.votedByMe).map((entry) => entry.id);
			this.snapshot.round = next;
		}

		// Structural queue events do not necessarily carry the caller's ballot.
		this.scheduleStateRefresh(180);
		this.lastUpdatedMs = Date.now();
		return true;
	}

	private applyVoteData(data: VoteChangedData | unknown): boolean {
		const payload = eventPayload(data);
		if (!payload || !this.snapshot?.round) return false;

		const entryId = nonEmptyString(payload.entryId);
		if (!entryId) return false;
		const entry = this.snapshot.round.entries.find((item) => item.id === entryId);
		if (!entry) return false;

		const voteCount = finiteNumber(payload.voteCount);
		const revision = finiteNumber(payload.revision);
		if (voteCount === null) return false;
		entry.voteCount = Math.max(0, voteCount);
		if (revision !== null) entry.revision = revision;
		this.lastUpdatedMs = Date.now();
		return true;
	}

	private applyStationData(data: StationStatusData | unknown): boolean {
		const payload = eventPayload(data);
		if (!payload || !this.snapshot) return false;
		const stationPayload = record(payload.station) ?? payload;

		const status = nonEmptyString(stationPayload.status);
		const listeners = finiteNumber(stationPayload.listeners);
		const showLabel = nonEmptyString(stationPayload.showLabel);
		const codec = nonEmptyString(stationPayload.codec);
		const bitrate = finiteNumber(stationPayload.bitrateKbps);

		const next: StationInfo = { ...this.snapshot.station };
		if (status && ['on_air', 'warming', 'bed', 'degraded'].includes(status)) {
			next.status = status as StationInfo['status'];
		}
		if (listeners !== null) next.listeners = Math.max(0, listeners);
		if (showLabel) next.showLabel = showLabel;
		if (codec === 'aac' || codec === 'mp3') next.codec = codec;
		if (bitrate !== null) next.bitrateKbps = bitrate;
		this.snapshot.station = next;
		this.player.syncState(this.snapshot);
		this.lastUpdatedMs = Date.now();
		return true;
	}

	/* ---- SSE ------------------------------------------------------------- */

	private startStream(cursor: string): void {
		this.closeStream();

		const handlers: RadioStreamHandlers = {
			onOpen: () => this.handleStreamOpen(),
			onError: () => this.handleStreamError(),
			onReconnectScheduled: (attempt, delay) => this.handleReconnect(attempt, delay),
			'program.changed': (event) => this.handleProgramEvent(event),
			'queue.changed': (event) => this.handleQueueEvent(event),
			'vote.changed': (event) => this.handleVoteEvent(event),
			'station.status': (event) => this.handleStationEvent(event),
			reset: (event) => this.handleResetEvent(event)
		};

		this.stream = new RadioEventStream({
			url: this.api.eventsUrl(),
			cursor,
			handlers
		});
		this.stream.connect(cursor);
	}

	private closeStream(): void {
		const stream = this.stream;
		this.stream = null;
		stream?.close();
	}

	private handleStreamOpen(): void {
		const wasDisconnected =
			this.connection === 'reconnecting' || this.connection === 'degraded';
		this.connection = 'live';
		this.connectionMessage = '';
		this.retryAttempt = 0;
		this.retryDelayMs = 0;
		if (wasDisconnected) {
			// Reconcile private state after replay; the stream owns event catch-up.
			this.scheduleStateRefresh(0);
		}
	}

	private handleStreamError(): void {
		if (!this.snapshot) return;
		if (this.connection !== 'degraded') {
			this.connection = 'reconnecting';
			this.connectionMessage = 'Live updates paused. Reconnecting…';
		}
	}

	private handleReconnect(attempt: number, delayMs: number): void {
		if (!this.snapshot) return;
		this.retryAttempt = attempt;
		this.retryDelayMs = delayMs;

		if (attempt >= 3) {
			this.connection = 'degraded';
			this.connectionMessage = 'Live updates are offline. Showing the last known state.';
		} else {
			this.connection = 'reconnecting';
			this.connectionMessage = 'Reconnecting to live updates…';
		}

		// EventSource hides the response status. Reconcile on failed reconnects
		// at these two points to detect a revoked session.
		if (attempt === 2 || attempt === 5) {
			void this.refreshState({ silent: true });
		}
	}

	private handleProgramEvent(event: RadioEvent<ProgramChangedData>): void {
		if (!this.applyProgramData(event.data)) {
			this.scheduleStateRefresh(0);
		}
	}

	private handleQueueEvent(event: RadioEvent<QueueChangedData>): void {
		if (!this.applyQueueData(event.data)) {
			this.scheduleStateRefresh(0);
		}
	}

	private handleVoteEvent(event: RadioEvent<VoteChangedData>): void {
		if (!this.applyVoteData(event.data)) {
			this.scheduleStateRefresh(0);
		}
	}

	private handleStationEvent(event: RadioEvent<StationStatusData>): void {
		if (!this.applyStationData(event.data)) {
			this.scheduleStateRefresh(0);
		}
	}

	private handleResetEvent(_event: RadioEvent<ResetData>): void {
		this.connection = 'reconnecting';
		this.connectionMessage = 'The station reset. Resyncing…';
		this.closeStream();
		void this.refreshState({ silent: true, restartStream: true, degradeOnFailure: true });
	}

	/* ---- refresh --------------------------------------------------------- */

	private scheduleStateRefresh(delayMs: number): void {
		if (!this.snapshot || this.refreshTimer) return;
		this.refreshTimer = setTimeout(() => {
			this.refreshTimer = null;
			void this.refreshState({ silent: true });
		}, delayMs);
	}

	private clearRefreshTimer(): void {
		if (this.refreshTimer) clearTimeout(this.refreshTimer);
		this.refreshTimer = null;
	}

	private async refreshState(options: {
		silent?: boolean;
		restartStream?: boolean;
		degradeOnFailure?: boolean;
	} = {}): Promise<void> {
		if (!this.snapshot) return;
		if (this.refreshInFlight) {
			this.refreshAgain = true;
			if (options.restartStream) this.restartAfterRefresh = true;
			if (options.degradeOnFailure) this.degradeAfterRefresh = true;
			return;
		}

		this.refreshInFlight = true;
		const seq = this.connectSeq;
		const restartStream = options.restartStream || this.restartAfterRefresh;
		const degradeOnFailure = options.degradeOnFailure || this.degradeAfterRefresh;
		this.restartAfterRefresh = false;
		this.degradeAfterRefresh = false;
		if (options.restartStream) this.closeStream();

		try {
			const state = await this.api.getState();
			if (seq !== this.connectSeq || this.gated) return;
			this.applyState(state);
			if (restartStream) this.startStream(state.eventCursor);
		} catch (error) {
			if (seq !== this.connectSeq) return;
			if (isAuthFailure(error)) {
				this.handleAuthFailure(error);
				return;
			}
			if (degradeOnFailure || !this.snapshot) {
				if (this.snapshot) {
					this.connection = 'degraded';
					this.connectionMessage = 'The station is unavailable. Showing the last update.';
				} else {
					this.connection = 'error';
					this.connectionMessage = 'The station cannot be reached right now.';
				}
			} else if (!options.silent) {
				this.announce('Could not refresh the station state.');
			}
		} finally {
			this.refreshInFlight = false;
			if (seq === this.connectSeq && this.refreshAgain) {
				this.refreshAgain = false;
				this.scheduleStateRefresh(250);
			}
		}
	}

	private handleInitialFailure(error: unknown): void {
		if (error instanceof RadioApiError && error.status === 401) {
			this.setGate('signed_out', 'Sign in to Buzz to listen to this station.');
			return;
		}
		if (error instanceof RadioApiError && error.status === 403) {
			this.setGate('forbidden', 'This account doesn’t have access to the station.');
			return;
		}

		this.snapshot = null;
		this.connection = error instanceof RadioApiError && error.status === 404 ? 'unavailable' : 'error';
		this.connectionMessage =
			this.connection === 'unavailable'
				? 'Radio is unavailable right now.'
				: error instanceof RadioApiError && error.status === 503
				? 'The station is starting up. Try again in a moment.'
				: 'The station cannot be reached right now.';
	}

	private handleAuthFailure(error: unknown): void {
		if (error instanceof RadioApiError && error.status === 403) {
			this.setGate('forbidden', 'This account doesn’t have access to the station.');
			return;
		}
		this.setGate('signed_out', 'Sign in to Buzz to listen to this station.');
	}

	private setGate(state: 'signed_out' | 'forbidden', message: string): void {
		this.connectSeq += 1;
		this.closeStream();
		this.player.release();
		this.stopClock();
		this.clearRefreshTimer();
		this.api.setCsrfToken(null);
		this.snapshot = null;
		this.connection = state;
		this.connectionMessage = message;
		this.pendingVotes = [];
		this.pendingLikes.clear();
		this.pendingVoteIntents.clear();
		this.lastUpdatedMs = null;
		this.refreshAgain = false;
		this.restartAfterRefresh = false;
		this.degradeAfterRefresh = false;
		this.retryAttempt = 0;
		this.retryDelayMs = 0;
	}

	/* ---- mutations ------------------------------------------------------- */

	toggleLike(trackId = this.currentTrack?.id): void {
		const state = this.snapshot;
		if (!trackId || !state) return;
		if (this.pendingLikes.has(trackId)) return;

		const liked = state.me.likes.includes(trackId);
		const nextLiked = !liked;
		this.setTrackLiked(state, trackId, nextLiked);

		const pending = { liked: nextLiked, previousLiked: liked };
		this.pendingLikes.set(trackId, pending);
		void this.commitLike(trackId, pending);
	}

	private async commitLike(
		trackId: string,
		pending: { liked: boolean; previousLiked: boolean }
	): Promise<void> {
		const seq = this.connectSeq;
		try {
			const result = await this.api.setLike(trackId, pending.liked);
			if (seq !== this.connectSeq) return;
			const state = this.snapshot;
			if (state) {
				this.setTrackLiked(
					state,
					trackId,
					typeof result?.liked === 'boolean' ? result.liked : pending.liked
				);
			}
			this.announce(pending.liked ? 'Liked on Radio.' : 'Removed from Radio likes.');
		} catch (error) {
			if (seq !== this.connectSeq) return;
			if (this.snapshot) this.setTrackLiked(this.snapshot, trackId, pending.previousLiked);
			if (isAuthFailure(error)) {
				this.handleAuthFailure(error);
				return;
			}
			if (isCsrfFailure(error)) {
				this.announce('Your session check expired. Refreshing the station…');
				this.scheduleStateRefresh(0);
				return;
			}
			this.announce('Could not update your like. Try again.');
		} finally {
			if (this.pendingLikes.get(trackId) === pending) this.pendingLikes.delete(trackId);
		}
	}

	toggleVote(entryId: string): void {
		const state = this.snapshot;
		if (!state?.round) return;
		if (this.isVotePending(entryId)) return;

		const entry = state.round.entries.find((candidate) => candidate.id === entryId);
		if (!entry || entry.locked) {
			this.announce('The next track is already locked.');
			return;
		}

		const voting = !entry.votedByMe;
		if (voting && state.me.votes.length >= state.me.voteCap) {
			this.announce(`Vote cap reached. Withdraw one of your ${state.me.voteCap} votes first.`);
			return;
		}

		const previousVoteCount = entry.voteCount;
		const previousVotedByMe = entry.votedByMe;

		entry.votedByMe = voting;
		entry.voteCount = Math.max(0, entry.voteCount + (voting ? 1 : -1));
		state.me.votes = voting
			? [...state.me.votes, entry.id]
			: state.me.votes.filter((id) => id !== entry.id);

		this.pendingVotes = [...this.pendingVotes, entryId];
		this.pendingVoteIntents.set(entryId, voting);
		void this.commitVote(entryId, voting, {
			voteCount: previousVoteCount,
			votedByMe: previousVotedByMe,
			title: entry.track.title
		});
	}

	private async commitVote(
		entryId: string,
		active: boolean,
		previous: { voteCount: number; votedByMe: boolean; title: string }
	): Promise<void> {
		const seq = this.connectSeq;
		try {
			const result = await this.api.setVote(entryId, active);
			if (seq !== this.connectSeq) return;
			const state = this.snapshot;
			const entry = state?.round?.entries.find((item) => item.id === entryId);
			if (entry && result) {
				entry.voteCount = Math.max(0, result.voteCount);
				entry.votedByMe = result.active;
				if (typeof result.revision === 'number') entry.revision = result.revision;
			}
			if (state && result) {
				state.me.votes = result.active
					? state.me.votes.includes(entryId)
						? state.me.votes
						: [...state.me.votes, entryId]
					: state.me.votes.filter((id) => id !== entryId);
			}
			this.announce(
				active
					? `Vote added for ${previous.title}.`
					: `Vote withdrawn from ${previous.title}.`
			);
		} catch (error) {
			if (seq !== this.connectSeq) return;
			const state = this.snapshot;
			const entry = state?.round?.entries.find((item) => item.id === entryId);
			if (entry) {
				entry.votedByMe = previous.votedByMe;
				entry.voteCount = previous.voteCount;
			}
			if (state && entry) {
				state.me.votes = previous.votedByMe
					? [...new Set([...state.me.votes, entryId])]
					: state.me.votes.filter((id) => id !== entryId);
			}

			if (isAuthFailure(error)) {
				this.handleAuthFailure(error);
				return;
			}

			if (error instanceof RadioApiError && error.status === 409) {
				this.announce(this.voteConflictMessage(error.code));
				this.scheduleStateRefresh(0);
			} else if (isCsrfFailure(error)) {
				this.announce('Your session check expired. Refreshing the station…');
				this.scheduleStateRefresh(0);
			} else {
				this.announce('Could not save your vote. Try again.');
			}
		} finally {
			if (seq === this.connectSeq) {
				this.pendingVotes = this.pendingVotes.filter((id) => id !== entryId);
				this.pendingVoteIntents.delete(entryId);
			}
		}
	}

	private voteConflictMessage(code: string): string {
		switch (code) {
			case 'vote_cap':
				return 'Vote cap reached. Withdraw one of your votes first.';
			case 'round_closed':
				return 'Voting has closed for this round.';
			case 'vote_expired':
				return 'That vote expired. Refreshing the queue.';
			case 'stale_queue':
				return 'The queue changed. Refreshing the candidates.';
			default:
				return 'The vote was not accepted. Refreshing the queue.';
		}
	}

	/* ---- notices --------------------------------------------------------- */

	announce(message: string): void {
		this.notice = message;
		if (this.noticeTimer) clearTimeout(this.noticeTimer);
		this.noticeTimer = setTimeout(() => {
			this.notice = '';
		}, 4_000);
	}
}
