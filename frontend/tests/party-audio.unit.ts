import assert from 'node:assert/strict';
import { test } from 'node:test';
import {
	attachPartyAudio,
	PartyAudioUnavailableError,
	type PartyAudioEnd,
	type PartyAudioState
} from '../src/lib/party/audio.ts';
import type { PartyAudioStream, PartySnapshot } from '../src/lib/state/party.ts';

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

	play() {
		this.paused = false;
		const attempt = Promise.withResolvers<void>();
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

	metadata(url = this.src, duration = 90) {
		this.currentSrc = url;
		this.readyState = 1;
		this.duration = duration;
		this.dispatchEvent(new Event('loadedmetadata'));
	}

	end() {
		this.ended = true;
		this.paused = true;
		this.dispatchEvent(new Event('ended'));
	}
}

const roomId = 'test room';
const track = {} as NonNullable<PartySnapshot['entries'][number]['track']>;
const roomURL = `/api/v1/party/rooms/${encodeURIComponent(roomId)}/entries`;

function snapshot(revision: number, playback: Partial<PartySnapshot['playback']> = {}): PartySnapshot {
	return {
		source: 'queue',
		radioListeningAllowed: false,
		context: null,
		id: roomId,
		name: 'Test room',
		visibility: 'private',
		revision,
		host: true,
		you: 'member-a',
		members: [{ id: 'member-a', name: 'Demo A', host: true, online: true, kind: 'member' }],
		settings: { membersCanAdd: true, membersCanControl: true, guestAudio: false },
		limits: { members: 8, entries: 500 },
		entries: [
			{ id: 'a', addedBy: 'member-a', addedByName: 'Demo A', track },
			{ id: 'b', addedBy: 'member-a', addedByName: 'Demo A', track },
			{ id: 'hidden', addedBy: null, addedByName: 'Demo B', track: null }
		],
		playback: {
			entryId: 'a',
			playing: true,
			positionMs: 4000,
			anchoredAt: '2026-12-09T09:00:00.000Z',
			serverTime: '2026-12-09T09:00:02.000Z',
			...playback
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
		streamUrl: `${roomURL}/${entryId}/stream?formats=mp3&positionMs=0`
	};
}

function progressivePlan(entryId: string, basePositionMs: number, positionMs: number): PartyAudioStream {
	return {
		entryId,
		mode: 'progressive',
		contentType: 'audio/mpeg',
		basePositionMs,
		durationMs: 214000,
		streamUrl: `${roomURL}/${entryId}/stream?formats=mp3&positionMs=${positionMs}`
	};
}

async function flush(times = 3): Promise<void> {
	for (let index = 0; index < times; index += 1) await Promise.resolve();
}

function setup(options: { acceptEnd?: () => boolean } = {}) {
	const audio = new TestAudio();
	const states: PartyAudioState[] = [];
	const ends: PartyAudioEnd[] = [];
	const resolutions: { entryId: string; positionMs: number; signal: AbortSignal }[] = [];
	const signals: AbortSignal[] = [];
	let now = 100;
	let next: (entryId: string, positionMs: number) => PartyAudioStream | Promise<PartyAudioStream> =
		(entryId) => directPlan(entryId);
	const controller = attachPartyAudio(audio as unknown as HTMLAudioElement, {
		roomId,
		now: () => now,
		resolve: (entryId, positionMs, signal) => {
			resolutions.push({ entryId, positionMs, signal });
			signals.push(signal);
			return Promise.resolve(next(entryId, positionMs));
		},
		onStateChange: (state) => states.push(state),
		onHostEnded: (end) => {
			ends.push(end);
			return options.acceptEnd?.() ?? true;
		}
	});
	return {
		audio,
		controller,
		states,
		ends,
		resolutions,
		signals,
		plan: (resolve: typeof next) => {
			next = resolve;
		},
		tick: (elapsed: number) => {
			now += elapsed;
		},
		update: (room: PartySnapshot, live = true, receivedAt = now) =>
			controller.update(room, { live, receivedAt })
	};
}

test('explicit listen projects across metadata delay; queue and older responses leave audio alone', async () => {
	const { audio, controller, tick, update, states, resolutions } = setup();
	update(snapshot(5), false);
	controller.listen();
	await flush();
	assert.equal(audio.getAttribute('src'), null);
	update(snapshot(5));
	await flush();
	assert.equal(audio.getAttribute('src'), `${roomURL}/a/stream?formats=mp3&positionMs=0`);
	assert.deepEqual(resolutions.map((item) => item.entryId), ['a']);
	assert.equal(audio.attempts.length, 1);
	tick(2500);
	audio.metadata();
	assert.equal(audio.currentTime, 8.5);
	audio.attempts[0].resolve();
	await audio.attempts[0].promise;
	assert.equal(states.at(-1), 'playing');

	controller.markStale();
	update(snapshot(6, { serverTime: '2026-12-09T09:00:05.000Z' }));
	update(snapshot(5, { entryId: 'b' }));
	update(snapshot(6, { entryId: 'b' }), false, 100);
	await flush();
	assert.equal(audio.currentTime, 8.5);
	assert.equal(audio.attempts.length, 1);
	assert.ok(audio.src.includes('/a/stream'));

	update(snapshot(7, { positionMs: 17000, playing: false }));
	assert.equal(audio.currentTime, 17);
	assert.equal(audio.paused, true);
	update(snapshot(8, { positionMs: 17000 }));
	await flush();
	assert.equal(audio.currentTime, 19);
	assert.equal(audio.attempts.length, 2);
});

test('reconnect requires a fresh live snapshot and follows the same entry at its new time', async () => {
	const { audio, controller, tick, update } = setup();
	update(snapshot(1));
	await flush();
	assert.equal(audio.src, '');
	controller.listen();
	await flush();
	audio.metadata();
	assert.equal(audio.currentTime, 6);
	tick(1000);
	controller.disconnect();
	assert.equal(audio.src, '');
	update(snapshot(1), true, 100);
	update(snapshot(1), false);
	await flush();
	assert.equal(audio.src, '');
	tick(2000);
	update(snapshot(1, { serverTime: '2026-12-09T09:00:05.000Z' }));
	await flush();
	audio.metadata();
	assert.equal(audio.currentTime, 9);
	controller.pause();
	controller.disconnect();
	update(snapshot(2, { entryId: 'b' }));
	await flush();
	assert.equal(audio.src, '');
	assert.equal(audio.attempts.length, 2);
});

test('late metadata and play results cannot act on a replaced or returned lease', async () => {
	const { audio, controller, update, states, ends } = setup();
	update(snapshot(1));
	await flush();
	controller.listen();
	await flush();
	const older = audio.src;
	update(snapshot(2, { entryId: 'b', positionMs: 15000 }));
	await flush();
	audio.metadata(older);
	assert.equal(audio.currentTime, 0);
	audio.metadata();
	assert.equal(audio.currentTime, 17);
	audio.attempts[0].reject(new DOMException('blocked', 'NotAllowedError'));
	await assert.rejects(audio.attempts[0].promise);
	assert.equal(states.at(-1), 'loading');
	assert.ok(audio.src.includes('/b/stream'));

	controller.dispose();
	audio.src = '/personal-stream';
	audio.paused = false;
	audio.attempts[1].resolve();
	await audio.attempts[1].promise;
	audio.metadata();
	audio.end();
	assert.equal(audio.src, '/personal-stream');
	assert.equal(audio.currentTime, 0);
	assert.equal(states.at(-1), 'idle');
	assert.deepEqual(ends, []);
});

test('autoplay denial waits for another gesture; hidden tracks and 415 stay distinct', async () => {
	const { audio, controller, update, states, plan } = setup();
	update(snapshot(1));
	await flush();
	controller.listen();
	await flush();
	audio.attempts[0].reject(new DOMException('blocked', 'NotAllowedError'));
	await assert.rejects(audio.attempts[0].promise);
	assert.equal(states.at(-1), 'blocked');
	assert.equal(audio.src, '');
	update(snapshot(2, { entryId: 'b' }));
	await flush();
	assert.equal(audio.attempts.length, 1);
	controller.listen();
	await flush();
	assert.ok(audio.src.includes('/b/stream'));
	assert.equal(audio.attempts.length, 2);
	update(snapshot(3, { entryId: 'hidden' }));
	assert.equal(states.at(-1), 'missing');
	assert.equal(audio.src, '');

	plan(() => {
		throw new PartyAudioUnavailableError();
	});
	update(snapshot(4));
	await flush();
	assert.equal(states.at(-1), 'unavailable');
	assert.equal(audio.src, '');
	assert.equal(audio.attempts.length, 2);
	plan((entryId) => directPlan(entryId));
	controller.listen();
	await flush();
	assert.equal(audio.attempts.length, 3);
});

test('host ended waits for reconciliation and uses the latest revision once', async () => {
	const { audio, controller, update, ends } = setup();
	update(snapshot(1));
	await flush();
	controller.listen();
	await flush();
	audio.metadata();
	audio.attempts[0].resolve();
	await audio.attempts[0].promise;

	controller.markStale();
	audio.end();
	assert.deepEqual(ends, []);
	update(snapshot(2), false);
	assert.deepEqual(ends, []);
	update(snapshot(2));
	audio.end();
	assert.deepEqual(ends, [{ roomId, entryId: 'a', revision: 2 }]);

	update(snapshot(3, { entryId: 'b' }));
	await flush();
	audio.metadata();
	audio.attempts[1].resolve();
	await audio.attempts[1].promise;
	controller.markStale();
	audio.end();
	update(snapshot(4, { entryId: null, playing: false }));
	assert.equal(ends.length, 1);
});

test('a declined host end is offered again until accepted, then exactly once', async () => {
	let accept = false;
	const { audio, controller, update, ends } = setup({ acceptEnd: () => accept });
	update(snapshot(1));
	await flush();
	controller.listen();
	await flush();
	audio.metadata();
	audio.attempts[0].resolve();
	await audio.attempts[0].promise;

	audio.end();
	assert.equal(ends.length, 1);
	update(snapshot(2));
	assert.equal(ends.length, 2);
	accept = true;
	update(snapshot(3));
	assert.equal(ends.length, 3);
	update(snapshot(4));
	update(snapshot(5, { serverTime: '2026-12-09T09:00:09.000Z' }));
	assert.equal(ends.length, 3);
});

test('an expired join never reports; any listener’s end is offered once as a hint', async () => {
	const { audio, controller, update, ends, states } = setup();
	update(snapshot(1, { positionMs: 90_000 }));
	await flush();
	controller.listen();
	await flush();
	audio.metadata();
	assert.equal(audio.currentTime, 90);
	assert.equal(audio.paused, true);
	audio.attempts[0].reject(new DOMException('paused', 'AbortError'));
	await assert.rejects(audio.attempts[0].promise);
	audio.end();
	assert.equal(states.at(-1), 'waiting');

	update({ ...snapshot(2, { entryId: 'b' }), host: false });
	await flush();
	audio.metadata();
	audio.attempts[1].resolve();
	await audio.attempts[1].promise;
	audio.end();
	// A non-host listener offers the same one-time end hint: the server
	// confirms it against the room anchor, so it cannot advance twice.
	assert.deepEqual(ends, [{ roomId, entryId: 'b', revision: 2 }]);
	update({ ...snapshot(3, { entryId: 'b' }), host: true });
	assert.equal(ends.length, 1);
});

test('an end before the play promise settles still reports the end once', async () => {
	const { audio, controller, update, ends, states } = setup();
	update(snapshot(1));
	await flush();
	controller.listen();
	await flush();
	audio.metadata();
	audio.end();
	assert.deepEqual(ends, []);
	audio.attempts[0].resolve();
	await audio.attempts[0].promise;
	assert.equal(states.at(-1), 'waiting');
	assert.deepEqual(ends, [{ roomId, entryId: 'a', revision: 1 }]);
	audio.end();
	assert.equal(ends.length, 1);
});

test('an intentional pause survives room updates and late play results', async () => {
	const { audio, controller, update, states } = setup();
	update(snapshot(1));
	await flush();
	controller.listen();
	await flush();
	controller.pause();
	assert.equal(states.at(-1), 'idle');
	audio.attempts[0].resolve();
	await audio.attempts[0].promise;
	assert.equal(states.at(-1), 'idle');
	update(snapshot(2, { entryId: 'b' }));
	await flush();
	assert.equal(audio.getAttribute('src'), null);
	assert.equal(audio.attempts.length, 1);
	controller.listen();
	await flush();
	assert.ok(audio.src.includes('/b/stream'));
	assert.equal(audio.attempts.length, 2);
});

test('progressive playback reloads at the projected offset on joins and anchor changes only', async () => {
	const { audio, controller, tick, update, resolutions, plan, states } = setup();
	plan((entryId, positionMs) => progressivePlan(entryId, Math.max(0, positionMs - 1000), positionMs));
	update(snapshot(1, { positionMs: 40_000 }));
	await flush();
	controller.listen();
	await flush();
	assert.equal(resolutions.length, 1);
	assert.equal(resolutions[0].positionMs, 42_000);
	assert.ok(audio.src.includes('entries/a/stream'));
	assert.ok(audio.src.includes('positionMs=42000'));
	audio.metadata(audio.src, 172);
	assert.equal(audio.currentTime, 1);
	audio.attempts[0].resolve();
	await audio.attempts[0].promise;
	assert.equal(states.at(-1), 'playing');

	// A queue-only revision does not restart the stream.
	update(snapshot(2, { positionMs: 40_000 }));
	await flush();
	assert.equal(resolutions.length, 1);
	assert.equal(audio.attempts.length, 1);

	// A seek moves the live anchor and restarts at the new projection.
	tick(1000);
	update(snapshot(3, { positionMs: 70_000 }));
	await flush();
	assert.equal(resolutions.length, 2);
	assert.ok(resolutions[1].positionMs >= 72_000);
	assert.ok(audio.src.includes(`positionMs=${resolutions[1].positionMs}`));
	audio.metadata(audio.src, 141);
	audio.attempts[1].resolve();
	await audio.attempts[1].promise;
	assert.equal(states.at(-1), 'playing');

	// Pause does not encode; resume reloads at the host's frozen position.
	update(snapshot(4, { positionMs: 70_000, playing: false }));
	assert.equal(audio.paused, true);
	const beforeResume = resolutions.length;
	update(snapshot(5, { positionMs: 70_000, playing: true }));
	await flush();
	assert.equal(resolutions.length, beforeResume + 1);
	assert.ok(resolutions.at(-1)!.positionMs >= 70_000);
});

test('progressive reloads are serialized and a 415 is the only unavailable state', async () => {
	const { audio, controller, update, resolutions, signals, plan, states } = setup();
	let pending: PromiseWithResolvers<PartyAudioStream> | null = null;
	plan((entryId, positionMs) => {
		const deferred = Promise.withResolvers<PartyAudioStream>();
		pending = deferred;
		return deferred.promise;
	});
	update(snapshot(1, { positionMs: 40_000 }));
	await flush();
	controller.listen();
	await flush();
	assert.equal(resolutions.length, 1);
	const first = pending!;
	update(snapshot(2, { positionMs: 50_000 }));
	await flush();
	assert.equal(resolutions.length, 2);
	assert.equal(signals[0].aborted, true);
	assert.equal(signals.filter((signal) => !signal.aborted).length, 1);
	first.resolve(progressivePlan('a', 40_000, 42_000));
	await flush();
	assert.equal(audio.src, '');
	const second = pending!;
	second.resolve(progressivePlan('a', 50_000, 52_000));
	await flush();
	assert.ok(audio.src.includes('positionMs=52000'));

	// A 415 rejects only this member's path and clears the source.
	update(snapshot(3, { positionMs: 60_000 }));
	await flush();
	const third = pending!;
	third.reject(new PartyAudioUnavailableError());
	await flush();
	assert.equal(states.at(-1), 'unavailable');
	assert.equal(audio.src, '');
	update(snapshot(4, { entryId: 'b' }));
	await flush();
	assert.equal(resolutions.at(-1)?.entryId, 'b');
});

test('progressive reconnect clears and reloads at the fresh live position', async () => {
	const { audio, controller, tick, update, resolutions } = setup();
	update(snapshot(1, { positionMs: 40_000 }));
	await flush();
	controller.listen();
	await flush();
	audio.metadata(audio.src, 172);
	audio.attempts[0].resolve();
	await audio.attempts[0].promise;
	tick(500);
	controller.disconnect();
	assert.equal(audio.src, '');
	tick(1500);
	update(snapshot(1, { positionMs: 40_000, serverTime: '2026-12-09T09:00:05.000Z' }));
	await flush();
	assert.equal(resolutions.length, 2);
	assert.ok(resolutions[1].positionMs >= 45_000);
	assert.ok(audio.src.includes('positionMs='));
});
