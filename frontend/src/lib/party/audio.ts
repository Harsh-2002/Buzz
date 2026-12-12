import {
	roomPosition,
	type PartyAudioMode,
	type PartyAudioStream,
	type PartyPlayback,
	type PartySnapshot
} from '../state/party.ts';

export type PartyAudioState =
	| 'idle'
	| 'waiting'
	| 'loading'
	| 'playing'
	| 'blocked'
	| 'unavailable'
	| 'missing'
	| 'error';

export interface PartyAudioTiming {
	/** performance.now() when the snapshot response arrived. */
	receivedAt: number;
	/** True for fresh server state; false for an unconfirmed or stale reply. */
	live: boolean;
}

export interface PartyAudioEnd {
	roomId: string;
	entryId: string;
	revision: number;
}

/** A 415 for this member only; the room keeps playing for everyone else. */
export class PartyAudioUnavailableError extends Error {
	constructor(message = 'This song can’t play on this device.') {
		super(message);
		this.name = 'PartyAudioUnavailableError';
	}
}

export interface PartyAudioController {
	update(snapshot: PartySnapshot, timing: PartyAudioTiming): void;
	/** A revision is being refreshed; existing audio can continue. */
	markStale(): void;
	/** The event connection was lost. Hold audio until a fresh live update. */
	disconnect(): void;
	/** Call directly from the listener's gesture, including after a blocked play. */
	listen(): void;
	pause(): void;
	/** End the lease before allowing any other owner to access the element. */
	dispose(): void;
}

interface SnapshotAt {
	snapshot: PartySnapshot;
	receivedAt: number;
}

interface PartySource {
	entryId: string;
	mode: PartyAudioMode;
	path: string;
	basePositionMs: number;
	needsAlignment: boolean;
	playAttempt: object | null;
	started: boolean;
	loading: AbortController | null;
	generation: number;
}

function sameAnchor(left: PartyPlayback, right: PartyPlayback): boolean {
	return left.entryId === right.entryId && left.anchoredAt === right.anchoredAt &&
		left.positionMs === right.positionMs && left.playing === right.playing;
}

function currentTrackVisible(snapshot: PartySnapshot): boolean {
	return !!snapshot.entries.find((entry) => entry.id === snapshot.playback.entryId)?.track;
}

function trackDuration(snapshot: PartySnapshot): number | undefined {
	const duration = snapshot.entries.find((entry) => entry.id === snapshot.playback.entryId)?.track?.durationMs;
	return duration && duration > 0 ? duration : undefined;
}

/**
 * Use an audio element leased from the personal player and cleared first. The
 * personal player must ignore this element's play/pause/timeupdate/ended/error
 * events for the whole lease; dropping only its element reference is not
 * enough. The caller owns the lease, snapshot transport, and the revision-
 * checked `ended` hint issued from onEnded. This adapter never makes a
 * personal playback, report, or history request.
 *
 * Direct streams are seekable and are aligned by currentTime. Progressive
 * streams have no byte-range contract, so every join, seek, pause/resume, or
 * reconnect resolves a fresh per-member plan and reloads at the projected
 * offset. At most one resolve/reload is in flight.
 */
export function attachPartyAudio(
	audio: HTMLAudioElement,
	options: {
		roomId: string;
		/** Resolve the member's direct or progressive stream at a position. */
		resolve: (entryId: string, positionMs: number, signal: AbortSignal) => Promise<PartyAudioStream>;
		onStateChange?: (state: PartyAudioState) => void;
		/**
		 * At most once per live authoritative anchor, for any listener: the
		 * local stream reached its end, so the caller may send the room an
		 * `ended` hint. Return false when the caller could not take
		 * responsibility for the end; the report is offered again on the
		 * next live snapshot. `onHostEnded` is the older name for the same
		 * callback and is still accepted.
		 */
		onEnded?: (end: PartyAudioEnd) => boolean | void;
		onHostEnded?: (end: PartyAudioEnd) => boolean | void;
		/** Monotonic clock override for tests; defaults to performance.now. */
		now?: () => number;
	}
): PartyAudioController {
	const now = options.now ?? (() => performance.now());
	let latest: SnapshotAt | null = null;
	let authoritative: SnapshotAt | null = null;
	let source: PartySource | null = null;
	let live = false;
	let disconnectedAt = -Infinity;
	let listening = false;
	let blocked = false;
	let failedEntry: string | null = null;
	let disposed = false;
	let pendingEnd: PartyPlayback | null = null;
	let reportedEnd: PartyPlayback | null = null;
	let state: PartyAudioState = 'idle';

	function setState(next: PartyAudioState): void {
		if (state === next) return;
		state = next;
		options.onStateChange?.(next);
	}

	function projectedPosition(): number {
		if (!authoritative) return 0;
		const { snapshot, receivedAt } = authoritative;
		const elapsed = Math.max(0, now() - receivedAt);
		return roomPosition(snapshot.playback, elapsed, trackDuration(snapshot));
	}

	function stopPlaying(current: PartySource): void {
		current.playAttempt = null;
		current.started = false;
		audio.pause();
	}

	function clearSource(): void {
		if (!source) return;
		source.loading?.abort();
		stopPlaying(source);
		source = null;
		audio.removeAttribute('src');
		audio.load();
	}

	function currentResource(current: PartySource): boolean {
		return source === current && audio.getAttribute('src') === current.path &&
			audio.currentSrc === audio.src;
	}

	function align(current: PartySource): boolean {
		if (!authoritative || !current.needsAlignment || !currentResource(current) ||
			audio.readyState < 1) return true;
		const projected = projectedPosition();
		const relative = Math.max(0, projected - current.basePositionMs) / 1000;
		const unbounded = current.mode === 'progressive' ? relative : projected / 1000;
		const position = Math.min(unbounded, Number.isFinite(audio.duration) ? audio.duration : Infinity);
		current.needsAlignment = false;
		if (audio.currentTime !== position) audio.currentTime = position;
		if (position < audio.duration || !Number.isFinite(audio.duration)) return true;
		stopPlaying(current);
		setState('waiting');
		return false;
	}

	function fail(current: PartySource, autoplayBlocked = false): void {
		blocked = autoplayBlocked;
		failedEntry = autoplayBlocked ? null : current.entryId;
		pendingEnd = null;
		clearSource();
		setState(autoplayBlocked ? 'blocked' : 'error');
	}

	function play(current: PartySource): void {
		if (current.playAttempt || !audio.paused || !current.path) return;
		const attempt = {};
		current.playAttempt = attempt;
		// Invoke play in the gesture itself if possible. Metadata is aligned
		// before samples are ready, including when the range response is slow.
		const playing = audio.play();
		setState('loading');
		void playing.then(
			() => {
				if (source !== current || current.playAttempt !== attempt) return;
				current.playAttempt = null;
				if (audio.ended) {
					// A short remaining track can end before play() resolves. The
					// resolved promise still proves this source started.
					if (!current.needsAlignment) {
						current.started = true;
						finishEnded(current);
					}
					return;
				}
				if (!audio.paused) {
					current.started = true;
					setState('playing');
				}
			},
			(error: unknown) => {
				if (source !== current || current.playAttempt !== attempt) return;
				fail(current, error instanceof Error && error.name === 'NotAllowedError');
			}
		);
	}

	function startLoad(current: PartySource): void {
		if (!authoritative) return;
		const position = projectedPosition();
		stopPlaying(current);
		current.loading?.abort();
		const controller = new AbortController();
		current.loading = controller;
		const generation = ++current.generation;
		current.path = '';
		current.basePositionMs = 0;
		current.needsAlignment = true;
		audio.removeAttribute('src');
		audio.load();
		setState('loading');
		void Promise.resolve()
			.then(() => options.resolve(current.entryId, position, controller.signal))
			.then(
				(plan) => {
					if (source !== current || current.generation !== generation || controller.signal.aborted) return;
					current.loading = null;
					current.mode = plan.mode;
					current.path = plan.streamUrl;
					current.basePositionMs = plan.mode === 'progressive' ? plan.basePositionMs : 0;
					current.needsAlignment = true;
					audio.src = plan.streamUrl;
					audio.load();
					if (!authoritative) return;
					if (!authoritative.snapshot.playback.playing) {
						setState('waiting');
						return;
					}
					if (!align(current)) return;
					play(current);
				},
				(error: unknown) => {
					if (source !== current || current.generation !== generation || controller.signal.aborted) return;
					current.loading = null;
					if (error instanceof PartyAudioUnavailableError) {
						failedEntry = current.entryId;
						pendingEnd = null;
						clearSource();
						setState('unavailable');
						return;
					}
					fail(current);
				}
			);
	}

	function reportEnd(): void {
		if (!live || !source || !authoritative || !pendingEnd || !audio.ended ||
			!currentResource(source)) return;
		const { snapshot } = authoritative;
		if (!snapshot.playback.playing ||
			source.entryId !== snapshot.playback.entryId ||
			!sameAnchor(pendingEnd, snapshot.playback) ||
			(reportedEnd && sameAnchor(reportedEnd, snapshot.playback))) return;
		let accepted: boolean | void = true;
		try {
			accepted = (options.onEnded ?? options.onHostEnded)?.({
				roomId: snapshot.id,
				entryId: source.entryId,
				revision: snapshot.revision
			});
		} catch {
			accepted = false;
		}
		// The caller owns retries after it accepts the end. A decline means it
		// could not act for this anchor, so keep the report eligible.
		if (accepted === false) return;
		reportedEnd = pendingEnd;
	}

	function finishEnded(current: PartySource): void {
		if (source !== current || !current.started) return;
		current.started = false;
		// Any listener may hint the end; the server confirms or refuses it
		// against the room anchor, so a stale local end is harmless.
		pendingEnd = authoritative?.snapshot.playback ?? null;
		setState('waiting');
		reportEnd();
	}

	function reconcile(alignmentNeeded: boolean): void {
		if (!authoritative || !live) {
			setState('waiting');
			return;
		}
		const { snapshot } = authoritative;
		const { entryId, playing } = snapshot.playback;
		if (!entryId || !currentTrackVisible(snapshot)) {
			pendingEnd = null;
			clearSource();
			setState(entryId ? 'missing' : 'waiting');
			return;
		}
		if (source && source.entryId !== entryId) clearSource();
		if (!playing && !source) {
			setState('waiting');
			return;
		}
		if (blocked || failedEntry === entryId) {
			setState(blocked ? 'blocked' : 'error');
			return;
		}
		if (!source) {
			if (!playing) {
				setState('waiting');
				return;
			}
			source = {
				entryId, mode: 'direct', path: '', basePositionMs: 0, needsAlignment: true,
				playAttempt: null, started: false, loading: null, generation: 0
			};
			startLoad(source);
			return;
		}
		const current = source;
		if (!playing) {
			stopPlaying(current);
			current.needsAlignment ||= alignmentNeeded;
			align(current);
			setState('waiting');
			return;
		}
		if (!current.path) {
			if (current.loading) {
				// The projected offset moved while a plan was in flight. Direct
				// plans are position-independent; progressive encodes are not.
				if (current.mode === 'progressive' || alignmentNeeded) startLoad(current);
				return;
			}
			startLoad(current);
			return;
		}
		if (current.mode === 'progressive') {
			// Every live anchor change restarts the encoder at the projected
			// position. Queue-only revisions never reach here.
			startLoad(current);
			return;
		}
		current.needsAlignment ||= alignmentNeeded;
		if (!align(current)) return;
		play(current);
	}

	function onMetadata(): void {
		if (source && listening && currentResource(source)) align(source);
	}

	function onError(): void {
		if (source && audio.error && currentResource(source)) fail(source);
	}

	function onEnded(): void {
		if (!source || !listening || !authoritative?.snapshot.playback.playing ||
			source.needsAlignment || !audio.ended || !currentResource(source)) return;
		finishEnded(source);
	}

	audio.addEventListener('loadedmetadata', onMetadata);
	audio.addEventListener('error', onError);
	audio.addEventListener('ended', onEnded);

	return {
		update(snapshot, timing) {
			if (disposed || snapshot.id !== options.roomId || timing.receivedAt < disconnectedAt) return;
			if (latest && (snapshot.revision < latest.snapshot.revision ||
				(snapshot.revision === latest.snapshot.revision && timing.receivedAt < latest.receivedAt))) return;
			latest = { snapshot, receivedAt: timing.receivedAt };
			live = timing.live;
			if (!live) return;
			const previous = authoritative?.snapshot;
			authoritative = latest;
			const anchorChanged = !previous || !sameAnchor(previous.playback, snapshot.playback);
			const visibilityChanged = !!previous && currentTrackVisible(previous) !== currentTrackVisible(snapshot);
			if (anchorChanged) pendingEnd = null;
			if (listening && (anchorChanged || visibilityChanged)) reconcile(anchorChanged);
			reportEnd();
		},
		markStale() {
			live = false;
		},
		disconnect() {
			if (disposed) return;
			live = false;
			disconnectedAt = now();
			authoritative = null;
			pendingEnd = null;
			failedEntry = null;
			clearSource();
			if (listening && !blocked) setState('waiting');
		},
		listen() {
			if (disposed) return;
			if (listening && (state === 'playing' || state === 'loading')) return;
			listening = true;
			blocked = false;
			failedEntry = null;
			pendingEnd = null;
			reconcile(true);
		},
		pause() {
			if (disposed) return;
			listening = false;
			blocked = false;
			pendingEnd = null;
			clearSource();
			setState('idle');
		},
		dispose() {
			if (disposed) return;
			disposed = true;
			clearSource();
			audio.removeEventListener('loadedmetadata', onMetadata);
			audio.removeEventListener('error', onError);
			audio.removeEventListener('ended', onEnded);
			setState('idle');
		}
	};
}
