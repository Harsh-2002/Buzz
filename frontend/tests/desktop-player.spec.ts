import { expect, test, type APIRequestContext, type Page } from '@playwright/test';
import {
	e2ePassword,
	e2eSecondPassword,
	e2eSecondUsername,
	e2eUsername,
	isComposed
} from './e2e-env.ts';

test.skip(isComposed, 'Requires the fixture app, its deterministic library, and Party rooms.');

const ALBUM = ['Glass Meridian', 'Paper Orbit', 'Low Tide Letters', 'Meridian Reprise'];

async function signIn(page: Page): Promise<void> {
	await page.goto('/setup');
	const button = page.getByRole('button', { name: 'Sign in' });
	await button.waitFor({ state: 'visible' });
	await page.getByLabel('Username').fill(e2eUsername);
	await page.getByLabel('Password').fill(e2ePassword);
	await button.click();
	await page.waitForURL('/');
	await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
}

async function playAlbum(page: Page): Promise<void> {
	await page.goto('/album/alb-1');
	await page.locator('.album-hero .button--primary', { hasText: 'Play' }).click();
	await expect(page.locator('.player .title')).toHaveText('Glass Meridian');
	await expect
		.poll(() => page.evaluate(() => !document.querySelector('audio')?.paused), {
			timeout: 10_000
		})
		.toBe(true);
}

interface StoredQueue {
	index: number;
	titles: string[];
	context: { kind?: string; title?: string; href?: string; id?: string } | null;
}

async function storedQueue(page: Page): Promise<StoredQueue> {
	return page.evaluate(() => {
		const key = Object.keys(localStorage).find((entry) => entry.startsWith('music.queue.'));
		if (!key) return { index: -1, titles: [], context: null };
		const stored = JSON.parse(localStorage.getItem(key) ?? '{}') as {
			index?: number;
			items?: Array<{ title?: string }>;
			context?: StoredQueue['context'];
		};
		return {
			index: stored.index ?? -1,
			titles: (stored.items ?? []).map((item) => item.title ?? ''),
			context: stored.context ?? null
		};
	});
}

function playerBar(page: Page) {
	return page.getByRole('region', { name: 'Player', exact: true });
}

function startRequests(page: Page): Array<{ trackId?: string; positionMs?: number }> {
	const requests: Array<{ trackId?: string; positionMs?: number }> = [];
	page.on('request', (request) => {
		if (new URL(request.url()).pathname !== '/api/v1/playback/start') return;
		try {
			requests.push(request.postDataJSON() as { trackId?: string; positionMs?: number });
		} catch {
			// A malformed body is the server's problem, not this assertion helper's.
		}
	});
	return requests;
}

async function csrfToken(request: APIRequestContext): Promise<string> {
	const response = await request.get('/api/v1/auth/state');
	expect(response.ok()).toBe(true);
	return ((await response.json()) as { csrfToken: string }).csrfToken;
}

async function signInRequest(
	request: APIRequestContext,
	origin: string,
	username: string,
	password: string
): Promise<void> {
	const response = await request.post('/api/v1/auth/password', {
		headers: { Origin: origin },
		data: {
			username,
			password,
			deviceId: `desktop-player-${Math.random().toString(36).slice(2, 10)}`
		}
	});
	expect(response.ok()).toBe(true);
}

async function leaseToPartyRoom(page: Page): Promise<{ roomId: string; invite: string }> {
	const origin = new URL(page.url()).origin;
	const headers = { Origin: origin, 'X-CSRF-Token': await csrfToken(page.request) };
	const created = await page.request.post('/api/v1/party/rooms', { headers });
	expect(created.status()).toBe(201);
	const seed = (await created.json()) as {
		room: { id: string; revision: number };
		invite: string;
	};
	const roomId = seed.room.id;
	const added = await page.request.post(`/api/v1/party/rooms/${roomId}/queue`, {
		headers,
		data: { trackId: 'trk-101', revision: seed.room.revision }
	});
	expect(added.ok()).toBe(true);
	const snapshot = (await added.json()) as {
		revision: number;
		entries: Array<{ id: string }>;
	};
	const written = await page.request.put(`/api/v1/party/rooms/${roomId}/playback`, {
		headers,
		data: {
			entryId: snapshot.entries[0].id,
			playing: true,
			positionMs: 0,
			revision: snapshot.revision
		}
	});
	expect(written.ok()).toBe(true);
	return { roomId, invite: seed.invite };
}

test.describe('desktop player bar', () => {
	test.use({ viewport: { width: 1440, height: 900 } });

	test('fills the desktop bar without moving the compact player', async ({ page }) => {
		await signIn(page);
		await playAlbum(page);
		const bar = playerBar(page);
		const shuffle = bar.getByRole('button', { name: 'Shuffle', exact: true });
		const repeat = bar.getByRole('button', { name: 'Repeat: off', exact: true });
		const seek = bar.getByRole('slider', { name: 'Seek', exact: true });
		const volume = bar.getByRole('slider', { name: 'Volume', exact: true });
		const mute = bar.getByRole('button', { name: 'Mute', exact: true });

		await expect(shuffle).toBeVisible();
		await expect(shuffle).toHaveAttribute('aria-pressed', 'false');
		await expect(repeat).toBeVisible();
		await expect(repeat).toHaveAttribute('aria-pressed', 'false');
		await expect(seek).toBeVisible();
		await expect(volume).toBeVisible();
		await expect(mute).toBeVisible();
		await expect(bar.getByLabel('More player options', { exact: true })).toBeVisible();
		await expect(bar.getByRole('link', { name: 'Queue', exact: true })).toBeVisible();
		await expect(bar.locator('.time')).toHaveText(/0:\d\d \/ 3:3\d/);

		await expect
			.poll(async () => (await storedQueue(page)).context)
			.toEqual({
				kind: 'album',
				id: 'alb-1',
				title: 'Glass Meridian',
				href: '/album/alb-1'
			});

		// The top strip is the desktop seek control.
		await seek.evaluate((element) => {
			const input = element as HTMLInputElement;
			input.value = '60000';
			input.dispatchEvent(new Event('input', { bubbles: true }));
		});
		await expect
			.poll(() =>
				page.locator('audio').evaluate((audio: HTMLAudioElement) => audio.currentTime)
			)
			.toBeGreaterThan(58);
		await seek.focus();
		await page.keyboard.press('Home');
		await expect
			.poll(() =>
				page.locator('audio').evaluate((audio: HTMLAudioElement) => audio.currentTime)
			)
			.toBeLessThan(2);

		// The phone mini player keeps its own layout and controls.
		await page.setViewportSize({ width: 390, height: 844 });
		await expect(shuffle).toBeHidden();
		await expect(repeat).toBeHidden();
		await expect(seek).toBeHidden();
		await expect(bar.getByRole('button', { name: 'Next', exact: true })).toBeHidden();
		await expect(bar.locator('.play')).toBeVisible();
		await expect(bar.locator('.meta')).toBeVisible();
	});

	test('player menu replaces upcoming without restarting the current stream', async ({ page }) => {
		const starts = startRequests(page);
		await signIn(page);
		await playAlbum(page);
		const bar = playerBar(page);
		const audio = page.locator('audio');
		const before = starts.length;
		const source = await audio.evaluate((element: HTMLAudioElement) => element.currentSrc);

		await bar.getByLabel('More player options', { exact: true }).click();
		const menu = page.getByRole('menu', { name: 'Player options' });
		await expect(menu).toBeVisible();
		await menu.getByRole('menuitem', { name: 'Play similar', exact: true }).click();
		await expect(menu).toBeHidden();
		await expect(bar.locator('.title')).toHaveText('Glass Meridian');
		expect(await audio.evaluate((element: HTMLAudioElement) => element.currentSrc)).toBe(source);
		expect(await audio.evaluate((element: HTMLAudioElement) => element.paused)).toBe(false);
		await page.waitForTimeout(300);
		expect(starts.length).toBe(before);

		await expect.poll(async () => (await storedQueue(page)).titles.length).toBeGreaterThan(4);
		const stored = await storedQueue(page);
		expect(stored.titles[0]).toBe('Glass Meridian');
		expect(stored.context).toMatchObject({
			kind: 'similar',
			title: 'Similar to “Glass Meridian”'
		});
	});

	test('keyboard reaches the new controls in DOM order and opens the menu', async ({ page }) => {
		await signIn(page);
		await playAlbum(page);
		const bar = playerBar(page);
		const shuffle = bar.getByRole('button', { name: 'Shuffle', exact: true });
		await bar.locator('.meta').focus();
		await page.keyboard.press('Tab');
		await expect(shuffle).toBeFocused();
		await page.keyboard.press('Enter');
		await expect(shuffle).toHaveAttribute('aria-pressed', 'true');

		await page.keyboard.press('Tab');
		await expect(bar.getByRole('button', { name: 'Previous', exact: true })).toBeFocused();
		await page.keyboard.press('Tab');
		await expect(bar.locator('.play')).toBeFocused();
		await page.keyboard.press('Tab');
		await expect(bar.getByRole('button', { name: 'Next', exact: true })).toBeFocused();
		await page.keyboard.press('Tab');
		await expect(bar.getByRole('button', { name: 'Repeat: off', exact: true })).toBeFocused();
		await page.keyboard.press('Enter');
		await expect(
			bar.getByRole('button', { name: 'Repeat: all', exact: true })
		).toBeFocused();

		const more = bar.getByLabel('More player options', { exact: true });
		await more.focus();
		await page.keyboard.press('Enter');
		const menu = page.getByRole('menu', { name: 'Player options' });
		await expect(menu).toBeVisible();
		await expect(menu.getByRole('menuitem', { name: 'Play similar', exact: true })).toBeFocused();
		await page.keyboard.press('ArrowDown');
		await expect(menu.getByRole('menuitem', { name: 'Go to album', exact: true })).toBeFocused();
		await page.keyboard.press('Escape');
		await expect(menu).toBeHidden();
		await expect(more).toBeFocused();
	});

	test('shuffle keeps the current track, restores the order, and persists', async ({ page }) => {
		// Shuffle is account state: the server shuffles upcoming entries and
		// this client adopts the order (with the localStorage key kept as the
		// offline cache of the last-known value).
		await signIn(page);
		await playAlbum(page);
		const bar = playerBar(page);
		const shuffle = bar.getByRole('button', { name: 'Shuffle', exact: true });

		const before = await storedQueue(page);
		expect(before.titles).toEqual(ALBUM);
		expect(before.index).toBe(0);
		await shuffle.click();
		await expect(shuffle).toHaveAttribute('aria-pressed', 'true');
		const shuffled = await storedQueue(page);
		expect(shuffled.index).toBe(0);
		expect(shuffled.titles[0]).toBe('Glass Meridian');
		expect([...shuffled.titles].sort()).toEqual([...ALBUM].sort());
		expect(await page.evaluate(() => localStorage.getItem('music.shuffle'))).toBe('true');
		await expect(bar.locator('.title')).toHaveText('Glass Meridian');

		await shuffle.click();
		await expect(shuffle).toHaveAttribute('aria-pressed', 'false');
		await expect.poll(async () => (await storedQueue(page)).titles).toEqual(ALBUM);

		// Turning shuffle on again reshuffles the current upcoming set. The
		// server permutation of three upcoming tracks can coincide with the
		// original order, so retry the toggle a bounded number of times.
		const isShuffled = (titles: string[]) =>
			titles[0] === 'Glass Meridian' &&
			[...titles].sort().join() === [...ALBUM].sort().join() &&
			titles.join() !== ALBUM.join();
		let again = await storedQueue(page);
		for (let attempt = 0; attempt < 4 && !isShuffled(again.titles); attempt += 1) {
			await shuffle.click();
			await expect(shuffle).toHaveAttribute('aria-pressed', 'true');
			again = await storedQueue(page);
			if (isShuffled(again.titles)) break;
			await shuffle.click();
			await expect(shuffle).toHaveAttribute('aria-pressed', 'false');
			await expect.poll(async () => (await storedQueue(page)).titles).toEqual(ALBUM);
			again = await storedQueue(page);
		}
		expect(again.titles[0]).toBe('Glass Meridian');
		expect(isShuffled(again.titles)).toBe(true);

		await page.reload();
		await expect(page.locator('.player .title')).toHaveText('Glass Meridian');
		// The album page now has its own Shuffle action, so scope to the player bar.
		await expect(playerBar(page).getByRole('button', { name: 'Shuffle', exact: true })).toHaveAttribute(
			'aria-pressed',
			'true'
		);
	});

	test('repeat cycles off, all, one; volume and mute reach the audio element', async ({ page }) => {
		await signIn(page);
		await playAlbum(page);
		const bar = playerBar(page);
		const repeat = bar.getByRole('button', { name: 'Repeat: off', exact: true });

		await repeat.click();
		await expect(
			bar.getByRole('button', { name: 'Repeat: all', exact: true })
		).toHaveAttribute('aria-pressed', 'true');
		await bar.getByRole('button', { name: 'Repeat: all', exact: true }).click();
		await expect(bar.getByRole('button', { name: 'Repeat: one', exact: true })).toBeVisible();
		await expect(
			bar.getByRole('button', { name: 'Repeat: one', exact: true }).locator('.repeat-one')
		).toHaveText('1');
		await bar.getByRole('button', { name: 'Repeat: one', exact: true }).click();
		const repeatOff = bar.getByRole('button', { name: 'Repeat: off', exact: true });
		await expect(repeatOff).toHaveAttribute('aria-pressed', 'false');

		const volume = bar.getByRole('slider', { name: 'Volume', exact: true });
		await volume.evaluate((element) => {
			const input = element as HTMLInputElement;
			input.value = '35';
			input.dispatchEvent(new Event('input', { bubbles: true }));
		});
		await expect
			.poll(() =>
				page.locator('audio').evaluate((audio: HTMLAudioElement) => Number(audio.volume.toFixed(2)))
			)
			.toBe(0.35);
		expect(await page.evaluate(() => localStorage.getItem('music.volume'))).toBe('0.35');

		await bar.getByRole('button', { name: 'Mute', exact: true }).click();
		await expect(bar.getByRole('button', { name: 'Unmute', exact: true })).toHaveAttribute(
			'aria-pressed',
			'true'
		);
		expect(await page.locator('audio').evaluate((audio: HTMLAudioElement) => audio.muted)).toBe(true);
		await bar.getByRole('button', { name: 'Unmute', exact: true }).click();
		expect(await page.locator('audio').evaluate((audio: HTMLAudioElement) => audio.muted)).toBe(false);
		expect(await page.locator('audio').evaluate((audio: HTMLAudioElement) => audio.volume)).toBeCloseTo(
			0.35,
			2
		);

		// Volume 0 mutes; dragging up unmutes.
		await volume.evaluate((element) => {
			const input = element as HTMLInputElement;
			input.value = '0';
			input.dispatchEvent(new Event('input', { bubbles: true }));
		});
		await expect(bar.getByRole('button', { name: 'Unmute', exact: true })).toBeVisible();
		await volume.evaluate((element) => {
			const input = element as HTMLInputElement;
			input.value = '60';
			input.dispatchEvent(new Event('input', { bubbles: true }));
		});
		await expect(bar.getByRole('button', { name: 'Mute', exact: true })).toBeVisible();

		await page.reload();
		await expect(page.getByRole('slider', { name: 'Volume', exact: true })).toHaveValue('60');
		await expect(page.getByRole('button', { name: 'Mute', exact: true })).toBeVisible();
		await expect
			.poll(() => page.locator('audio').evaluate((audio: HTMLAudioElement) => audio.volume))
			.toBeCloseTo(0.6, 2);
	});

	test('keyboard shortcuts work outside fields and stay out of typing', async ({ page }) => {
		await signIn(page);
		await playAlbum(page);
		const bar = playerBar(page);
		const shuffle = bar.getByRole('button', { name: 'Shuffle', exact: true });

		await page.evaluate(() => (document.activeElement as HTMLElement | null)?.blur());
		await page.keyboard.press('s');
		await expect(shuffle).toHaveAttribute('aria-pressed', 'true');
		await page.keyboard.press('r');
		await expect(bar.getByRole('button', { name: 'Repeat: all', exact: true })).toBeVisible();
		await page.keyboard.press('r');
		await expect(bar.getByRole('button', { name: 'Repeat: one', exact: true })).toBeVisible();
		await page.keyboard.press('m');
		await expect(bar.getByRole('button', { name: 'Unmute', exact: true })).toBeVisible();
		await page.keyboard.press('m');
		await expect(bar.getByRole('button', { name: 'Mute', exact: true })).toBeVisible();

		await page.goto('/search');
		const input = page.getByLabel('Search your library');
		await input.fill('');
		await input.focus();
		await page.keyboard.press('s');
		await expect(input).toHaveValue('s');
		await expect(bar.getByRole('button', { name: 'Shuffle', exact: true })).toHaveAttribute(
			'aria-pressed',
			'true'
		);
	});

	test('shuffle toggled during a pending start keeps the chosen track and plays once', async ({
		page
	}) => {
		const starts = startRequests(page);
		await signIn(page);
		const gate = Promise.withResolvers<void>();
		await page.route('**/api/v1/playback/start', async (route) => {
			await gate.promise;
			await route.continue();
		});
		await page.goto('/album/alb-1');
		await page.locator('.album-hero .button--primary', { hasText: 'Play' }).click();
		await expect(page.locator('.player .title')).toHaveText('Glass Meridian');
		await expect.poll(() => starts.length).toBe(1);
		expect(starts[0]).toMatchObject({ trackId: 'trk-101' });

		const bar = playerBar(page);
		const shuffleBtn = bar.getByRole('button', { name: 'Shuffle', exact: true });
		await shuffleBtn.click();
		const shuffledWhilePending = async () =>
			(await storedQueue(page)).titles.join() !== ALBUM.join();
		for (let attempt = 0; attempt < 4 && !(await shuffledWhilePending().catch(() => false)); attempt += 1) {
			try {
				await expect
					.poll(shuffledWhilePending, { timeout: 2_500 })
					.toBe(true);
			} catch {
				await shuffleBtn.click();
				await expect(shuffleBtn).toHaveAttribute('aria-pressed', 'false');
				await shuffleBtn.click();
				await expect(shuffleBtn).toHaveAttribute('aria-pressed', 'true');
			}
		}
		await expect.poll(shuffledWhilePending, { timeout: 10_000 }).toBe(true);
		const during = await storedQueue(page);
		expect(during.index).toBe(0);
		expect(during.titles[0]).toBe('Glass Meridian');

		gate.resolve();
		await expect
			.poll(() => page.locator('audio').evaluate((audio: HTMLAudioElement) => !audio.paused), {
				timeout: 10_000
			})
			.toBe(true);
		await expect(bar.locator('.title')).toHaveText('Glass Meridian');
		await expect.poll(() => starts.length).toBe(1);
	});

	test('repeat changed during the natural-end stop still decides the next track', async ({
		page
	}) => {
		const starts = startRequests(page);
		await signIn(page);
		await playAlbum(page);
		const bar = playerBar(page);
		const next = bar.getByRole('button', { name: 'Next', exact: true });
		for (const title of ['Paper Orbit', 'Low Tide Letters', 'Meridian Reprise']) {
			await next.click();
			await expect(bar.locator('.title')).toHaveText(title);
		}
		// Wait until the last start has attached its stream. Ending the element
		// while that start is still pending would cancel it before it has a
		// play session, so the stop this test gates would never be requested.
		await expect
			.poll(() =>
				page
					.locator('audio')
					.evaluate((audio: HTMLAudioElement) =>
						audio.currentSrc.includes('/tracks/trk-104/stream')
					)
			)
			.toBe(true);
		const before = starts.length;

		const gate = Promise.withResolvers<void>();
		await page.route('**/api/v1/playback/stop', async (route) => {
			await gate.promise;
			await route.continue();
		});
		const stopRequest = page.waitForRequest(
			(request) =>
				new URL(request.url()).pathname === '/api/v1/playback/stop' &&
				request.postDataJSON()?.completed === true
		);
		await page.locator('audio').evaluate((audio) =>
			audio.dispatchEvent(new Event('ended'))
		);
		await stopRequest;
		await bar.getByRole('button', { name: 'Repeat: off', exact: true }).click();
		await expect(bar.getByRole('button', { name: 'Repeat: all', exact: true })).toBeVisible();
		gate.resolve();
		await expect(bar.locator('.title')).toHaveText('Glass Meridian');
		await expect.poll(() => starts.length).toBe(before + 1);
		expect(starts.at(-1)).toMatchObject({ trackId: 'trk-101', positionMs: 0 });
		await expect.poll(async () => (await storedQueue(page)).index).toBe(0);
	});

	test('repeat one replays the same track, records a start, and manual Next advances', async ({
		page
	}) => {
		const starts = startRequests(page);
		const historyStarts: string[] = [];
		let recommendationRequests = 0;
		page.on('request', (request) => {
			const path = new URL(request.url()).pathname;
			if (path === '/api/v1/recommendations/next') {
				recommendationRequests += 1;
				return;
			}
			if (path !== '/api/v1/history/events') return;
			try {
				const body = request.postDataJSON() as {
					events?: Array<{ event?: string; trackId?: string }>;
				};
				for (const event of body.events ?? []) {
					if (event.event === 'start' && event.trackId) historyStarts.push(event.trackId);
				}
			} catch {
				// Ignore malformed fixture requests.
			}
		});
		await signIn(page);
		await playAlbum(page);
		const bar = playerBar(page);
		await bar.getByRole('button', { name: 'Repeat: off', exact: true }).click();
		await bar.getByRole('button', { name: 'Repeat: all', exact: true }).click();
		await expect(bar.getByRole('button', { name: 'Repeat: one', exact: true })).toBeVisible();
		const historyStartsFor = (trackId: string) =>
			historyStarts.filter((id) => id === trackId).length;
		await bar.getByRole('button', { name: 'Next', exact: true }).click();
		await expect(bar.locator('.title')).toHaveText('Paper Orbit');
		// Wait for the manual Next start to be recorded before ending the track.
		// Dispatching ended while that start is still pending cancels it, so only
		// the replay start would reach history and the count below would be one.
		await expect.poll(() => historyStartsFor('trk-102')).toBeGreaterThanOrEqual(1);
		const baseline = starts.length;
		const historyBaseline = historyStartsFor('trk-102');
		const recommendationBaseline = recommendationRequests;

		await page.locator('audio').evaluate((audio) =>
			audio.dispatchEvent(new Event('ended'))
		);
		await expect(bar.locator('.title')).toHaveText('Paper Orbit');
		await expect.poll(() => starts.length).toBe(baseline + 1);
		expect(starts.at(-1)).toMatchObject({ trackId: 'trk-102', positionMs: 0 });
		await expect
			.poll(() => historyStartsFor('trk-102'))
			.toBe(historyBaseline + 1);
		// A repeat-one end must never ask for a recommendation. The replay start
		// above is only requested after that branch would have run, so checking
		// here needs no fixed observation window.
		expect(recommendationRequests).toBe(recommendationBaseline);

		await bar.getByRole('button', { name: 'Next', exact: true }).click();
		await expect(bar.locator('.title')).toHaveText('Low Tide Letters');
	});
});

test.describe('player geometry', () => {
	for (const viewport of [
		{ width: 1440, height: 900 },
		{ width: 1280, height: 800 },
		{ width: 1024, height: 768 }
	] as const) {
		test(`reserves the 96px bar at ${viewport.width}`, async ({ page }) => {
			await page.setViewportSize({ width: viewport.width, height: viewport.height });
			await signIn(page);
			await playAlbum(page);
			const bar = playerBar(page);
			const shuffle = bar.getByRole('button', { name: 'Shuffle', exact: true });
			const previous = bar.getByRole('button', { name: 'Previous', exact: true });
			const repeat = bar.getByRole('button', { name: 'Repeat: off', exact: true });
			const volume = bar.getByRole('slider', { name: 'Volume', exact: true });
			const seek = bar.getByRole('slider', { name: 'Seek', exact: true });

			const playerBox = await bar.boundingBox();
			expect(playerBox).not.toBeNull();
			expect(playerBox!.height).toBeCloseTo(96, 0);
			expect(playerBox!.x).toBeCloseTo(0, 0);
			expect(playerBox!.width).toBeCloseTo(viewport.width, 0);

			for (const control of [
				shuffle,
				previous,
				bar.locator('.play'),
				bar.getByRole('button', { name: 'Next', exact: true }),
				repeat,
				bar.getByRole('button', { name: 'Mute', exact: true }),
				bar.getByRole('link', { name: 'Queue', exact: true }),
				bar.getByLabel('More player options', { exact: true })
			]) {
				const box = await control.boundingBox();
				expect(box).not.toBeNull();
				expect(box!.width).toBeGreaterThanOrEqual(44);
				expect(box!.height).toBeGreaterThanOrEqual(44);
				// Below the 16 px seek strip, with comfortable room under the
				// control: the bar's content never sits against its bottom edge.
				expect(box!.y).toBeGreaterThanOrEqual(playerBox!.y + 16 + 12);
				expect(box!.y + box!.height).toBeLessThanOrEqual(playerBox!.y + 96 - 12);
			}
			const coverBox = await bar.locator('.art').boundingBox();
			expect(coverBox).not.toBeNull();
			expect(coverBox!.y + coverBox!.height).toBeLessThanOrEqual(playerBox!.y + 96 - 12);
			expect(coverBox!.y - (playerBox!.y + 16)).toBeGreaterThanOrEqual(12);

			const stripBox = await seek.boundingBox();
			expect(stripBox).not.toBeNull();
			expect(stripBox!.height).toBeCloseTo(24, 0);
			expect(stripBox!.width).toBeCloseTo(viewport.width, 0);
			const volumeBox = await volume.boundingBox();
			expect(volumeBox).not.toBeNull();
			expect(volumeBox!.width).toBe(viewport.width >= 1280 ? 88 : 72);

			const metaBox = await bar.locator('.meta').boundingBox();
			const transportBox = await bar.locator('.transport').boundingBox();
			const extrasBox = await bar.locator('.extras').boundingBox();
			expect(metaBox).not.toBeNull();
			expect(transportBox).not.toBeNull();
			expect(extrasBox).not.toBeNull();
			expect(metaBox!.x + metaBox!.width).toBeLessThanOrEqual(transportBox!.x + 0.5);
			expect(transportBox!.x + transportBox!.width).toBeLessThanOrEqual(extrasBox!.x + 0.5);
			expect(extrasBox!.x + extrasBox!.width).toBeLessThanOrEqual(viewport.width + 0.5);
			expect(
				await page.evaluate(
					() => document.documentElement.scrollWidth - document.documentElement.clientWidth
				)
			).toBeLessThanOrEqual(0);
		});
	}
});

test.describe('touch and reduced motion', () => {
	test.describe('coarse pointer at 1024', () => {
		test.use({
			viewport: { width: 1024, height: 768 },
			hasTouch: true,
			isMobile: true,
			deviceScaleFactor: 2
		});

		test('shows mute but not the volume slider and leaves no hover fill', async ({ page }) => {
			await signIn(page);
			await playAlbum(page);
			expect(
				await page.evaluate(() => ({
					coarse: matchMedia('(pointer: coarse)').matches,
					fine: matchMedia('(pointer: fine)').matches
				}))
			).toEqual({ coarse: true, fine: false });
			const bar = playerBar(page);
			await expect(bar.getByRole('slider', { name: 'Volume', exact: true })).toBeHidden();
			const mute = bar.getByRole('button', { name: 'Mute', exact: true });
			await expect(mute).toBeVisible();
			await expect(bar.getByRole('button', { name: 'Shuffle', exact: true })).toBeVisible();

			const shuffle = bar.getByRole('button', { name: 'Shuffle', exact: true });
			const before = await shuffle.evaluate((element) => getComputedStyle(element).backgroundColor);
			await shuffle.tap();
			await expect(shuffle).toHaveAttribute('aria-pressed', 'true');
			await page.waitForTimeout(250);
			expect(
				await shuffle.evaluate((element) => getComputedStyle(element).backgroundColor)
			).toBe(before);
			expect(await shuffle.evaluate((element) => getComputedStyle(element).outlineStyle)).toBe(
				'none'
			);
		});
	});

	test.describe('reduced motion', () => {
		test.use({ viewport: { width: 1440, height: 900 }, reducedMotion: 'reduce' });

		test('controls keep their state without transitions', async ({ page }) => {
			await signIn(page);
			await playAlbum(page);
			const bar = playerBar(page);
			const shuffle = bar.getByRole('button', { name: 'Shuffle', exact: true });
			const duration = await shuffle.evaluate((element) =>
				getComputedStyle(element).transitionDuration
			);
			expect(Number.parseFloat(duration)).toBeLessThanOrEqual(0.01);
			await shuffle.click();
			await expect(shuffle).toHaveAttribute('aria-pressed', 'true');
			await expect(bar.getByRole('slider', { name: 'Seek', exact: true })).toBeVisible();
		});
	});
});

test.describe('party lease', () => {
	test.use({ viewport: { width: 1440, height: 900 } });
	test('shares transport and seek with the party while shuffle, repeat and personal queue modes stay inert', async ({
		page
	}) => {
		await signIn(page);
		await playAlbum(page);
		const { roomId } = await leaseToPartyRoom(page);
		await page.goto(`/party?room=${roomId}`);
		await expect(page.locator('.party-hub')).toBeVisible();
		const bar = playerBar(page);
		await expect(bar.locator('.title')).not.toHaveText('Nothing playing');
		// Tapping play starts this device's listener without changing the anchor.
		await bar.locator('.play').click();
		await expect
			.poll(() => page.locator('audio').evaluate((audio: HTMLAudioElement) => !audio.paused))
			.toBe(true);
		const shuffle = bar.getByRole('button', { name: 'Shuffle', exact: true });
		const repeat = bar.getByRole('button', { name: 'Repeat: off', exact: true });
		const mute = bar.getByRole('button', { name: 'Mute', exact: true });
		await expect(shuffle).toBeDisabled();
		await expect(repeat).toBeDisabled();
		// Volume, mute and seek act on the live shared player locally / on the anchor.
		await expect(mute).toBeEnabled();
		await expect(bar.getByRole('slider', { name: 'Volume', exact: true })).toBeEnabled();
		await expect(bar.getByRole('slider', { name: 'Seek', exact: true })).toBeEnabled();
		await expect(bar.locator('.play')).toBeEnabled();
		expect(await page.locator('audio').evaluate((audio: HTMLAudioElement) => audio.currentSrc)).toContain(
			'/api/v1/party/rooms/'
		);
		await shuffle.click({ force: true });
		await page.waitForTimeout(200);
		await expect(shuffle).toHaveAttribute('aria-pressed', 'false');
		expect(await page.evaluate(() => localStorage.getItem('music.shuffle'))).not.toBe('true');
		// The M shortcut stays live during the room.
		await page.keyboard.press('m');
		await expect
			.poll(() => page.locator('audio').evaluate((audio: HTMLAudioElement) => audio.muted))
			.toBe(true);
		expect(await page.evaluate(() => localStorage.getItem('music.muted'))).toBe('true');
		await page.keyboard.press('m');
		await expect
			.poll(() => page.locator('audio').evaluate((audio: HTMLAudioElement) => audio.muted))
			.toBe(false);
		await bar.getByLabel('More player options', { exact: true }).click();
		const menu = page.getByRole('menu', { name: 'Player options' });
		await expect(menu).toBeVisible();
		await expect(menu.getByRole('menuitem', { name: 'Play similar', exact: true })).toBeDisabled();
		await expect(
			menu.getByRole('menuitemcheckbox', { name: 'Autoplay continuation', exact: true })
		).toBeDisabled();
		await expect(menu.getByRole('menuitem', { name: 'Open queue', exact: true })).toBeVisible();
		await expect(menu.getByRole('menuitem', { name: 'Party room', exact: true })).toBeVisible();
		await page.keyboard.press('Escape');
		await expect(menu).toBeHidden();
	});
	test('a member controls room volume and mute, and the setting survives leaving the room', async ({
		browser,
		baseURL
	}) => {
		const origin = new URL(baseURL!).origin;
		const host = await browser.newContext({ baseURL });
		const hostPage = await host.newPage();
		await signIn(hostPage);
		const { roomId, invite } = await leaseToPartyRoom(hostPage);
		const member = await browser.newContext({
			baseURL,
			viewport: { width: 1440, height: 900 }
		});
		const memberPage = await member.newPage();
		try {
			await signInRequest(member.request, origin, e2eSecondUsername, e2eSecondPassword);
			await memberPage.goto('/');
			await expect(memberPage.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
			// A pre-listen volume lives in storage and is applied to room audio.
			let bar = playerBar(memberPage);
			let volume = bar.getByRole('slider', { name: 'Volume', exact: true });
			await volume.evaluate((element) => {
				const input = element as HTMLInputElement;
				input.value = '35';
				input.dispatchEvent(new Event('input', { bubbles: true }));
			});
			await expect.poll(() => memberPage.evaluate(() => localStorage.getItem('music.volume'))).toBe(
				'0.35'
			);
			await memberPage.goto(`/party?room=${roomId}#${invite}`);
			await expect(
				memberPage.getByRole('button', { name: 'Join this party', exact: true })
			).toBeVisible();
			await memberPage.getByRole('button', { name: 'Join this party', exact: true }).click();
			await memberPage.waitForURL('**/now-playing');
			await expect(
				memberPage.getByRole('button', { name: 'Listen on this device', exact: true })
			).toHaveCount(0);
			// The join gesture starts this member's own room audio.
			await expect
				.poll(() =>
					memberPage.locator('audio').evaluate((audio: HTMLAudioElement) => !audio.paused)
				)
				.toBe(true);
			await expect
				.poll(() =>
					memberPage
						.locator('audio')
						.evaluate((audio: HTMLAudioElement) => Number(audio.volume.toFixed(2)))
				)
				.toBe(0.35);
			bar = playerBar(memberPage);
			volume = bar.getByRole('slider', { name: 'Volume', exact: true });
			await expect(volume).toBeEnabled();
			await volume.evaluate((element) => {
				const input = element as HTMLInputElement;
				input.value = '42';
				input.dispatchEvent(new Event('input', { bubbles: true }));
			});
			await expect
				.poll(() =>
					memberPage
						.locator('audio')
						.evaluate((audio: HTMLAudioElement) => Number(audio.volume.toFixed(2)))
				)
				.toBe(0.42);
			expect(
				await memberPage.locator('audio').evaluate((audio: HTMLAudioElement) => audio.paused)
			).toBe(false);
			expect(await memberPage.evaluate(() => localStorage.getItem('music.volume'))).toBe('0.42');
			// Room audio follows mute without stopping the room stream.
			await volume.focus();
			await memberPage.keyboard.press('m');
			await expect
				.poll(() =>
					memberPage.locator('audio').evaluate((audio: HTMLAudioElement) => audio.muted)
				)
				.toBe(true);
			expect(
				await memberPage.locator('audio').evaluate((audio: HTMLAudioElement) => audio.paused)
			).toBe(false);
			expect(await memberPage.evaluate(() => localStorage.getItem('music.muted'))).toBe('true');
			// Leave the room: the lease ends and the local settings remain.
			await memberPage.evaluate(() => {
				const link = document.createElement('a');
				link.href = '/party';
				document.body.append(link);
				link.click();
			});
			await expect(memberPage.locator('.party-hub')).toBeVisible();
			await memberPage.getByRole('button', { name: 'Leave party' }).click();
			await memberPage.getByRole('button', { name: 'Leave party', exact: true }).last().click();
			await expect(memberPage.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
			await expect
				.poll(() =>
					memberPage.locator('audio').evaluate((audio: HTMLAudioElement) => audio.muted)
				)
				.toBe(true);
			await expect
				.poll(() =>
					memberPage
						.locator('audio')
						.evaluate((audio: HTMLAudioElement) => Number(audio.volume.toFixed(2)))
				)
				.toBe(0.42);
			await expect(bar.getByRole('button', { name: 'Unmute', exact: true })).toBeVisible();
			await expect(volume).toHaveValue('42');
			await bar.getByRole('button', { name: 'Unmute', exact: true }).click();
			await expect
				.poll(() =>
					memberPage.locator('audio').evaluate((audio: HTMLAudioElement) => audio.muted)
				)
				.toBe(false);
			await memberPage.goto('/');
			await expect(
				playerBar(memberPage).getByRole('slider', { name: 'Volume', exact: true })
			).toHaveValue('42');
			await expect(
				playerBar(memberPage).getByRole('button', { name: 'Mute', exact: true })
			).toBeVisible();
		} finally {
			await member.close();
			await host.close();
		}
	});
});
test.describe('whole bar opens Now Playing', () => {
	test.use({ viewport: { width: 1440, height: 900 } });

	test('has a single top edge and no expand button', async ({ page }) => {
		await signIn(page);
		await playAlbum(page);
		const bar = playerBar(page);
		// The seek strip is the bar's only top edge: no border, shadow or outline
		// of its own, and nothing above it draws a second horizontal line.
		expect(
			await bar.evaluate((element) => {
				const style = getComputedStyle(element);
				return {
					border: style.borderTopWidth,
					shadow: style.boxShadow,
					outline: style.outlineStyle
				};
			})
		).toEqual({ border: '0px', shadow: 'none', outline: 'none' });
		expect(
			await page.evaluate(() =>
				['nav.app-nav', 'main'].map((selector) => {
					const style = getComputedStyle(document.querySelector(selector)!);
					return `${selector}:${style.borderBottomWidth}:${style.boxShadow}`;
				})
			)
		).toEqual(['nav.app-nav:0px:none', 'main:0px:none']);
		// The title and cover are the one link; the old chevron button is gone.
		await expect(bar.locator('a[href="/now-playing"]')).toHaveCount(1);
		await expect(bar.locator('.expand')).toHaveCount(0);
		const link = bar.getByRole('link', { name: /^Open Now Playing/ });
		await expect(link).toHaveAttribute('href', '/now-playing');
		await expect(link).not.toHaveAttribute('aria-current', 'page');
		// No interactive element is nested in another.
		expect(await bar.locator('a a, a button, button a, button button').count()).toBe(0);
	});

	test('a click on an empty part opens it; controls and the strip keep their own job', async ({
		page
	}) => {
		await signIn(page);
		await playAlbum(page);
		const bar = playerBar(page);
		const box = (await bar.boundingBox())!;
		const path = () => new URL(page.url()).pathname;

		// Controls act on their own and never navigate.
		await bar.getByRole('button', { name: 'Shuffle', exact: true }).click();
		await bar.getByRole('slider', { name: 'Volume', exact: true }).click();
		await bar.getByRole('button', { name: 'Mute', exact: true }).click();
		await bar.getByRole('button', { name: 'Unmute', exact: true }).click();
		await bar.locator('.progress').click({ position: { x: 400, y: 8 } });
		// A navigation is asynchronous: give one the time to show before judging.
		await page.waitForTimeout(400);
		expect(path()).toBe('/album/alb-1');
		await expect(bar.getByRole('button', { name: 'Shuffle', exact: true })).toHaveAttribute(
			'aria-pressed',
			'true'
		);

		// A click that ends a text selection (a drag across the title) is not a
		// click on the bar. The selection is set directly: the elapsed time
		// re-renders every second while playing and would drop a dragged one.
		const transport = (await bar.locator('.transport').boundingBox())!;
		await page.evaluate(() => {
			const range = document.createRange();
			range.selectNodeContents(document.querySelector('.player .title')!);
			getSelection()!.removeAllRanges();
			getSelection()!.addRange(range);
		});
		await bar.locator('.extras').dispatchEvent('click');
		await page.waitForTimeout(400);
		expect(path()).toBe('/album/alb-1');
		await page.evaluate(() => getSelection()!.removeAllRanges());

		// Empty space beside the controls opens Now Playing.
		await page.mouse.click(transport.x + transport.width + 40, box.y + 56);
		await page.waitForURL('**/now-playing');
		await expect(bar.getByRole('link', { name: /^Open Now Playing/ })).toHaveAttribute(
			'aria-current',
			'page'
		);

		// On Now Playing the same click does nothing.
		const entries = await page.evaluate(() => history.length);
		await page.mouse.click(8, box.y + 56);
		await page.mouse.click(transport.x + transport.width + 40, box.y + 56);
		await page.waitForTimeout(300);
		expect(path()).toBe('/now-playing');
		expect(await page.evaluate(() => history.length)).toBe(entries);
	});

	test('keeps the cursor hint to the bar and a real pointer', async ({ page }) => {
		await signIn(page);
		await playAlbum(page);
		const bar = playerBar(page);
		const cursor = (selector: string) =>
			page.evaluate((query) => getComputedStyle(document.querySelector(query)!).cursor, selector);
		expect(await cursor('.player')).toBe('pointer');
		expect(await cursor('.player .progress')).toBe('default');
		expect(await cursor('.player .volume-slot')).toBe('default');
		// Nothing in the bar can take focus by tapping its empty space.
		await expect(bar).not.toHaveAttribute('tabindex', /.*/);
	});

	test('shuffle and repeat show an on state in the accent colour', async ({ page }) => {
		await signIn(page);
		await playAlbum(page);
		const bar = playerBar(page);
		const shuffle = bar.getByRole('button', { name: 'Shuffle', exact: true });
		const colour = () => shuffle.evaluate((element) => getComputedStyle(element).color);
		await page.mouse.move(5, 5);
		const off = await colour();
		await shuffle.click();
		await page.mouse.move(5, 5);
		await expect(shuffle).toHaveAttribute('aria-pressed', 'true');
		const on = await colour();
		expect(on).not.toBe(off);
		// The colour eases in, so compare once it settles.
		await expect
			.poll(async () =>
				(await colour()) ===
				(await bar.locator('.play').evaluate((e) => getComputedStyle(e).backgroundColor))
			)
			.toBe(true);
	});

	test.describe('coarse pointer', () => {
		test.use({ viewport: { width: 1024, height: 768 }, hasTouch: true, isMobile: true });

		test('has no pointer cursor and no focus ring on a tap of the bar', async ({ page }) => {
			await signIn(page);
			await playAlbum(page);
			expect(
				await page.evaluate(() => getComputedStyle(document.querySelector('.player')!).cursor)
			).not.toBe('pointer');
			await playerBar(page).tap({ position: { x: 8, y: 60 } });
			await page.waitForURL('**/now-playing');
			expect(
				await page.evaluate(() => getComputedStyle(document.activeElement ?? document.body).outlineStyle)
			).toBe('none');
		});
	});
});
