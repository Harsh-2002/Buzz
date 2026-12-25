import assert from 'node:assert/strict';
import { test } from 'node:test';
import { attachGuestAudio, type GuestAudioState } from '../src/lib/party/guest-audio.ts';
import { PartyAudioUnavailableError } from '../src/lib/party/audio.ts';
import type { PartyAudioStream, PartyGuestSnapshot } from '../src/lib/state/party.ts';

class TestAudio extends EventTarget {
	src = '';
	currentSrc = '';
	readyState = 0;
	duration = NaN;
	paused = true;
	ended = false;
	error = null;
	currentTime = 0;
	attempts: PromiseWithResolvers<void>[] = [];
	playError: Error | null = null;

	play() {
		if (this.playError) {
			const error = this.playError;
			this.playError = null;
			return Promise.reject(error);
		}
		this.paused = false;
		const attempt = Promise.withResolvers<void>();
		attempt.resolve();
		this.attempts.push(attempt);
		return attempt.promise;
	}

	pause() {
		this.paused = true;
	}

	getAttribute(name: string) {
		return name === 'src' && this.src ? this.src : null;
	}

	removeAttribute(name: string) {
		assert.equal(name, 'src');
		this.src = '';
	}

	load() {
		this.currentSrc = '';
		this.readyState = 0;
		this.duration = NaN;
		this.currentTime = 0;
		this.ended = false;
	}

	metadata(url = this.src, duration = 214) {
		this.currentSrc = url;
		this.readyState = 1;
		this.duration = duration;
		this.dispatchEvent(new Event('loadedmetadata'));
	}
}

const roomId = 'room-test';

function snapshot(
	revision: number,
	options: {
		playback?: Partial<PartyGuestSnapshot['playback']>;
		guestAudioEnabled?: boolean;
	} = {}
): PartyGuestSnapshot {
	const enabled = options.guestAudioEnabled ?? true;
	return {
		source: 'queue',
		radioListeningAllowed: false,
		permissions: { add: true, controlPlayback: true },
		id: roomId,
		name: 'Listening room',
		visibility: 'public',
		revision,
		you: 'mem_g',
		members: [
			{ id: 'mem_h', name: 'Alex', kind: 'member', host: true, online: true },
			{ id: 'mem_g', name: 'Sam', kind: 'guest', host: false, online: true }
		],
		limits: { members: 8, guests: 6, entries: 500 },
		entries: [
			{ id: 'a', title: 'Song A', artist: 'Artist A', durationMs: 214000 },
			{ id: 'b', title: 'Song B', artist: 'Artist B', durationMs: 180000 }
		],
		playback: {
			entryId: 'a',
			playing: true,
			positionMs: 4000,
			anchoredAt: '2026-12-09T09:00:00.000Z',
			serverTime: '2026-12-09T09:00:02.000Z',
			...options.playback
		},
		guestAudio: {
			enabled,
			mode: enabled ? 'room' : 'host',
			message: enabled ? 'You can listen on this phone.' : "Playing on the host's speaker."
		}
	};
}

function directPlan(entryId: string): PartyAudioStream {
	return {
		entryId,
		mode: 'direct',
		contentType: 'audio/mpeg',
		basePositionMs: 0,
		durationMs: 214000,
		streamUrl: `/api/v1/party/rooms/${roomId}/guest/entries/${entryId}/stream?formats=mp3&positionMs=0`
	};
}

async function flush(times = 4): Promise<void> {
	for (let index = 0; index < times; index += 1) await Promise.resolve();
}

function setup() {
	const audio = new TestAudio();
	const states: GuestAudioState[] = [];
	const resolutions: { entryId: string; positionMs: number }[] = [];
	const preloads: string[] = [];
	let now = 100;
	let unavailable = false;
	const controller = attachGuestAudio(audio as unknown as HTMLAudioElement, {
		roomId,
		now: () => now,
		preload: (url) => preloads.push(url),
		resolve: (entryId, positionMs) => {
			resolutions.push({ entryId, positionMs });
			if (unavailable) return Promise.reject(new PartyAudioUnavailableError());
			return Promise.resolve(directPlan(entryId));
		},
		onStateChange: (state) => states.push(state)
	});
	return {
		audio,
		controller,
		states,
		resolutions,
		preloads,
		setUnavailable: (value: boolean) => {
			unavailable = value;
		},
		tick: (elapsed: number) => {
			now += elapsed;
		},
		now: () => now
	};
}

test('guest audio aligns once at load and never corrects mid-stream', async () => {
	const env = setup();
	env.controller.update(snapshot(1), env.now());
	env.controller.listen();
	await flush();
	assert.equal(env.audio.src, directPlan('a').streamUrl);
	env.audio.metadata();
	// Anchor 4s in, snapshot already 2s old: the guest joins at 6s.
	assert.equal(env.audio.currentTime, 6);
	await flush();
	assert.equal(env.states.at(-1), 'playing');

	// The host seeks: the guest does not yank its position to follow.
	env.tick(3000);
	env.controller.update(snapshot(2, { playback: { positionMs: 60000 } }), env.now());
	await flush();
	assert.equal(env.audio.currentTime, 6, 'a mid-stream seek is not followed');
	env.controller.dispose();
});

test('guest audio preloads the next entry and switches on a track change', async () => {
	const env = setup();
	env.controller.update(snapshot(1), env.now());
	env.controller.listen();
	await flush(12);
	// While the first entry loads, the next is resolved and warmed once.
	assert.deepEqual(
		env.resolutions.map((item) => item.entryId),
		['a', 'b']
	);
	assert.deepEqual(env.preloads, [directPlan('b').streamUrl]);
	env.audio.metadata();
	await flush();

	env.controller.update(
		snapshot(2, { playback: { entryId: 'b', positionMs: 0 } }),
		env.now()
	);
	await flush();
	// The warmed plan is reused: no second resolve for entry b.
	assert.equal(env.resolutions.filter((item) => item.entryId === 'b').length, 1);
	assert.equal(env.audio.src, directPlan('b').streamUrl);
	env.audio.metadata();
	// The new entry aligns at its own anchor (0 + the snapshot's 2s age).
	assert.equal(env.audio.currentTime, 2);
	env.controller.dispose();
});

test('a host pause pauses the guest element and a resume plays it in place', async () => {
	const env = setup();
	env.controller.update(snapshot(1), env.now());
	env.controller.listen();
	await flush();
	env.audio.metadata();
	await flush();
	assert.equal(env.states.at(-1), 'playing');

	env.controller.update(snapshot(2, { playback: { playing: false } }), env.now());
	assert.equal(env.audio.paused, true);
	assert.equal(env.states.at(-1), 'paused');
	const attempts = env.audio.attempts.length;

	env.controller.update(snapshot(3, { playback: { playing: true } }), env.now());
	await flush();
	assert.equal(env.audio.attempts.length, attempts + 1, 'resume plays the same source');
	assert.equal(env.audio.currentTime, 6, 'resume does not re-align');
	env.controller.dispose();
});

test('guest audio stops when the host turns phone listening off', async () => {
	const env = setup();
	env.controller.update(snapshot(1), env.now());
	env.controller.listen();
	await flush();
	env.audio.metadata();
	await flush();
	assert.equal(env.states.at(-1), 'playing');

	env.controller.update(snapshot(2, { guestAudioEnabled: false }), env.now());
	assert.equal(env.audio.getAttribute('src'), null);
	assert.equal(env.states.at(-1), 'idle');
	env.controller.dispose();
});

test('a blocked play waits for the next tap, and unavailable can be retried', async () => {
	const env = setup();
	env.audio.playError = Object.assign(new Error('blocked'), { name: 'NotAllowedError' });
	env.controller.update(snapshot(1), env.now());
	env.controller.listen();
	await flush();
	env.audio.metadata();
	await flush();
	assert.equal(env.states.at(-1), 'blocked');

	env.controller.listen();
	await flush();
	assert.equal(env.states.at(-1), 'playing');
	env.controller.dispose();

	const second = setup();
	second.setUnavailable(true);
	second.controller.update(snapshot(1), second.now());
	second.controller.listen();
	await flush();
	assert.equal(second.states.at(-1), 'unavailable');
	second.setUnavailable(false);
	second.controller.listen();
	await flush();
	assert.equal(second.audio.src, directPlan('a').streamUrl);
	second.controller.dispose();
});
