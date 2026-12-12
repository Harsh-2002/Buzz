import {
	roomPosition,
	type PartyAudioStream,
	type PartyGuestSnapshot
} from '../state/party.ts';
import { PartyAudioUnavailableError } from './audio.ts';

export type GuestAudioState =
	| 'idle'
	| 'waiting'
	| 'loading'
	| 'playing'
	| 'paused'
	| 'blocked'
	| 'unavailable'
	| 'error';

export interface GuestAudioEnd {
	roomId: string;
	entryId: string;
	revision: number;
}

export interface GuestAudioController {
	/** A fresh guest snapshot; receivedAt is performance.now() at accept time. */
	update(snapshot: PartyGuestSnapshot, receivedAt: number): void;
	/** Call from the guest's tap: start, or retry after blocked/error. */
	listen(): void;
	/** The guest stopped listening: clear the source and go idle. */
	stop(): void;
	dispose(): void;
}

interface GuestSnapshotAt {
	snapshot: PartyGuestSnapshot;
	receivedAt: number;
}

interface GuestSource {
	entryId: string;
	mode: 'direct' | 'progressive';
	path: string;
	basePositionMs: number;
	needsAlignment: boolean;
	playAttempt: object | null;
	started: boolean;
	loading: AbortController | null;
	generation: number;
}

/**
 * Phone listening for a guest, through this service. Deliberately simpler
 * than the member controller: alignment happens once when a source loads
 * (at the tap, and again on a track change) and is never corrected
 * mid-stream, so a host seek does not yank the guest's position. A host
 * pause pauses the element and a host resume plays it again from the same
 * place, because the room clock froze with it. The next entry's plan is
 * resolved and warmed with a HEAD while the current one plays.
 */
export function attachGuestAudio(
	audio: HTMLAudioElement,
	options: {
		roomId: string;
		resolve: (entryId: string, positionMs: number, signal: AbortSignal) => Promise<PartyAudioStream>;
		onStateChange?: (state: GuestAudioState) => void;
		/**
		 * The local stream reached the end of the room's current entry. Any
		 * listener may offer this hint; the server confirms it against the
		 * room anchor (and would have advanced on its own timer anyway).
		 */
		onEnded?: (end: GuestAudioEnd) => void;
		/** Warm a resolved next-entry stream. Defaults to a HEAD fetch. */
		preload?: (streamUrl: string) => void;
		/** Monotonic clock override for tests; defaults to performance.now. */
		now?: () => number;
	}
): GuestAudioController {
	const now = options.now ?? (() => performance.now());
	const preload =
		options.preload ??
		((streamUrl: string) => {
			if (typeof fetch === 'function') void fetch(streamUrl, { method: 'HEAD' }).catch(() => {});
		});
	let latest: GuestSnapshotAt | null = null;
	let source: GuestSource | null = null;
	let listening = false;
	let blocked = false;
	let failedEntry: string | null = null;
	let failedState: 'unavailable' | 'error' | null = null;
	let disposed = false;
	let state: GuestAudioState = 'idle';
	let preloaded: { entryId: string; plan: PartyAudioStream } | null = null;
	let preloadAbort: AbortController | null = null;

	function setState(next: GuestAudioState): void {
		if (state === next) return;
		state = next;
		options.onStateChange?.(next);
	}

	function currentEntry() {
		const snapshot = latest?.snapshot;
		if (!snapshot) return null;
		return snapshot.entries.find((entry) => entry.id === snapshot.playback.entryId) ?? null;
	}

	function projectedPosition(): number {
		if (!latest) return 0;
		const elapsed = Math.max(0, now() - latest.receivedAt);
		return roomPosition(latest.snapshot.playback, elapsed, currentEntry()?.durationMs);
	}

	function updateMediaSession(): void {
		if (typeof navigator === 'undefined' || !('mediaSession' in navigator)) return;
		const entry = currentEntry();
		try {
			navigator.mediaSession.metadata = entry
				? new MediaMetadata({
						title: entry.title,
						artist: entry.artist ?? undefined
					})
				: null;
		} catch {
			// Media Session is a nicety; never break playback for it.
		}
	}

	function clearSource(): void {
		if (!source) return;
		source.loading?.abort();
		source.playAttempt = null;
		audio.pause();
		source = null;
		audio.removeAttribute('src');
		audio.load();
	}

	function currentResource(candidate: GuestSource): boolean {
		return source === candidate && audio.getAttribute('src') === candidate.path &&
			audio.currentSrc === audio.src;
	}

	function align(candidate: GuestSource): boolean {
		if (!candidate.needsAlignment || !currentResource(candidate) || audio.readyState < 1) return true;
		const projected = projectedPosition();
		const relative = candidate.mode === 'progressive'
			? Math.max(0, projected - candidate.basePositionMs) / 1000
			: projected / 1000;
		const position = Math.min(relative, Number.isFinite(audio.duration) ? audio.duration : Infinity);
		candidate.needsAlignment = false;
		if (audio.currentTime !== position) audio.currentTime = position;
		return true;
	}

	function fail(candidate: GuestSource, nextState: 'unavailable' | 'error'): void {
		failedEntry = candidate.entryId;
		failedState = nextState;
		blocked = false;
		clearSource();
		setState(nextState);
	}

	function play(candidate: GuestSource): void {
		if (candidate.playAttempt || !audio.paused || !candidate.path) return;
		const attempt = {};
		candidate.playAttempt = attempt;
		const playing = audio.play();
		setState('loading');
		void playing.then(
			() => {
				if (source !== candidate || candidate.playAttempt !== attempt) return;
				candidate.playAttempt = null;
				if (audio.ended && candidate.started) {
					finishEnded(candidate);
					return;
				}
				if (!audio.paused) {
					candidate.started = true;
					setState('playing');
				}
			},
			(error: unknown) => {
				if (source !== candidate || candidate.playAttempt !== attempt) return;
				candidate.playAttempt = null;
				if (error instanceof Error && error.name === 'NotAllowedError') {
					blocked = true;
					setState('blocked');
				} else {
					fail(candidate, 'error');
				}
			}
		);
	}

	function preloadNext(currentEntryId: string): void {
		const snapshot = latest?.snapshot;
		if (!snapshot || preloaded?.entryId === currentEntryId) return;
		const index = snapshot.entries.findIndex((entry) => entry.id === currentEntryId);
		const next = index >= 0 ? snapshot.entries[index + 1] : undefined;
		if (!next || next.id === failedEntry) return;
		preloadAbort?.abort();
		const controller = new AbortController();
		preloadAbort = controller;
		void Promise.resolve()
			.then(() => options.resolve(next.id, 0, controller.signal))
			.then(
				(plan) => {
					if (disposed || controller.signal.aborted) return;
					preloaded = { entryId: next.id, plan };
					preload(plan.streamUrl);
				},
				() => {
					// Preload is an optimisation; the track change resolves again.
				}
			);
	}

	function load(entryId: string): void {
		if (!latest) return;
		audio.pause();
		source?.loading?.abort();
		const candidate: GuestSource = {
			entryId, mode: 'direct', path: '', basePositionMs: 0, needsAlignment: true,
			playAttempt: null, started: false, loading: null, generation: 0
		};
		source = candidate;
		const generation = ++candidate.generation;
		const position = projectedPosition();
		const warm = preloaded?.entryId === entryId ? preloaded.plan : null;
		// A warmed progressive plan was resolved at 0; reuse it only near the
		// start of the entry, otherwise resolve at the projected offset.
		const usable = warm && (warm.mode !== 'progressive' || position < 2000);
		if (preloaded?.entryId === entryId) preloaded = null;
		let planPromise: Promise<PartyAudioStream>;
		if (usable) {
			planPromise = Promise.resolve(warm);
		} else {
			const controller = new AbortController();
			candidate.loading = controller;
			planPromise = Promise.resolve().then(() =>
				options.resolve(entryId, position, controller.signal)
			);
		}
		audio.removeAttribute('src');
		audio.load();
		setState('loading');
		void planPromise.then(
			(plan) => {
				if (source !== candidate || candidate.generation !== generation) return;
				candidate.loading = null;
				candidate.mode = plan.mode;
				candidate.path = plan.streamUrl;
				candidate.basePositionMs = plan.mode === 'progressive' ? plan.basePositionMs : 0;
				candidate.needsAlignment = true;
				audio.src = plan.streamUrl;
				audio.load();
				updateMediaSession();
				preloadNext(entryId);
				if (!latest?.snapshot.playback.playing) {
					setState('paused');
					return;
				}
				align(candidate);
				play(candidate);
			},
			(error: unknown) => {
				if (source !== candidate || candidate.generation !== generation) return;
				candidate.loading = null;
				if (error instanceof PartyAudioUnavailableError) {
					fail(candidate, 'unavailable');
				} else {
					fail(candidate, 'error');
				}
			}
		);
	}

	function reconcile(): void {
		if (!latest || !listening) return;
		const { snapshot } = latest;
		if (!snapshot.guestAudio.enabled) {
			clearSource();
			setState('idle');
			return;
		}
		const { entryId, playing } = snapshot.playback;
		if (!entryId) {
			clearSource();
			setState('waiting');
			return;
		}
		if (failedEntry === entryId && failedState) {
			setState(failedState);
			return;
		}
		if (source && source.entryId !== entryId) clearSource();
		if (!playing) {
			if (source) {
				if (!audio.paused) audio.pause();
				setState('paused');
			} else {
				setState('waiting');
			}
			return;
		}
		if (!source) {
			load(entryId);
			return;
		}
		const candidate = source;
		if (!candidate.path) {
			if (!candidate.loading) load(entryId);
			return;
		}
		if (!audio.paused || candidate.playAttempt) return;
		if (blocked) {
			setState('blocked');
			return;
		}
		play(candidate);
	}

	function onMetadata(): void {
		if (source && listening && currentResource(source)) align(source);
	}

	function onError(): void {
		if (!source || !audio.error || !currentResource(source)) return;
		// A switch to the next entry replaces src/load first; a stale error
		// from the old resource must not fail the new one.
		if (!source.path) return;
		fail(source, 'error');
	}

	function finishEnded(candidate: GuestSource): void {
		if (source !== candidate || !candidate.started) return;
		candidate.started = false;
		const snapshot = latest?.snapshot;
		const hint =
			snapshot && snapshot.playback.playing && snapshot.playback.entryId === candidate.entryId
				? { roomId: snapshot.id, entryId: candidate.entryId, revision: snapshot.revision }
				: null;
		clearSource();
		setState('waiting');
		if (hint) {
			try {
				options.onEnded?.(hint);
			} catch {
				// The server's own timer advances the room regardless.
			}
		}
	}

	function onEnded(): void {
		if (!source || !listening) return;
		// Only a stream that actually played can end the entry; an aligned
		// but never-started source (blocked autoplay) says nothing.
		if (!source.started && !audio.ended) return;
		if (source.needsAlignment) return;
		finishEnded(source);
	}

	function onPlayAction(): void {
		if (!disposed) api.listen();
	}

	function onPauseAction(): void {
		if (disposed) return;
		audio.pause();
		setState(source ? 'paused' : 'waiting');
	}

	audio.addEventListener('loadedmetadata', onMetadata);
	audio.addEventListener('error', onError);
	audio.addEventListener('ended', onEnded);
	if (typeof navigator !== 'undefined' && 'mediaSession' in navigator) {
		try {
			navigator.mediaSession.setActionHandler('play', onPlayAction);
			navigator.mediaSession.setActionHandler('pause', onPauseAction);
		} catch {
			// Unsupported action names never break playback.
		}
	}

	const api: GuestAudioController = {
		update(snapshot, receivedAt) {
			if (disposed || snapshot.id !== options.roomId) return;
			if (latest && snapshot.revision < latest.snapshot.revision) return;
			latest = { snapshot, receivedAt };
			if (preloaded) {
				const ids = new Set(snapshot.entries.map((entry) => entry.id));
				if (!ids.has(preloaded.entryId)) preloaded = null;
			}
			reconcile();
		},
		listen() {
			if (disposed) return;
			listening = true;
			blocked = false;
			failedEntry = null;
			failedState = null;
			reconcile();
			// A loaded but paused source (blocked, or held by the host) needs
			// an explicit play from this gesture when the room is playing.
			if (source?.path && latest?.snapshot.playback.playing && audio.paused && !source.playAttempt) {
				align(source);
				play(source);
			}
		},
		stop() {
			if (disposed) return;
			listening = false;
			blocked = false;
			failedEntry = null;
			failedState = null;
			preloadAbort?.abort();
			preloadAbort = null;
			preloaded = null;
			source?.loading?.abort();
			clearSource();
			setState('idle');
		},
		dispose() {
			if (disposed) return;
			disposed = true;
			listening = false;
			preloadAbort?.abort();
			clearSource();
			audio.removeEventListener('loadedmetadata', onMetadata);
			audio.removeEventListener('error', onError);
			audio.removeEventListener('ended', onEnded);
			if (typeof navigator !== 'undefined' && 'mediaSession' in navigator) {
				try {
					navigator.mediaSession.setActionHandler('play', null);
					navigator.mediaSession.setActionHandler('pause', null);
					navigator.mediaSession.metadata = null;
				} catch {
					// Ignore: another surface may own the session now.
				}
			}
			setState('idle');
		}
	};
	return api;
}
