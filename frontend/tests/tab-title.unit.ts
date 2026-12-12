import assert from 'node:assert/strict';
import { test } from 'node:test';
import {
	MAX_TAB_TITLE,
	TabTitleController,
	composeNowPlaying,
	trackArtist
} from '../src/lib/state/tab-title.ts';

const FSI = String.fromCharCode(0x2068);
const PDI = String.fromCharCode(0x2069);

function length(value: string): number {
	return Array.from(new Intl.Segmenter(undefined, { granularity: 'grapheme' }).segment(value)).length;
}

class FakeDocument {
	writes: string[] = [];
	#title: string;
	constructor(title: string) {
		this.#title = title;
	}
	get title(): string {
		return this.#title;
	}
	set title(value: string) {
		this.#title = value;
		this.writes.push(value);
	}
	/** A route changing the title, the way Svelte's <title> does. */
	route(value: string): void {
		this.title = value;
		this.writes.pop();
	}
}

test('composes Title • Artist', () => {
	assert.equal(composeNowPlaying('Signal Moss', 'Lumen Atlas'), 'Signal Moss • Lumen Atlas');
});

test('title alone when there is no artist, nothing when there is no title', () => {
	assert.equal(composeNowPlaying('Signal Moss', ''), 'Signal Moss');
	assert.equal(composeNowPlaying('Signal Moss', null), 'Signal Moss');
	assert.equal(composeNowPlaying('', 'Lumen Atlas'), null);
	assert.equal(composeNowPlaying('   ', 'Lumen Atlas'), null);
	assert.equal(composeNowPlaying(undefined, 'Lumen Atlas'), null);
});

test('collapses whitespace and removes control and bidi override characters', () => {
	assert.equal(composeNowPlaying('  Signal \n\t Moss ', ' Lumen   Atlas '), 'Signal Moss • Lumen Atlas');
	// A right-to-left override in a name must not reverse the rest of the tab.
	const hostile = `‮gpj.exe‬`;
	const out = composeNowPlaying(hostile, 'Artist') ?? '';
	assert.ok(!/[‪-‮⁦-⁩]/.test(out), 'bidi controls are removed');
	assert.equal(out, 'gpj.exe • Artist');
	assert.equal(composeNowPlaying('A\u0000B\u0007C', 'X'), 'A B C • X');
});

test('the 60-character limit is exact, with one ellipsis when it is exceeded', () => {
	const sixty = 'a'.repeat(28) + ' • ' + 'b'.repeat(29);
	assert.equal(length(sixty), 60);
	assert.equal(composeNowPlaying('a'.repeat(28), 'b'.repeat(29)), sixty);

	const long = composeNowPlaying('a'.repeat(28), 'b'.repeat(30)) ?? '';
	assert.equal(length(long), 60);
	assert.ok(long.endsWith('…'));
	assert.equal(long, 'a'.repeat(28) + ' • ' + 'b'.repeat(28) + '…');
});

test('a long artist is cut, a very long title drops the artist, the length never exceeds the limit', () => {
	const artistCut = composeNowPlaying('Short', 'Artist '.repeat(30)) ?? '';
	assert.ok(artistCut.startsWith('Short • Artist'));
	assert.ok(artistCut.endsWith('…'));
	assert.ok(length(artistCut) <= MAX_TAB_TITLE);

	const titleCut = composeNowPlaying('t'.repeat(80), 'Artist') ?? '';
	assert.equal(titleCut, 't'.repeat(59) + '…');

	// A title that fits but leaves no room for even a stub of the artist.
	const noRoom = composeNowPlaying('t'.repeat(58), 'Artist') ?? '';
	assert.equal(noRoom, 't'.repeat(58));

	for (let t = 0; t <= 70; t += 3) {
		for (let a = 0; a <= 70; a += 5) {
			const text = composeNowPlaying('t'.repeat(t) || 'x', 'a'.repeat(a)) ?? '';
			assert.ok(length(text) <= MAX_TAB_TITLE, `title ${t}, artist ${a}: ${length(text)}`);
			assert.equal((text.match(/…/g) ?? []).length <= 1, true);
		}
	}
});

test('never cuts a grapheme in half', () => {
	const family = '👨‍👩‍👧‍👦';
	const out = composeNowPlaying(family.repeat(70), 'x') ?? '';
	assert.equal(length(out), 60);
	assert.equal(out, family.repeat(59) + '…');
	// x + combining acute has no precomposed form, so NFC leaves two code points.
	const combining = 'x\u0301'.repeat(80);
	const cutCombining = composeNowPlaying(combining, '') ?? '';
	assert.equal(length(cutCombining), 60);
	assert.equal(cutCombining, 'x\u0301'.repeat(59) + '…');
});

test('right-to-left names are isolated; left-to-right text is left alone', () => {
	assert.equal(composeNowPlaying('שלום עולם', 'Artist'), `${FSI}שלום עולם${PDI} • Artist`);
	assert.equal(composeNowPlaying('Title', 'عمرو دياب'), `Title • ${FSI}عمرو دياب${PDI}`);
	assert.equal(
		composeNowPlaying('שלום', 'عمرو'),
		`${FSI}שלום${PDI} • ${FSI}عمرو${PDI}`
	);
	assert.equal(composeNowPlaying('日本語のタイトル', 'アーティスト'), '日本語のタイトル • アーティスト');
	// A truncated right-to-left artist keeps its isolate closed.
	const out = composeNowPlaying('Short', 'ع'.repeat(100)) ?? '';
	assert.ok(out.startsWith(`Short • ${FSI}`));
	assert.ok(out.endsWith(`…${PDI}`));
	assert.ok(length(out.replaceAll(FSI, '').replaceAll(PDI, '')) <= MAX_TAB_TITLE);
});

test('artist comes from the track, else the first subtitle segment, never a placeholder', () => {
	assert.equal(
		trackArtist({ subtitle: 'Lumen Atlas · Night Garden', track: { artist: { name: 'Lumen Atlas' } } }),
		'Lumen Atlas'
	);
	assert.equal(trackArtist({ subtitle: 'Lumen Atlas · Night Garden', track: null }), 'Lumen Atlas');
	assert.equal(trackArtist({ subtitle: 'Lumen Atlas' }), 'Lumen Atlas');
	assert.equal(trackArtist({ subtitle: 'Song', track: null }), '');
	assert.equal(trackArtist({ subtitle: 'Not downloaded', track: null }), '');
	assert.equal(trackArtist({ subtitle: '', track: { artist: null } }), '');
});

test('the controller covers the route title only while a track is loaded', () => {
	const doc = new FakeDocument('Songs · Buzz');
	const title = new TabTitleController(doc);
	assert.equal(title.routeTitle, 'Songs · Buzz');
	assert.equal(doc.writes.length, 0, 'nothing loaded: the document is left alone');

	title.setNowPlaying('Signal Moss • Lumen Atlas');
	assert.equal(doc.title, 'Signal Moss • Lumen Atlas');

	// Pause and resume produce the same composed text: no write, no flicker.
	const before = doc.writes.length;
	title.setNowPlaying('Signal Moss • Lumen Atlas');
	assert.equal(doc.writes.length, before);

	// Skip.
	title.setNowPlaying('Copper Rain • Lumen Atlas');
	assert.equal(doc.title, 'Copper Rain • Lumen Atlas');

	// Stop, queue clear, sign-out: the route title comes back.
	title.setNowPlaying(null);
	assert.equal(doc.title, 'Songs · Buzz');
});

test('route changes while a song is loaded keep the song and are remembered', () => {
	const doc = new FakeDocument('Songs · Buzz');
	const title = new TabTitleController(doc);
	title.setNowPlaying('Signal Moss • Lumen Atlas');

	doc.route('Albums · Buzz');
	title.observed();
	assert.equal(doc.title, 'Signal Moss • Lumen Atlas');
	assert.equal(title.routeTitle, 'Albums · Buzz');

	doc.route('Night Garden · Buzz');
	title.observed();
	assert.equal(doc.title, 'Signal Moss • Lumen Atlas');

	title.setNowPlaying(null);
	assert.equal(doc.title, 'Night Garden · Buzz', 'the latest route title, not the first');
});

test('a route title that lands in the same tick as a track change is not lost', () => {
	const doc = new FakeDocument('Songs · Buzz');
	const title = new TabTitleController(doc);
	title.setNowPlaying('One • A');
	doc.route('Queue · Buzz'); // observer has not run yet
	title.setNowPlaying('Two • A'); // the effect runs first
	title.observed(); // the observer finally fires
	assert.equal(doc.title, 'Two • A');
	assert.equal(title.routeTitle, 'Queue · Buzz');
	title.setNowPlaying(null);
	assert.equal(doc.title, 'Queue · Buzz');
});

test('with nothing loaded a route title is simply left in place', () => {
	const doc = new FakeDocument('Home · Buzz');
	const title = new TabTitleController(doc);
	doc.route('Settings · Buzz');
	title.observed();
	assert.equal(doc.title, 'Settings · Buzz');
	assert.equal(doc.writes.length, 0, 'no write of its own');
});

test('observing its own write does not loop or rewrite', () => {
	const doc = new FakeDocument('Home · Buzz');
	const title = new TabTitleController(doc);
	title.setNowPlaying('One • A');
	const writes = doc.writes.length;
	for (let i = 0; i < 5; i++) title.observed(); // observer firing for our write(s)
	assert.equal(doc.writes.length, writes);
	assert.equal(title.routeTitle, 'Home · Buzz');
});

test('stop restores the route title', () => {
	const doc = new FakeDocument('Playlists · Buzz');
	const title = new TabTitleController(doc);
	title.setNowPlaying('One • A');
	title.stop();
	assert.equal(doc.title, 'Playlists · Buzz');
});
