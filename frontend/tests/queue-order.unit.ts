import assert from 'node:assert/strict';
import { test } from 'node:test';
import {
	canAdvanceQueue,
	clampVolume,
	defaultPlayContext,
	findStableQueueIndex,
	isRepeatMode,
	LIKED_PLAY_CONTEXT,
	MAX_RESTORED_QUEUE_ITEMS,
	nextRepeatMode,
	sanitizePlayContext,
	sanitizeQueueItem,
	sanitizeStoredQueue,
	shuffleUpcoming,
	SONGS_PLAY_CONTEXT,
	upcomingMatches,
	type RepeatMode
} from '../src/lib/state/queue-order.ts';

function seeded(values: number[]): () => number {
	let index = 0;
	return () => values[index++ % values.length];
}

test('shuffleUpcoming is a permutation of the upcoming slice', () => {
	const items = ['a', 'b', 'c', 'd', 'e', 'f'];
	const shuffled = shuffleUpcoming(items, seeded([0, 0.1, 0.2, 0.3, 0.4, 0.5, 0.6, 0.7]));
	assert.deepEqual([...shuffled].sort(), [...items].sort());
	assert.deepEqual(items, ['a', 'b', 'c', 'd', 'e', 'f'], 'input is not mutated');
});

test('shuffleUpcoming keeps single items and empty lists in place', () => {
	assert.deepEqual(shuffleUpcoming([], seeded([0.5])), []);
	assert.deepEqual(shuffleUpcoming(['only'], seeded([0.5])), ['only']);
});

test('shuffleUpcoming is deterministic for a seeded random source', () => {
	const values = [0.9, 0.1, 0.4, 0.3, 0.8, 0.2, 0.6, 0.5];
	const items = [1, 2, 3, 4, 5, 6, 7, 8];
	assert.deepEqual(shuffleUpcoming(items, seeded(values)), shuffleUpcoming(items, seeded(values)));
});

test('upcomingMatches compares identity with duplicate multiplicity', () => {
	const one = { id: 'trk-1', source: 'album' };
	const two = { id: 'trk-2', source: 'album' };
	const duplicate = { id: 'trk-1', source: 'album' };
	assert.equal(upcomingMatches([two, one], [one, two]), true);
	assert.equal(upcomingMatches([one, two], [one, two, two]), false);
	assert.equal(upcomingMatches([one, one, two], [one, two, two]), false);
	assert.equal(upcomingMatches([one, two], null), false);
	assert.equal(upcomingMatches([], []), true);
	assert.equal(upcomingMatches([duplicate], [one]), true, 'same stable key counts');
});

test('canAdvanceQueue follows the documented repeat rules', () => {
	const base = {
		hasTrack: true,
		upNext: 0,
		autoplay: false,
		online: true,
		repeat: 'off' as RepeatMode,
		queueLength: 1
	};
	assert.equal(canAdvanceQueue({ ...base, upNext: 2 }), true, 'upcoming item');
	assert.equal(
		canAdvanceQueue({ ...base, autoplay: true }),
		true,
		'autoplay continuation with repeat off'
	);
	assert.equal(
		canAdvanceQueue({ ...base, autoplay: true, online: false }),
		false,
		'autoplay needs a connection'
	);
	assert.equal(
		canAdvanceQueue({ ...base, repeat: 'all', queueLength: 2 }),
		true,
		'repeat all wraps a multi-item queue'
	);
	assert.equal(
		canAdvanceQueue({ ...base, repeat: 'all', queueLength: 1 }),
		false,
		'repeat all on one item has nowhere to go'
	);
	assert.equal(
		canAdvanceQueue({ ...base, repeat: 'one', autoplay: true }),
		false,
		'repeat one never enables Next on its own'
	);
	assert.equal(
		canAdvanceQueue({ ...base, repeat: 'one', upNext: 1 }),
		true,
		'upcoming still enables Next under repeat one'
	);
	assert.equal(
		canAdvanceQueue({ ...base, repeat: 'all', queueLength: 4, upNext: 1 }),
		true,
		'upcoming wins regardless of repeat'
	);
	assert.equal(canAdvanceQueue({ ...base, hasTrack: false }), false, 'nothing to advance');
});

test('nextRepeatMode cycles off, all, one', () => {
	assert.equal(nextRepeatMode('off'), 'all');
	assert.equal(nextRepeatMode('all'), 'one');
	assert.equal(nextRepeatMode('one'), 'off');
	assert.equal(isRepeatMode('off'), true);
	assert.equal(isRepeatMode('one'), true);
	assert.equal(isRepeatMode('sometimes'), false);
});

test('clampVolume keeps 0–1 and rejects non-finite input', () => {
	assert.equal(clampVolume(-1), 0);
	assert.equal(clampVolume(0), 0);
	assert.equal(clampVolume(0.35), 0.35);
	assert.equal(clampVolume(1.2), 1);
	assert.equal(clampVolume(Number.NaN), 1);
});

test('defaultPlayContext names each source and links only real routes', () => {
	assert.deepEqual(defaultPlayContext('queue'), {
		kind: 'queue',
		title: 'Queue',
		href: '/queue'
	});
	assert.deepEqual(defaultPlayContext('search'), {
		kind: 'search',
		title: 'Search',
		href: '/search'
	});
	assert.deepEqual(defaultPlayContext('download'), {
		kind: 'download',
		title: 'Downloaded',
		href: '/library/downloads'
	});
	assert.equal(defaultPlayContext('album').href, undefined);
	assert.equal(defaultPlayContext('shelf').title, 'Home');
});

test('sanitizePlayContext accepts a stored context and drops junk', () => {
	assert.equal(sanitizePlayContext(null), null);
	assert.equal(sanitizePlayContext({ title: '  ' }), null);
	assert.deepEqual(sanitizePlayContext({ kind: 'album', title: 'Glass Meridian', id: 'alb-1' }), {
		kind: 'album',
		title: 'Glass Meridian',
		id: 'alb-1'
	});
	assert.deepEqual(sanitizePlayContext({ kind: 'mystery', title: 'Queue', href: '/queue' }), {
		kind: 'queue',
		title: 'Queue',
		href: '/queue'
	});
	assert.deepEqual(sanitizePlayContext({ kind: 'playlist', title: 'Late Night' }), {
		kind: 'playlist',
		title: 'Late Night'
	});
});

test('Songs and Liked Songs name themselves and link to their own routes', () => {
	assert.deepEqual(SONGS_PLAY_CONTEXT, { kind: 'songs', title: 'Songs', href: '/library/songs' });
	assert.deepEqual(LIKED_PLAY_CONTEXT, {
		kind: 'liked',
		title: 'Liked Songs',
		href: '/library/liked'
	});
	// A restored queue keeps those kinds instead of falling back to Queue.
	for (const context of [
		SONGS_PLAY_CONTEXT,
		LIKED_PLAY_CONTEXT,
		{ kind: 'artist', id: 'art-1', title: 'Aster Vale', href: '/artist/art-1' },
		{ kind: 'genre', id: 'gen-1', title: 'Ambient Pop', href: '/genre/gen-1' }
	]) {
		assert.deepEqual(sanitizePlayContext(context), context);
	}
	assert.notEqual(SONGS_PLAY_CONTEXT.title, defaultPlayContext('search').title);
	assert.notEqual(LIKED_PLAY_CONTEXT.title, defaultPlayContext('shelf').title);
});

test('sanitizePlayContext keeps only root-relative links', () => {
	assert.deepEqual(
		sanitizePlayContext({ kind: 'album', title: 'Glass Meridian', href: '/album/alb-1' }),
		{ kind: 'album', title: 'Glass Meridian', href: '/album/alb-1' }
	);
	for (const href of [
		'//evil.example/steal',
		'/\\evil.example/steal',
		'https://evil.example',
		'javascript:alert(1)',
		'data:text/html,hi',
		'library/albums',
		' /queue',
		'/queue\nSet-Cookie: x',
		'/queue\u0000'
	]) {
		assert.equal(
			sanitizePlayContext({ kind: 'album', title: 'Evil list', href })?.href,
			undefined,
			`drops ${JSON.stringify(href)}`
		);
	}
	assert.equal(
		sanitizePlayContext({ kind: 'album', title: 'Evil list', href: 42 })?.href,
		undefined
	);
});

const storedItem = {
	id: 'trk-101',
	title: 'Glass Meridian',
	subtitle: 'Aster Vale · Glass Meridian',
	artUrl: '/api/v1/art/alb-1?w=320',
	durationMs: 214_000,
	artistId: 'art-1',
	albumId: 'alb-1',
	track: null,
	source: 'album',
	offline: false,
	unavailable: false,
	disc: 1,
	no: 1
};

test('sanitizeQueueItem keeps a complete item and repairs optional fields', () => {
	assert.deepEqual(sanitizeQueueItem(storedItem), storedItem);
	assert.deepEqual(
		sanitizeQueueItem({
			...storedItem,
			subtitle: '  ',
			artUrl: 'https://evil.example/cover.png',
			durationMs: Number.NaN,
			albumId: 42,
			source: 'mystery',
			disc: Number.NaN,
			no: -1,
			track: 'not a track'
		}),
		{
			id: 'trk-101',
			title: 'Glass Meridian',
			subtitle: 'Song',
			artUrl: null,
			durationMs: null,
			artistId: 'art-1',
			albumId: null,
			track: null,
			source: 'queue',
			offline: false,
			unavailable: false
		}
	);
	assert.deepEqual(
		sanitizeQueueItem({
			...storedItem,
			renditionId: 'ren-1',
			artVersion: 'v2',
			artUrl: 'blob:http://127.0.0.1/art',
			offline: true,
			unavailable: true
		}),
		{
			...storedItem,
			renditionId: 'ren-1',
			artVersion: 'v2',
			artUrl: 'blob:http://127.0.0.1/art',
			offline: true,
			unavailable: true
		}
	);
});

test('sanitizeQueueItem drops items that cannot render or play', () => {
	for (const value of [
		null,
		'Glass Meridian',
		[],
		{},
		{ id: 'trk-101' },
		{ title: 'Glass Meridian' },
		{ ...storedItem, id: '' },
		{ ...storedItem, id: ' trk-101' },
		{ ...storedItem, title: '   ' },
		{ ...storedItem, title: 42 }
	]) {
		assert.equal(sanitizeQueueItem(value), null, `rejects ${JSON.stringify(value)}`);
	}
});

test('sanitizeStoredQueue repairs index, position, and dropped items', () => {
	assert.equal(sanitizeStoredQueue(null), null);
	assert.equal(sanitizeStoredQueue([]), null);
	assert.equal(sanitizeStoredQueue({ items: [] }), null);
	assert.equal(sanitizeStoredQueue({ items: [null, {}, 'junk'] }), null);

	const repaired = sanitizeStoredQueue({
		items: [storedItem, null, { ...storedItem, id: 'trk-103', title: 'Low Tide Letters' }],
		index: 1,
		positionMs: 96_000
	});
	assert.deepEqual(
		repaired && {
			index: repaired.index,
			titles: repaired.items.map((item) => item.title),
			positionMs: repaired.positionMs,
			trackEnded: repaired.trackEnded
		},
		{
			index: 1,
			titles: ['Glass Meridian', 'Low Tide Letters'],
			positionMs: 96_000,
			trackEnded: false
		}
	);

	const clamped = sanitizeStoredQueue({
		items: [storedItem],
		index: Number.NaN,
		positionMs: 999_000,
		trackEnded: 'yes'
	});
	assert.equal(clamped?.index, 0);
	assert.equal(clamped?.positionMs, 214_000, 'position is clamped to the track duration');
	assert.equal(clamped?.trackEnded, false);

	const last = sanitizeStoredQueue({
		items: [storedItem, { ...storedItem, id: 'trk-102' }],
		index: 999,
		positionMs: -10
	});
	assert.equal(last?.index, 1);
	assert.equal(last?.positionMs, 0);
});

test('sanitizeStoredQueue bounds a corrupted queue length', () => {
	const items = Array.from({ length: MAX_RESTORED_QUEUE_ITEMS + 10 }, (_, index) => ({
		...storedItem,
		id: `trk-${index}`,
		title: `Track ${index}`
	}));
	const restored = sanitizeStoredQueue({ items, index: items.length - 1, positionMs: 0 });
	assert.equal(restored?.items.length, MAX_RESTORED_QUEUE_ITEMS);
	assert.equal(restored?.index, MAX_RESTORED_QUEUE_ITEMS - 1);
});

test('findStableQueueIndex retries after a queue edit during the scan', async () => {
	const first = ['a'];
	const second = ['b', 'c'];
	let queue = first;
	let release!: () => void;
	const gate = new Promise<void>((resolve) => {
		release = resolve;
	});
	const scans: string[][] = [];
	const pending = findStableQueueIndex(
		() => ({ queue, from: 0 }),
		async (snapshot) => {
			scans.push([...snapshot]);
			if (snapshot === first) {
				await gate;
				return 99;
			}
			return 1;
		},
		() => true
	);
	queue = second;
	release();
	const result = await pending;
	assert.equal(result?.index, 1, 'the stale index is discarded');
	assert.deepEqual(scans, [first, second], 'the current queue is scanned once more');
});

test('findStableQueueIndex stops when the intent is superseded', async () => {
	let current = true;
	let scans = 0;
	let release!: () => void;
	const gate = new Promise<void>((resolve) => {
		release = resolve;
	});
	const pending = findStableQueueIndex(
		() => ({ queue: ['a'], from: 0 }),
		async () => {
			scans += 1;
			await gate;
			return 0;
		},
		() => current
	);
	current = false;
	release();
	assert.equal(await pending, null);
	assert.equal(scans, 1);
});
