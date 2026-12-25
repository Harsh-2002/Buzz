import { expect, test, type Page } from '@playwright/test';
import type { ProgramSlot, RadioState, Track } from '../src/lib/radio/api/types.ts';
import { normalizeSnapshot } from '../src/lib/devices/api.ts';
import { e2ePassword, e2eUsername, isComposed } from './e2e-env.ts';

const api = '**/api/v1/radio';
const media = '/radio/live/fixture/audio.wav';

function stationState(): RadioState {
	const now = Date.now();
	const track = (id: string, title: string): Track => ({ id, title, artist: 'Station Artist', durationMs: 90_000 });
	const slot = (id: string, track: Track, startAtMs: number, state: ProgramSlot['state']): ProgramSlot => ({
		id, trackId: track.id, track, state, startAtMs, endAtMs: startAtMs + track.durationMs,
		startSample: 0, endSample: 44_100 * 90
	});
	const next = track('next', 'Confirmed Track');
	const waiting = track('waiting', 'Waiting Track');
	return {
		epoch: 'fixture',
		serverTimeMs: now,
		clock: { status: 'ok', liveSample: 0, targetDelayMs: 0 },
		current: slot('on-air', track('current', 'Current Track'), now - 5_000, 'playing'),
		next: slot('confirmed', next, now + 85_000, 'planned'),
		recent: [],
		round: {
			id: 'round', cutoffAtMs: now - 1_000, cutoffSample: 0,
			entries: [
				{ id: 'confirmed-entry', trackId: next.id, track: next, rank: 1, score: 5,
					voteCount: 0, votedByMe: false, locked: true },
				{ id: 'waiting-entry', trackId: waiting.id, track: waiting, rank: 2, score: 2,
					voteCount: 0, votedByMe: false, locked: false }
			]
		},
		me: { id: 'listener', displayName: 'Listener', voteCap: 3, votes: [], likes: [], reactions: [] },
		reactions: { fire: 0, heart: 0, dance: 0, wow: 0 },
		station: { status: 'on_air', showLabel: '', listeners: 1, codec: 'mp3', bitrateKbps: 160 },
		csrfToken: 'station-csrf',
		eventCursor: 'fixture:1'
	};
}

function waveFixture(): Buffer {
	const rate = 16_000;
	const pcmBytes = 2 * rate * 16;
	const bytes = Buffer.alloc(44 + pcmBytes);
	bytes.write('RIFF', 0);
	bytes.writeUInt32LE(bytes.length - 8, 4);
	bytes.write('WAVEfmt ', 8);
	bytes.writeUInt32LE(16, 16);
	bytes.writeUInt16LE(1, 20); // PCM
	bytes.writeUInt16LE(1, 22); // mono
	bytes.writeUInt32LE(rate, 24);
	bytes.writeUInt32LE(rate * 2, 28);
	bytes.writeUInt16LE(2, 32);
	bytes.writeUInt16LE(16, 34);
	bytes.write('data', 36);
	bytes.writeUInt32LE(pcmBytes, 40);
	for (let sample = 0; sample < pcmBytes / 2; sample += 1) {
		const amplitude = Math.floor(sample / 3_200) % 3 + 1;
		const tone = Math.sin(2 * Math.PI * 220 * sample / rate) * amplitude * 9_000;
		bytes.writeInt16LE(Math.round(tone), 44 + sample * 2);
	}
	return bytes;
}

async function wireStation(page: Page, state = stationState()) {
	const audio = waveFixture();
	let negotiations = 0;
	const presence: boolean[] = [];
	await page.route(`${api}/state`, (route) => route.fulfill({ json: state }));
	await page.route(`${api}/events?**`, (route) => {
		state.station.listeners = 7;
		return route.fulfill({
			contentType: 'text/event-stream',
			body: `event: station.status\ndata: ${JSON.stringify({ epoch: state.epoch,
				seq: 1, serverTimeMs: state.serverTimeMs, data: { status: 'on_air', listeners: 7 } })}\n\n`
		});
	});
	await page.route(`${api}/playback`, (route) => {
		negotiations += 1;
		return route.fulfill({ json: { transport: 'mp3', epoch: state.epoch, url: media, handle: 'handle',
			serverTimeMs: state.serverTimeMs, targetDelayMs: 0, liveSample: 0 } });
	});
	await page.route(`${api}/playback/handle`, (route) => route.fulfill({ json: { audibleStartSample: 0 } }));
	await page.route(`${api}/playback/handle/presence`, (route) => {
		presence.push(route.request().postDataJSON().playing);
		return route.fulfill({ status: 204 });
	});
	await page.route(`${api}/playback/metrics`, (route) => route.fulfill({ status: 204 }));
	await page.route(`${api}/slots/*/feedback`, (route) => route.fulfill({ status: 204 }));
	await page.route(`**${media}*`, (route) => {
		const range = route.request().headers().range?.match(/^bytes=(\d+)-(\d*)$/);
		if (!range) return route.fulfill({ contentType: 'audio/wav', body: audio });
		const first = Number(range[1]);
		const last = range[2] ? Math.min(Number(range[2]), audio.length - 1) : audio.length - 1;
		return route.fulfill({ status: 206, contentType: 'audio/wav',
			headers: { 'Content-Range': `bytes ${first}-${last}/${audio.length}`, 'Accept-Ranges': 'bytes' },
			body: audio.subarray(first, last + 1) });
	});
	await page.route(`${api}/entries/waiting-entry/vote`, (route) => {
		expect(route.request().headers()['x-csrf-token']).toBe(state.csrfToken);
		state.me.votes = ['waiting-entry'];
		const waiting = state.round?.entries.find((entry) => entry.id === 'waiting-entry');
		if (waiting) {
			waiting.votedByMe = true;
			waiting.voteCount = 1;
		}
		return route.fulfill({ json: { entryId: 'waiting-entry', active: true, voteCount: 1, revision: 1, votesUsed: 1 } });
	});
	return { negotiations: () => negotiations, presence };
}

test('Radio controls and queue reflow on compact screens and with enlarged text', async ({ page }) => {
	const state = stationState();
	const waiting = state.round?.entries[1];
	if (!waiting || !state.current) throw new Error('Missing Radio fixture tracks');
	waiting.track.title = 'Live at the Observatory: An Arrangement for the End of a Very Long Night';
	state.current.track.album = 'Live at the Observatory';
	state.recent = [{
		...state.current,
		id: 'previous',
		state: 'ended',
		track: { ...state.current.track, title: 'Previous Track' },
		startAtMs: state.current.startAtMs - 90_000,
		endAtMs: state.current.startAtMs
	}];
	await wireStation(page, state);
	await page.route(`${api}/availability`, (route) => route.fulfill({ json: { enabled: true, public: true } }));
	await page.emulateMedia({ reducedMotion: 'reduce' });
	await page.goto('/radio');
	await expect(page.getByRole('heading', { name: 'Recently played' })).toBeVisible();
	await expect(page.getByText('Previous Track')).toBeVisible();
	const listen = page.getByRole('button', { name: 'Listen live' });
	for (const [width, height] of [[320, 568], [390, 844], [568, 320], [768, 1024], [1024, 768], [1440, 900]]) {
		await page.setViewportSize({ width, height });
		const bounds = await listen.boundingBox();
		expect(bounds?.width).toBeGreaterThanOrEqual(44);
		expect(bounds?.height).toBeGreaterThanOrEqual(44);
		expect((bounds?.y ?? height) + (bounds?.height ?? 0)).toBeLessThanOrEqual(height);
		expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(width);
	}
	await page.setViewportSize({ width: 320, height: 640 });
	await page.addStyleTag({ content: 'html { font-size: 200% }' });
	expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(320);
	await listen.focus();
	await page.keyboard.press('Tab');
	if (await page.getByRole('button', { name: 'Retry updates' }).evaluateAll(
		(buttons) => buttons.includes(document.activeElement as HTMLButtonElement)
	)) await page.keyboard.press('Tab');
	await expect(page.getByRole('button', { name: /Vote for Live at the Observatory/ })).toBeFocused();
	await expect(page.getByRole('button', { name: 'Share Radio' })).toHaveCount(0);
});

test('public Radio follows pushed state, plays only after a tap, and pauses locally', async ({ page }) => {
	const fixture = await wireStation(page);
	await page.route(`${api}/availability`, (route) => route.fulfill({ json: { enabled: true, public: true } }));
	await page.setViewportSize({ width: 390, height: 844 });
	await page.goto('/radio');
	await expect(page.getByRole('heading', { level: 1, name: 'Radio' })).toBeVisible();
	await expect(page.getByText('On air', { exact: true })).toBeVisible();
	await expect(page.getByText('7 listeners')).toBeVisible();
	await expect(page.locator('nav.app-nav')).toHaveCount(0);
	await expect(page.getByText('Confirmed Track', { exact: true })).toHaveCount(1);
	await expect(page.getByRole('button', { name: /Vote for Confirmed Track/ })).toHaveCount(0);
	expect(fixture.negotiations()).toBe(0);

	await page.getByRole('button', { name: 'Listen live' }).click();
	await expect.poll(() => fixture.presence.includes(true)).toBe(true);
	await expect.poll(() => page.evaluate(() => navigator.mediaSession.metadata?.title)).toBe('Current Track');
	await page.waitForFunction(() => (document.querySelector('audio')?.currentTime ?? 0) > 0.2);
	await page.waitForFunction(() => {
		const canvas = document.querySelector('canvas');
		return !!canvas?.getContext('2d')?.getImageData(0, 0, canvas.width, canvas.height).data
			.some((value, index) => index % 4 === 3 && value > 180);
	});
	await page.getByRole('button', { name: /Vote for Waiting Track/ }).click();
	await expect(page.getByRole('button', { name: /Vote for Waiting Track/ })).toHaveAttribute('aria-pressed', 'true');
	await expect(page.getByRole('button', { name: 'Add to Liked Songs' })).toHaveCount(0);
	await expect(page.locator('audio')).toHaveCount(1);

	await page.getByRole('button', { name: 'Pause', exact: true }).click();
	await expect.poll(() => fixture.presence.at(-1)).toBe(false);
	await expect(page.getByRole('button', { name: 'Resume' })).toBeVisible();
	await page.getByRole('button', { name: 'Resume' }).click();
	await expect.poll(() => fixture.presence.at(-1)).toBe(true);
	expect(fixture.negotiations()).toBe(1);

	await page.setViewportSize({ width: 320, height: 640 });
	await page.addStyleTag({ content: 'html { font-size: 200% }' });
	expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(320);
});

test('private or disabled Radio shows the appropriate gate', async ({ page }) => {
	await page.route(`${api}/state`, (route) => route.fulfill({ status: 401, json: {} }));
	await page.goto('/radio');
	await expect(page.getByRole('heading', { name: 'Sign in to listen' })).toBeVisible();
	await expect(page.getByRole('link', { name: 'Sign in' })).toHaveAttribute('href', '/setup?from=radio');
	await page.unroute(`${api}/state`);
	await page.route(`${api}/state`, (route) => route.fulfill({ status: 404, json: {} }));
	await page.reload();
	await expect(page.getByRole('heading', { name: 'Radio unavailable' })).toBeVisible();
	await expect(page.getByRole('link', { name: 'Sign in' })).toHaveCount(0);
});

test('a Music listener can return from private Radio using Continue listening', async ({ page }) => {
	const state = stationState();
	const current = state.current;
	if (!current) throw new Error('Missing current station track');
	current.track.album = 'Live at the Observatory: The complete anniversary recordings with the Station Orchestra and special guests';
	state.recent = [{
		...current,
		id: 'previous',
		state: 'ended',
		track: { ...current.track, title: 'Previous Track' },
		startAtMs: current.startAtMs - current.track.durationMs,
		endAtMs: current.startAtMs
	}];
	const fixture = await wireStation(page, state);
	await page.route(`${api}/tracks/current/library-track`, async (route) => {
		const detail = await page.request.get('/api/v1/tracks/trk-101');
		const { id, favorite } = await detail.json();
		return route.fulfill({ json: { id, favorite } });
	});
	await page.emulateMedia({ reducedMotion: 'reduce' });
	await page.route(`${api}/availability`, (route) =>
		route.fulfill({ json: { enabled: true, public: false } })
	);
	await page.goto('/setup');
	await page.getByLabel('Username').fill(e2eUsername);
	await page.getByLabel('Password').fill(e2ePassword);
	await page.getByRole('button', { name: 'Sign in' }).click();
	await page.waitForURL('/');
	const homeActions = page.locator('.hero-actions');
	await expect(homeActions.getByRole('link', { name: 'Live Radio', exact: true })).toBeVisible();
	for (const width of [320, 390, 1280]) {
		await page.setViewportSize({ width, height: 720 });
		await expect.poll(() => homeActions.locator('.button').evaluateAll((buttons, minHeight) => {
			const [play, liked, radio] = buttons.map((button) => button.getBoundingClientRect());
			return play.y === liked.y && liked.y === radio.y &&
				play.height === liked.height && liked.height === radio.height && play.height >= minHeight &&
				liked.x - play.right >= 7.5 && radio.x - liked.right >= 7.5;
		}, width < 600 ? 48 : 44), { message: `Home actions share one row at ${width}px` }).toBe(true);
	}
	await page.setViewportSize({ width: 768, height: 1024 });
	await expect(page.getByRole('navigation', { name: 'Main' }).getByRole('link', { name: 'Radio', exact: true })).toBeVisible();
	await page.setViewportSize({ width: 1280, height: 900 });
	await page.goto('/album/alb-1');
	await page.locator('.album-hero .button--primary', { hasText: 'Play' }).click();
	const personal = page.getByRole('region', { name: 'Player', exact: true });
	const isPaused = () => page.evaluate(() => document.querySelector('audio')?.paused);
	await expect(personal.locator('.title')).toHaveText('Glass Meridian');
	await expect.poll(isPaused).toBe(false);

	await page.getByRole('navigation', { name: 'Main' }).getByRole('link', { name: 'Radio', exact: true }).click();
	const radioPlay = page.getByRole('button', { name: 'Play Radio', exact: true });
	await expect(radioPlay).toBeVisible();
	await expect(radioPlay).toHaveText('');
	await expect(page.locator('.station-status')).toHaveCount(0);
	await expect(page.getByRole('button', { name: 'Share Radio' })).toHaveCount(0);
	const radioTrack = page.getByRole('region', { name: 'Current Track' });
	const radioQueue = page.getByRole('region', { name: 'Queue', exact: true });
	const radioHistory = page.getByRole('region', { name: 'Recently played' });
	for (const width of [390, 1440]) {
		await page.setViewportSize({ width, height: 900 });
		await expect.poll(async () => {
			const trackBox = await radioTrack.boundingBox();
			const queueBox = await radioQueue.boundingBox();
			return !!trackBox && !!queueBox && queueBox.y >= trackBox.y + trackBox.height;
		}).toBe(true);
	}
	await expect.poll(async () => {
		const trackBox = await radioTrack.boundingBox();
		const queueBox = await radioQueue.boundingBox();
		const historyBox = await radioHistory.boundingBox();
		const progress = await radioTrack.getByRole('progressbar').boundingBox();
		const play = await radioPlay.boundingBox();
		return !!trackBox && !!queueBox && !!historyBox && !!progress && !!play
			&& historyBox.y >= queueBox.y + queueBox.height
			&& Math.abs(historyBox.x - queueBox.x) <= 1
			&& Math.abs(historyBox.width - trackBox.width) <= 1
			&& play.x >= progress.x + progress.width;
	}).toBe(true);
	const originalFavorite = (await (await page.request.get('/api/v1/tracks/trk-101')).json()).favorite === true;
	for (const [next, label] of [[true, 'Add to Liked Songs'], [false, 'Remove from Liked Songs']] as const) {
		const detail = await page.request.get('/api/v1/tracks/trk-101');
		if ((await detail.json()).favorite !== next) {
			const response = page.waitForResponse((res) => res.url().endsWith('/api/v1/tracks/trk-101/favorite') &&
				res.request().method() === (next ? 'PUT' : 'DELETE'));
			await radioTrack.getByRole('button', { name: label }).click();
			expect((await response).ok()).toBe(true);
		}
		await expect(radioTrack.getByRole('button', { name: next ? 'Remove from Liked Songs' : 'Add to Liked Songs' }))
			.toHaveAttribute('aria-pressed', String(next));
	}
	// Put the seed like back so later specs see the default Liked Songs.
	if (originalFavorite) {
		const response = page.waitForResponse((res) => res.url().endsWith('/api/v1/tracks/trk-101/favorite') &&
			res.request().method() === 'PUT');
		await radioTrack.getByRole('button', { name: 'Add to Liked Songs' }).click();
		expect((await response).ok()).toBe(true);
		await expect(radioTrack.getByRole('button', { name: 'Remove from Liked Songs' }))
			.toHaveAttribute('aria-pressed', 'true');
	}
	expect(fixture.negotiations()).toBe(0);
	expect(await isPaused()).toBe(false);

	const credits = radioTrack.locator('.credits');
	const creditsText = credits.locator('.credits-text');
	await expect(credits).toHaveCSS('white-space', 'nowrap');
	await expect(creditsText).toHaveCSS('animation-name', 'none');
	await radioPlay.click();
	await expect.poll(() => fixture.presence.includes(true)).toBe(true);
	const radioPause = radioTrack.getByRole('button', { name: 'Pause', exact: true });
	await expect(radioPause).toBeVisible();
	await expect(creditsText).toHaveCSS('animation-name', 'none');
	await page.emulateMedia({ reducedMotion: 'no-preference' });
	await expect(creditsText).toHaveCSS('animation-name', /credits-scroll$/);
	await expect.poll(() => creditsText.evaluate((text) =>
		new DOMMatrixReadOnly(getComputedStyle(text).transform).m41
	)).toBeLessThan(-1);
	await radioPause.click();
	await expect(creditsText).toHaveCSS('animation-name', 'none');
	await radioTrack.getByRole('button', { name: 'Resume', exact: true }).click();
	await expect(creditsText).toHaveCSS('animation-name', /credits-scroll$/);
	const station = page.getByRole('region', { name: 'Radio player' });
	await expect(station).toContainText('Current Track');
	await expect(page.getByRole('button', { name: /Stop listening/ })).toHaveCount(0);
	for (const width of [320, 390, 1280]) {
		await page.setViewportSize({ width, height: 900 });
		await expect.poll(() => station.evaluate((bar) => {
			const bounds = bar.getBoundingClientRect();
			return [...bar.querySelectorAll('.title, .play')].map((control) => {
				const rect = control.getBoundingClientRect();
				return rect.top >= bounds.top && rect.bottom <= bounds.bottom;
			});
		}), { message: `Radio player contents fit at ${width}px` }).toEqual([true, true]);
	}
	await page.getByRole('navigation', { name: 'Main' }).getByRole('link', { name: 'Home', exact: true }).click();
	await page.getByRole('button', { name: 'Resume Glass Meridian' }).click();
	await expect(personal.locator('.title')).toHaveText('Glass Meridian');
	await expect.poll(isPaused).toBe(false);
	await expect.poll(() => page.evaluate(() => navigator.mediaSession.metadata?.title)).toBe('Glass Meridian');
});

test('a playlist plays and shuffles directly over Radio without returning Home', async ({ page }) => {
	const fixture = await wireStation(page);
	await page.route(`${api}/availability`, (route) =>
		route.fulfill({ json: { enabled: true, public: false } })
	);
	await page.emulateMedia({ reducedMotion: 'reduce' });
	await page.setViewportSize({ width: 1280, height: 900 });
	await page.goto('/setup');
	await page.getByLabel('Username').fill(e2eUsername);
	await page.getByLabel('Password').fill(e2ePassword);
	await page.getByRole('button', { name: 'Sign in' }).click();
	await page.waitForURL('/');
	const name = `Radio Switch ${Date.now() % 100000}`;
	const created = await page.evaluate(async (playlistName) => {
		const state = await (await fetch('/api/v1/auth/state')).json();
		const response = await fetch('/api/v1/playlists', {
			method: 'POST',
			headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': state.csrfToken },
			body: JSON.stringify({ name: playlistName, trackIds: ['trk-105', 'trk-106'], isPublic: false })
		});
		return response.status;
	}, name);
	expect(created).toBe(201);

	await page.goto('/radio');
	const radioPlay = page.getByRole('button', { name: 'Play Radio', exact: true });
	await expect(radioPlay).toBeVisible();
	await radioPlay.click();
	const radioPlayer = page.getByRole('region', { name: 'Radio player' });
	await expect(radioPlayer).toBeVisible();
	await expect.poll(() => fixture.presence.at(-1)).toBe(true);

	// Play directly from a playlist card while Radio owns the station stream.
	await page.goto('/library/playlists');
	const play = page
		.locator('#main-content .playlist-card-wrap', { hasText: name })
		.getByRole('button', { name: `Play ${name}`, exact: true });
	await expect(play).toBeEnabled();
	await play.click();
	const personal = page.getByRole('region', { name: 'Player', exact: true });
	await expect(personal.locator('.title')).toHaveText('Tidal Notions');
	await expect.poll(() => page.evaluate(() => document.querySelector('audio')?.paused)).toBe(false);
	await expect(radioPlayer).toHaveCount(0);
	await expect(page.locator('audio')).toHaveAttribute('src', /\/tracks\/trk-105\/stream/);

	// Restart Radio, then Shuffle from the playlist page: the preference must
	// survive the Radio preemption instead of silently playing in order.
	await page.goto('/radio');
	await radioPlay.click();
	await expect(radioPlayer).toBeVisible();
	await expect.poll(() => fixture.presence.at(-1)).toBe(true);
	await page.goto('/library/playlists');
	await page.locator('.playlist-card', { hasText: name }).click();
	await page.waitForURL(/\/playlist\/pl-/);
	const shuffle = page
		.getByRole('group', { name: 'Playlist actions' })
		.getByRole('button', { name: 'Shuffle' });
	await expect(shuffle).toBeEnabled();
	await shuffle.click();
	await expect(personal.locator('.title')).toHaveText('Tidal Notions');
	await expect.poll(() => page.evaluate(() => document.querySelector('audio')?.paused)).toBe(false);
	await expect(radioPlayer).toHaveCount(0);
	await expect(personal.getByRole('button', { name: 'Shuffle' })).toHaveAttribute('aria-pressed', 'true');
});

test('Play on waits for a live target and transfers a paused station without starting audio', async ({ page, browser, baseURL }) => {
	const context = await browser.newContext({ baseURL });
	try {
		const target = await context.newPage();
		const station = await wireStation(page);
		const targetStation = await wireStation(target);
		for (const tab of [page, target]) {
			await tab.route(`${api}/availability`, (route) =>
				route.fulfill({ json: { enabled: true, public: false } })
			);
			await tab.goto('/setup');
			await tab.getByLabel('Username').fill(e2eUsername);
			await tab.getByLabel('Password').fill(e2ePassword);
			await tab.getByRole('button', { name: 'Sign in' }).click();
			await tab.waitForURL('/');
			await tab.getByRole('navigation', { name: 'Main' }).getByRole('link', { name: 'Radio', exact: true }).click();
			await expect(tab.getByRole('button', { name: 'Play Radio', exact: true })).toBeVisible();
		}
		const snapshot = async (tab: Page) => {
			const id = await tab.evaluate(() => sessionStorage.getItem('music.clientId') ?? '');
			const response = await tab.request.get(`/api/v1/devices?clientId=${encodeURIComponent(id)}`);
			const value = normalizeSnapshot(await response.json());
			if (!value) throw new Error('Invalid Devices snapshot');
			return value;
		};
		for (const tab of [page, target]) {
			await expect.poll(async () => (await snapshot(tab)).devices
				.find((device) => device.thisDevice)?.capabilities.supportsStation).toBe(true);
		}
		const sourceId = (await snapshot(page)).devices.find((device) => device.thisDevice)?.id;
		const targetId = (await snapshot(target)).devices.find((device) => device.thisDevice)?.id;
		expect(sourceId).toBeTruthy();
		expect(targetId).toBeTruthy();
		expect(targetId).not.toBe(sourceId);
		const transferTo = async (tab: Page, id: string | undefined) => {
			const mini = tab.getByRole('region', { name: 'Radio player' });
			await mini.getByRole('button', { name: /Play on/ }).click();
			const row = tab.getByRole('dialog').locator(`button[data-device-id="${id}"]`);
			await expect(row).not.toHaveAttribute('aria-disabled', 'true');
			await row.click();
		};

		await page.getByRole('button', { name: 'Play Radio', exact: true }).click();
		await expect.poll(() => station.presence.at(-1)).toBe(true);
		await expect.poll(async () => (await snapshot(page)).station?.playing).toBe(true);
		await target.evaluate(() => {
			const play = HTMLMediaElement.prototype.play;
			sessionStorage.setItem('testBlockRadioPlayback', '1');
			HTMLMediaElement.prototype.play = function () {
				return sessionStorage.getItem('testBlockRadioPlayback') === '1'
					? Promise.reject(new DOMException('A tap is required.', 'NotAllowedError'))
					: play.call(this);
			};
		});
		await transferTo(page, targetId);
		const retry = target.getByRole('region', { name: 'Radio player' }).getByRole('button', { name: 'Tap to listen' });
		await expect(retry).toBeVisible();
		expect((await snapshot(page)).activeDeviceId).toBe(sourceId);
		expect(await page.evaluate(() => document.querySelector('audio')?.paused)).toBe(false);
		await target.evaluate(() => sessionStorage.removeItem('testBlockRadioPlayback'));
		await retry.click();
		await expect.poll(() => targetStation.presence.at(-1)).toBe(true);
		await expect.poll(async () => (await snapshot(page)).activeDeviceId).toBe(targetId);
		await expect.poll(() => page.evaluate(() => document.querySelector('audio')?.paused)).toBe(true);

		await target.getByRole('button', { name: 'Pause', exact: true }).click();
		await expect.poll(async () => (await snapshot(target)).station?.playing).toBe(false);
		const previousNegotiations = station.negotiations();
		await transferTo(target, sourceId);
		await expect.poll(async () => (await snapshot(target)).activeDeviceId).toBe(sourceId);
		expect(station.negotiations()).toBe(previousNegotiations);
		expect(await page.evaluate(() => document.querySelector('audio')?.paused)).toBe(true);
	} finally {
		await context.close();
	}
});

test('a Party host can listen to Radio and switch back to the queue', async ({ page }) => {
	test.skip(!isComposed, 'Requires the integrated station enabled in the Go service.');
	const fixture = await wireStation(page);
	await page.goto('/setup');
	await page.getByLabel('Username').fill(e2eUsername);
	await page.getByLabel('Password').fill(e2ePassword);
	await page.getByRole('button', { name: 'Sign in' }).click();
	await page.waitForURL('/');
	await page.goto('/settings');
	const publicRadio = page.getByRole('switch', { name: 'Public Radio', exact: true });
	await expect(publicRadio).not.toBeChecked();
	await publicRadio.click();
	const availability = () => page.request.get('/api/v1/radio/availability').then((r) => r.json());
	await expect.poll(async () => (await availability()).public).toBe(true);
	await publicRadio.click();
	await expect.poll(async () => (await availability()).public).toBe(false);
	await page.goto('/party');
	await page.getByLabel('Party name').fill('Radio listening test');
	await page.getByRole('button', { name: 'Start a party', exact: true }).click();
	await expect(page.locator('.party-hub')).toBeVisible();
	await expect(page.locator('dialog[open]')).toHaveCount(0);
	const switchSource = page.getByRole('button', { name: 'Switch to Live Radio' });
	for (const width of [320, 390, 768, 1440]) {
		await page.setViewportSize({ width, height: 844 });
		const row = switchSource.locator('..');
		const bounds = await row.boundingBox();
		const action = await switchSource.boundingBox();
		const text = await row.locator('div').first().boundingBox();
		if (!bounds || !action || !text) throw new Error('Missing Party listening source bounds');
		expect(action.height).toBeGreaterThanOrEqual(44);
		expect(action.x + action.width).toBeLessThanOrEqual(bounds.x + bounds.width + 1);
		expect(Math.max(action.x - text.x - text.width, action.y - text.y - text.height))
			.toBeGreaterThanOrEqual(7.5);
	}
	await switchSource.click();
	await expect(page.getByRole('button', { name: 'Switch to queue' })).toBeVisible();
	// A radio room replaces the normal player bar with the station player.
	const partyPlayer = page.getByRole('region', { name: 'Radio player', exact: true });
	await expect(partyPlayer).toBeVisible();
	await partyPlayer.locator('.play').click();
	await expect.poll(() => fixture.presence.at(-1)).toBe(true);
	await expect.poll(async () => (await partyPlayer.locator('.play').getAttribute('aria-label'))).toBe(
		'Pause Radio'
	);
	await partyPlayer.locator('.play').click();
	await expect.poll(() => fixture.presence.at(-1)).toBe(false);
	await expect.poll(async () => (await partyPlayer.locator('.play').getAttribute('aria-label'))).toBe(
		'Resume Radio'
	);
	await partyPlayer.locator('.play').click();
	await expect.poll(() => fixture.presence.at(-1)).toBe(true);
	// Switching back restores the shared queue player and stops local radio.
	await page.getByRole('button', { name: 'Switch to queue' }).click();
	await expect.poll(() => fixture.presence.at(-1)).toBe(false);
	await expect.poll(() => page.evaluate(() => document.querySelector('audio')?.paused)).toBe(true);
	await expect(page.getByRole('region', { name: 'Radio player' })).toHaveCount(0);
	await expect(page.locator('.party-hub')).toBeVisible();
});

test('ending a Radio party leaves the station playing as personal Radio', async ({ page }) => {
	test.skip(!isComposed, 'Requires the integrated station enabled in the Go service.');
	const fixture = await wireStation(page);
	await page.route(`${api}/availability`, (route) =>
		route.fulfill({ json: { enabled: true, public: false } })
	);
	await page.goto('/setup');
	await page.getByLabel('Username').fill(e2eUsername);
	await page.getByLabel('Password').fill(e2ePassword);
	await page.getByRole('button', { name: 'Sign in' }).click();
	await page.waitForURL('/');
	await page.goto('/party');
	await page.getByLabel('Party name').fill('Radio handoff');
	await page.getByRole('button', { name: 'Start a party', exact: true }).click();
	await expect(page.locator('.party-hub')).toBeVisible();
	await page.getByRole('button', { name: 'Switch to Live Radio' }).click();
	await expect(page.getByRole('button', { name: 'Switch to queue' })).toBeVisible();
	const partyPlayer = page.getByRole('region', { name: 'Radio player', exact: true });
	await expect(partyPlayer).toBeVisible();
	await partyPlayer.locator('.play').click();
	await expect.poll(() => fixture.presence.at(-1)).toBe(true);
	await expect.poll(() => page.evaluate(() => document.querySelector('audio')?.paused)).toBe(false);
	await page.getByRole('button', { name: 'End party', exact: true }).click();
	await page.getByRole('button', { name: 'End party for everyone', exact: true }).click();
	await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
	// The station stays audible without a pause or restart and is ordinary
	// personal Radio again.
	await expect(partyPlayer).toBeVisible();
	expect(await page.evaluate(() => document.querySelector('audio')?.paused)).toBe(false);
	await page.getByRole('navigation', { name: 'Main' }).getByRole('link', { name: 'Radio', exact: true }).click();
	await expect(page.getByRole('heading', { level: 1, name: 'Radio' })).toBeVisible();
	await expect(page.getByText('Party is using this player.')).toHaveCount(0);
	await expect(page.getByRole('button', { name: 'Pause', exact: true })).toBeEnabled();
	await expect.poll(() => fixture.presence.at(-1)).toBe(true);
	expect(fixture.negotiations()).toBe(1);
});
