import { expect, test, type Page } from '@playwright/test';
import { e2ePassword, e2eUsername, isComposed } from './e2e-env.ts';

interface StartBody {
	trackId?: string;
	positionMs?: number;
	requestId?: string;
	audioFormats?: string[];
	preferCompatible?: boolean;
}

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

async function playFirstAlbumTrack(page: Page): Promise<void> {
	await page.goto('/album/alb-1');
	await page.locator('.album-hero .button--primary', { hasText: 'Play' }).click();
	await expect(page.locator('.player .title')).toHaveText('Glass Meridian');
	await expect
		.poll(() => page.evaluate(() => !document.querySelector('audio')?.paused), {
			timeout: 10_000
		})
		.toBe(true);
}

async function storedQueue(page: Page): Promise<{ index: number; titles: string[] }> {
	return page.evaluate(() => {
		const key = Object.keys(localStorage).find((entry) => entry.startsWith('music.queue.'));
		if (!key) return { index: -1, titles: [] };
		const stored = JSON.parse(localStorage.getItem(key) ?? '{}') as {
			index?: number;
			items?: Array<{ title?: string }>;
		};
		return {
			index: stored.index ?? -1,
			titles: (stored.items ?? []).map((item) => item.title ?? '')
		};
	});
}

async function pause(page: Page): Promise<void> {
	await page.locator('.player .play').click();
	await expect
		.poll(() => page.evaluate(() => document.querySelector('audio')?.paused))
		.toBe(true);
}

function silentMp3(durationMs: number): Buffer {
	const header = Buffer.from([0xff, 0xfb, 0x90, 0x00]);
	const frameBytes = Math.floor((144 * 128000) / 44100);
	const frameMs = (1152 / 44100) * 1000;
	const frames = Math.max(1, Math.round(durationMs / frameMs));
	const buffer = Buffer.alloc(frames * frameBytes);
	for (let frame = 0; frame < frames; frame += 1) {
		header.copy(buffer, frame * frameBytes);
	}
	return buffer;
}

async function stubContinueHome(page: Page): Promise<void> {
	await page.route('**/api/v1/home*', (route) =>
		route.fulfill({
			json: {
				generatedAt: '2026-12-08T10:00:00Z',
				revision: 'test-home',
				continue: {
					type: 'track',
					id: 'trk-103',
					trackId: 'trk-103',
					albumId: 'alb-1',
					title: 'Low Tide Letters',
					subtitle: 'Aster Vale · Glass Meridian',
					artUrl: '/api/v1/art/alb-1?w=320&v=tag-alb-1',
					positionMs: 96_000,
					durationMs: 246_000
				},
				shelves: [
					{
						id: 'test-shelf',
						kind: 'recent',
						title: 'Recently added',
						reason: null,
						signals: [],
						dismissible: false,
						seeAll: null,
						items: [
							{
								type: 'album',
								id: 'alb-2',
								title: 'Tidal Notions',
								subtitle: 'Brine Harbor',
								artUrl: '/api/v1/art/alb-2?w=320'
							}
						]
					}
				],
				fallback: { label: 'All albums', href: '/library/albums' }
			}
		})
	);
}

test('a queue row jumps to the selected track without changing queue order', async ({ page }) => {
	await page.setViewportSize({ width: 1440, height: 900 });
	await signIn(page);
	await playFirstAlbumTrack(page);
	await expect.poll(async () => (await storedQueue(page)).titles.length).toBe(4);
	const before = await storedQueue(page);
	expect(before.index).toBe(0);
	const bar = page.getByRole('region', { name: 'Player', exact: true });
	await bar.getByRole('link', { name: 'Queue', exact: true }).click();
	await expect(page.getByRole('link', { name: 'Party' })).toBeVisible();
	await page.setViewportSize({ width: 390, height: 844 });
	const target = page.getByRole('button', { name: 'Play Low Tide Letters', exact: true });
	await expect(target).toBeVisible();
	const bounds = await target.boundingBox();
	expect(bounds?.height).toBeGreaterThanOrEqual(44);
	expect(bounds?.width).toBeGreaterThanOrEqual(180);
	await target.press('Enter');
	await expect(page.getByRole('heading', { level: 2, name: 'Low Tide Letters' })).toBeVisible();
	await expect(page.getByRole('button', { name: 'Play Meridian Reprise', exact: true })).toBeVisible();
	await expect.poll(() => storedQueue(page)).toEqual({ index: 2, titles: before.titles });
	await expect.poll(() => page.locator('audio').evaluate(
		(audio: HTMLAudioElement) => !audio.paused && audio.currentSrc.includes('/trk-103/stream')
	)).toBe(true);
	await expect(page.locator('audio')).toHaveCount(1);
});

test('the last track ends with autoplay off and replays from zero after reload', async ({ page }) => {
	await page.setViewportSize({ width: 1440, height: 900 });
	await page.addInitScript(() => localStorage.setItem('music.autoplayContinuation', 'false'));
	await signIn(page);
	await playFirstAlbumTrack(page);
	const bar = page.getByRole('region', { name: 'Player', exact: true });
	await bar.getByRole('link', { name: 'Queue', exact: true }).click();
	await page.getByRole('button', { name: 'Clear queue', exact: true }).click();
	await page.getByRole('button', { name: 'Clear', exact: true }).click();
	await expect(page.getByText('Nothing else queued. Autoplay is off.')).toBeVisible();
	await expect(bar.getByRole('button', { name: 'Next', exact: true })).toBeDisabled();
	let recommendations = 0;
	page.on('request', (request) => {
		if (new URL(request.url()).pathname === '/api/v1/recommendations/next') recommendations += 1;
	});
	const audio = page.locator('audio');
	await expect.poll(() => audio.evaluate((element: HTMLAudioElement) => element.duration)).toBeGreaterThan(1);
	const completedStop = page.waitForResponse((response) =>
		new URL(response.url()).pathname === '/api/v1/playback/stop' &&
		response.request().postDataJSON()?.completed === true
	);
	await audio.evaluate((element: HTMLAudioElement) => {
		element.currentTime = element.duration - 0.35;
	});
	await expect(page.getByText('Nothing else queued. Replay to listen again.')).toBeVisible();
	await expect(bar.getByRole('button', { name: 'Replay', exact: true })).toBeVisible();
	await (await completedStop).finished();

	await page.reload();
	const replay = bar.getByRole('button', { name: 'Replay', exact: true });
	await expect(replay).toBeVisible();
	expect(await audio.evaluate((element: HTMLAudioElement) => element.paused)).toBe(true);
	const replayStart = page.waitForRequest('**/api/v1/playback/start');
	await replay.click();
	expect((await replayStart).postDataJSON()).toMatchObject({ trackId: 'trk-101', positionMs: 0 });
	await expect.poll(() => audio.evaluate(
		(element: HTMLAudioElement) => !element.paused && element.currentTime > 0.15 && element.currentTime < 5
	)).toBe(true);
	expect(recommendations).toBe(0);
});

test('Continue listening resumes the single track if its album detail fails', async ({ page }) => {
	await stubContinueHome(page);
	await signIn(page);
	await page.route('**/api/v1/albums/alb-1', (route) => route.fulfill({ status: 503 }));
	const hero = page.getByRole('region', { name: 'Continue listening' });
	await expect(hero.locator('.hero-line')).toHaveText('Low Tide Letters');
	const start = page.waitForRequest('**/api/v1/playback/start');
	await hero.getByRole('button', { name: /^Resume ·/ }).click();
	expect((await start).postDataJSON()).toMatchObject({ trackId: 'trk-103', positionMs: 96000 });
	await expect.poll(() => storedQueue(page)).toEqual({ index: 0, titles: ['Low Tide Letters'] });
	await expect.poll(() => page.locator('audio').evaluate(
		(audio: HTMLAudioElement) => !audio.paused && audio.currentSrc.includes('/trk-103/stream')
	)).toBe(true);
});

test('an album failure from Continue listening cannot replace a newer selection', async ({ page }) => {
	await stubContinueHome(page);
	await signIn(page);
	let release = () => {};
	const hold = new Promise<void>((resolve) => { release = resolve; });
	await page.route('**/api/v1/albums/alb-1', async (route) => {
		await hold;
		await route.fulfill({ status: 503 });
	});
	const starts: string[] = [];
	page.on('request', (request) => {
		if (new URL(request.url()).pathname === '/api/v1/playback/start') {
			starts.push(request.postDataJSON().trackId);
		}
	});
	try {
		const album = page.waitForRequest('**/api/v1/albums/alb-1');
		const hero = page.getByRole('region', { name: 'Continue listening' });
		await hero.getByRole('button', { name: /^Resume ·/ }).click();
		const pending = await album;
		await page.getByRole('link', { name: 'Tidal Notions' }).click();
		await page.locator('.album-hero .button--primary', { hasText: 'Play' }).click();
		await expect(page.locator('.player .title')).toHaveText('Tidal Notions');
		const failed = page.waitForResponse((response) => response.request() === pending);
		release();
		await (await failed).finished();
		await expect.poll(() => page.locator('audio').evaluate(
			(audio: HTMLAudioElement) => !audio.paused && audio.currentTime > 0.25 &&
				audio.currentSrc.includes('/trk-105/stream')
		)).toBe(true);
		expect(starts).toEqual(['trk-105']);
	} finally {
		release();
	}
});

test('a slow progressive first response plays without a watchdog restart', async ({ page }) => {
	test.skip(!isComposed, 'Forces the real Go API to request a progressive stream from fake Jellyfin.');
	await signIn(page);
	const starts: StartBody[] = [];
	await page.route('**/api/v1/playback/start', (route) => {
		const body = route.request().postDataJSON() as StartBody;
		starts.push(body);
		return route.continue({ postData: JSON.stringify({ ...body, preferCompatible: true }) });
	});
	let firstStreamAt = 0;
	let gets = 0;
	await page.route('**/api/v1/tracks/trk-101/stream*', async (route) => {
		if (route.request().method() === 'GET' && ++gets === 1) {
			firstStreamAt = Date.now();
			await new Promise((resolve) => setTimeout(resolve, 7_250));
		}
		await route.continue();
	});
	await page.goto('/album/alb-1');
	const start = page.waitForResponse('**/api/v1/playback/start');
	const stream = page.waitForResponse('**/api/v1/tracks/trk-101/stream*');
	await page.locator('.album-hero .button--primary', { hasText: 'Play' }).click();
	expect(await (await start).json()).toMatchObject({ playMethod: 'Transcode', rangeSupported: false });
	expect((await stream).headers()['accept-ranges']).toBe('none');
	await expect.poll(() => page.locator('audio').evaluate(
		(audio: HTMLAudioElement) => !audio.paused && audio.currentTime > 0.25
	), { timeout: 12_000 }).toBe(true);
	expect(Date.now() - firstStreamAt).toBeGreaterThan(6_000);
	expect(starts).toHaveLength(1);
	expect(gets).toBe(1);

	await page.locator('audio').evaluate((audio) => audio.dispatchEvent(new Event('waiting')));
	await expect.poll(() => starts.length, { timeout: 10_000 }).toBe(2);
	expect(starts[1].preferCompatible).toBe(true);
	expect(starts[1].requestId).toBe(starts[0].requestId);
});

test('resumes a paused direct stream without seeking or replacing it', async ({ page }) => {
	await signIn(page);
	await playFirstAlbumTrack(page);
	const player = page.getByRole('region', { name: 'Player', exact: true });
	const audio = page.locator('audio');
	await expect.poll(() => audio.evaluate((element: HTMLAudioElement) => element.currentTime))
		.toBeGreaterThan(0.5);
	await player.getByRole('button', { name: 'Pause', exact: true }).click();
	const paused = await audio.evaluate((element: HTMLAudioElement) => {
		element.addEventListener('seeking', () => { element.dataset.resumeSeek = 'true'; });
		return { source: element.currentSrc, position: element.currentTime };
	});
	await player.getByRole('button', { name: 'Play', exact: true }).click();
	await expect.poll(() => audio.evaluate((element: HTMLAudioElement) => element.currentTime))
		.toBeGreaterThan(paused.position + 0.25);
	await expect(audio).not.toHaveAttribute('data-resume-seek', 'true');
	expect(await audio.evaluate((element: HTMLAudioElement) => element.currentSrc)).toBe(paused.source);
});

test('late stop response cannot replace the most recently selected track', async ({ page }) => {
	await signIn(page);
	await playFirstAlbumTrack(page);
	let release = () => {};
	const hold = new Promise<void>((resolve) => { release = resolve; });
	let stopped = 0;
	await page.route('**/api/v1/playback/stop', async (route) => {
		stopped += 1;
		if (stopped === 1) await hold;
		await route.continue();
	});
	const oldStop = page.waitForRequest('**/api/v1/playback/stop');
	const title = page.locator('.player .title');
	try {
		await page.getByRole('button', { name: 'Play Paper Orbit', exact: true }).click();
		const request = await oldStop;
		await page.getByRole('button', { name: 'Play Low Tide Letters', exact: true }).click();
		await expect(title).toHaveText('Low Tide Letters');
		const response = page.waitForResponse((response) => response.request() === request);
		release();
		await (await response).finished();
		await page.evaluate(() => new Promise<void>((resolve) => {
			requestAnimationFrame(() => requestAnimationFrame(() => resolve()));
		}));
		await expect.poll(() => page.locator('audio').evaluate((audio: HTMLAudioElement) => (
			new URL(audio.currentSrc, location.href).pathname
		))).toContain('/tracks/trk-103/stream');
		await expect(title).toHaveText('Low Tide Letters');
	} finally {
		release();
	}
});

test('a delayed media-session stop cannot clear a newly selected track', async ({ page }) => {
	await page.addInitScript(() => {
		const media = navigator.mediaSession;
		const register = media.setActionHandler.bind(media);
		media.setActionHandler = (action, handler) => {
			if (action === 'stop' && handler) {
				document.addEventListener('test-media-stop', () => handler({ action }), { once: true });
			}
			register(action, handler);
		};
	});
	await signIn(page);
	await playFirstAlbumTrack(page);

	let release = () => {};
	const held = new Promise<void>((resolve) => { release = resolve; });
	let first = true;
	await page.route('**/api/v1/playback/stop', async (route) => {
		if (first) {
			first = false;
			await held;
		}
		await route.continue();
	});

	try {
		const oldStop = page.waitForRequest('**/api/v1/playback/stop');
		await page.evaluate(() => document.dispatchEvent(new Event('test-media-stop')));
		const request = await oldStop;
		await page.getByRole('button', { name: 'Play Paper Orbit', exact: true }).click();
		await expect(page.locator('.player .title')).toHaveText('Paper Orbit');
		const response = page.waitForResponse((response) => response.request() === request);
		release();
		await (await response).finished();
		await page.evaluate(() => new Promise<void>((resolve) => {
			requestAnimationFrame(() => requestAnimationFrame(() => resolve()));
		}));
		await expect(page.locator('.player .title')).toHaveText('Paper Orbit');
		await expect.poll(() => page.locator('audio').evaluate(
			(audio: HTMLAudioElement) => !audio.paused && audio.currentSrc.includes('/trk-102/stream')
		)).toBe(true);
	} finally {
		release();
	}
});

test('an old stream probe cannot restart the track being skipped', async ({ page }) => {
	await signIn(page);
	await playFirstAlbumTrack(page);
	let releaseProbe = () => {};
	let releaseStop = () => {};
	const heldProbe = new Promise<void>((resolve) => { releaseProbe = resolve; });
	const heldStop = new Promise<void>((resolve) => { releaseStop = resolve; });
	const streamPath = '**/api/v1/tracks/trk-101/stream?*';
	await page.route(streamPath, async (route) => {
		if (route.request().method() !== 'HEAD') return route.continue();
		await heldProbe;
		await route.fulfill({ status: 200 });
	});
	await page.route('**/api/v1/playback/stop', async (route) => {
		await heldStop;
		await route.continue();
	});
	try {
		const probeSeen = page.waitForRequest((request) =>
			request.method() === 'HEAD' && request.url().includes('/trk-101/stream'));
		await page.locator('audio').evaluate((audio: HTMLAudioElement) => {
			Object.defineProperty(audio, 'error', { configurable: true, value: { code: 2 } });
			audio.dispatchEvent(new Event('error'));
			Object.defineProperty(audio, 'error', { configurable: true, value: null });
		});
		const probe = await probeSeen;
		const stopSeen = page.waitForRequest('**/api/v1/playback/stop');
		await page.getByRole('button', { name: 'Play Paper Orbit', exact: true }).click();
		await stopSeen;
		const probeResponse = page.waitForResponse((response) => response.request() === probe);
		releaseProbe();
		await (await probeResponse).finished();
		await page.evaluate(() => new Promise<void>((resolve) => {
			requestAnimationFrame(() => requestAnimationFrame(() => resolve()));
		}));
		expect(await page.locator('audio').evaluate((audio: HTMLAudioElement) => audio.paused)).toBe(true);
		releaseStop();
		await expect(page.locator('.player .title')).toHaveText('Paper Orbit');
	} finally {
		releaseProbe();
		releaseStop();
	}
});

test('an older auth refresh cannot restore the account after sign-out', async ({ page }) => {
	await signIn(page);
	await page.goto('/settings');
	const signOut = page.getByRole('button', { name: 'Sign out', exact: true });
	await expect(signOut).toBeEnabled();

	let release = () => {};
	const held = new Promise<void>((resolve) => { release = resolve; });
	let sawSignedIn = false;
	await page.route('**/api/v1/auth/state', async (route) => {
		if (sawSignedIn) return route.continue();
		const response = await route.fetch();
		sawSignedIn = (await response.json()).authenticated === true;
		await held;
		await route.fulfill({ response });
	});

	try {
		const oldRefresh = page.waitForRequest('**/api/v1/auth/state');
		await page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')));
		const request = await oldRefresh;
		await expect.poll(() => sawSignedIn).toBe(true);
		await signOut.click();
		await page.waitForURL('/setup');
		const oldResponse = page.waitForResponse((response) => response.request() === request);
		release();
		await (await oldResponse).finished();
		await page.evaluate(() => new Promise<void>((resolve) => {
			requestAnimationFrame(() => requestAnimationFrame(() => resolve()));
		}));
		await expect(page.getByRole('button', { name: 'Sign in', exact: true })).toBeVisible();
		expect(await page.evaluate(() => localStorage.getItem('music.account.v1'))).toBeNull();
	} finally {
		release();
	}
});

test('one tab acknowledging history cannot delete another tab’s pending event', async ({ page }) => {
	await signIn(page);
	const other = await page.context().newPage();
	await other.goto('/album/alb-1');
	await expect(other.getByRole('button', { name: 'Play Paper Orbit', exact: true })).toBeVisible();

	let releaseFirst = () => {};
	let releaseSecond = () => {};
	const firstHeld = new Promise<void>((resolve) => { releaseFirst = resolve; });
	const secondHeld = new Promise<void>((resolve) => { releaseSecond = resolve; });
	const historyPath = '**/api/v1/history/events';
	await page.route(historyPath, async (route) => {
		await firstHeld;
		await route.fulfill({ status: 204 });
	});
	await other.route(historyPath, async (route) => {
		await secondHeld;
		await route.fulfill({ status: 204 });
	});
	const stored = () => page.evaluate(() =>
		Object.keys(localStorage)
			.filter((key) => key.startsWith('music.history.') && key.includes('.event.'))
			.map((key) => JSON.parse(localStorage.getItem(key)!).trackId as string)
			.sort()
	);
	try {
		const firstPost = page.waitForRequest(historyPath);
		await playFirstAlbumTrack(page);
		const first = await firstPost;
		await pause(page);
		const secondPost = other.waitForRequest(historyPath);
		await other.getByRole('button', { name: 'Play Paper Orbit', exact: true }).click();
		await secondPost;
		await expect.poll(stored).toEqual(['trk-101', 'trk-102']);

		const firstResponse = page.waitForResponse((response) => response.request() === first);
		releaseFirst();
		await (await firstResponse).finished();
		await expect.poll(stored).toEqual(['trk-102']);
	} finally {
		releaseFirst();
		releaseSecond();
		await other.close();
	}
});

test('recovers a silent waiting event by reusing the current stream', async ({ page }) => {
	await page.setViewportSize({ width: 1440, height: 900 });
	await signIn(page);
	await playFirstAlbumTrack(page);
	await expect
		.poll(() => page.evaluate(() => document.querySelector('audio')?.currentTime ?? 0), {
			timeout: 10_000
		})
		.toBeGreaterThan(0.2);

	let gets = 0;
	let heads = 0;
	await page.route('**/api/v1/tracks/trk-101/stream*', async (route) => {
		if (route.request().method() === 'HEAD') {
			heads += 1;
			await route.continue();
			return;
		}
		gets += 1;
		await route.continue();
	});

	const queueBefore = await storedQueue(page);
	const before = await page.evaluate(() => document.querySelector('audio')?.currentTime ?? 0);
	await page.evaluate(() => document.querySelector('audio')?.dispatchEvent(new Event('waiting')));
	await expect(page.locator('.player .play')).toHaveAttribute('aria-busy', 'true');

	await expect.poll(() => heads, { timeout: 12_000 }).toBeGreaterThanOrEqual(1);
	await expect.poll(() => gets, { timeout: 12_000 }).toBeGreaterThan(0);
	await expect
		.poll(() => page.evaluate(() => !document.querySelector('audio')?.paused), {
			timeout: 12_000
		})
		.toBe(true);
	await expect
		.poll(() => page.evaluate(() => document.querySelector('audio')?.currentTime ?? 0), {
			timeout: 12_000
		})
		.toBeGreaterThan(before - 2);
	await expect(page.locator('.player .title')).toHaveText('Glass Meridian');
	await expect.poll(() => storedQueue(page)).toEqual(queueBefore);
});

test('pause cancels the stall watchdog and is not overridden', async ({ page }) => {
	await page.setViewportSize({ width: 1440, height: 900 });
	await signIn(page);
	await playFirstAlbumTrack(page);
	await expect
		.poll(() => page.evaluate(() => document.querySelector('audio')?.currentTime ?? 0), {
			timeout: 10_000
		})
		.toBeGreaterThan(0.2);

	let gets = 0;
	let heads = 0;
	await page.route('**/api/v1/tracks/trk-101/stream*', async (route) => {
		if (route.request().method() === 'HEAD') heads += 1;
		else gets += 1;
		await route.continue();
	});

	await page.evaluate(() => document.querySelector('audio')?.dispatchEvent(new Event('waiting')));
	await expect(page.locator('.player .play')).toHaveAttribute('aria-busy', 'true');
	await pause(page);
	await expect(page.locator('.player .play')).toHaveAttribute('aria-busy', 'false');

	await page.waitForTimeout(7_000);
	expect(heads).toBe(0);
	expect(gets).toBe(0);
	expect(await page.evaluate(() => document.querySelector('audio')?.paused)).toBe(true);
	await expect(page.locator('.playback-alert')).toHaveCount(0);
});

for (const status of [403, 409]) {
	test(`replaces a ${status} stream from the same logical request and restores the queue`, async ({
		page
	}) => {
		await page.setViewportSize({ width: 1440, height: 900 });
		const starts: StartBody[] = [];
		page.on('request', (request) => {
			if (
				request.method() === 'POST' &&
				request.url().endsWith('/api/v1/playback/start')
			) {
				try {
					const body = request.postDataJSON() as StartBody;
					if (body && body.trackId === 'trk-101') starts.push(body);
				} catch {
					// Ignore a request without a readable body.
				}
			}
		});
		await signIn(page);
		await playFirstAlbumTrack(page);
		await expect
			.poll(() => page.evaluate(() => document.querySelector('audio')?.currentTime ?? 0), {
				timeout: 10_000
			})
			.toBeGreaterThan(0.2);

		await page.route('**/api/v1/tracks/trk-101/stream*', async (route) => {
			if (route.request().method() !== 'HEAD') {
				await route.continue();
				return;
			}
			await route.fulfill({
				status,
				headers: { 'Content-Type': 'application/json' },
				body: JSON.stringify({
					error: {
						code: status === 409 ? 'playback_replaced' : 'forbidden',
						message: 'Stream invalid.'
					}
				})
			});
		});

		const queueBefore = await storedQueue(page);
		const positionMs = await page.evaluate(
			() => Math.round((document.querySelector('audio')?.currentTime ?? 0) * 1000)
		);
		await page.evaluate(() =>
			document.querySelector('audio')?.dispatchEvent(new Event('waiting'))
		);
		await expect(page.locator('.player .play')).toHaveAttribute('aria-busy', 'true');

		await expect.poll(() => starts.length, { timeout: 12_000 }).toBeGreaterThanOrEqual(2);
		await expect
			.poll(() => page.evaluate(() => !document.querySelector('audio')?.paused), {
				timeout: 12_000
			})
			.toBe(true);
		await expect(page.locator('.player .title')).toHaveText('Glass Meridian');
		await expect.poll(() => storedQueue(page)).toEqual(queueBefore);

		const replacement = starts.at(-1)!;
		expect(replacement.requestId).toBe(starts[0].requestId);
		expect(replacement.preferCompatible).toBeUndefined();
		expect(replacement.positionMs ?? 0).toBeGreaterThanOrEqual(positionMs);
		expect(replacement.positionMs ?? 0).toBeLessThanOrEqual(positionMs + 10_000);
		expect(Array.isArray(replacement.audioFormats)).toBe(true);
		expect(replacement.audioFormats).toContain('mp3');
	});
}

test('starts a progressive stream at the requested offset and keeps seek/pause affordances', async ({
	page
}) => {
	await page.setViewportSize({ width: 1440, height: 900 });
	const audio = silentMp3(90_000);
	const starts: StartBody[] = [];
	await page.route('**/api/v1/playback/start', async (route) => {
		const body = route.request().postDataJSON() as StartBody | null;
		if (body?.trackId !== 'trk-101') {
			await route.continue();
			return;
		}
		starts.push(body);
		await route.fulfill({
			status: 200,
			headers: { 'Content-Type': 'application/json' },
			body: JSON.stringify({
				trackId: 'trk-101',
				playSessionId: `ps_progressive_${starts.length}`,
				mediaSourceId: 'rnd_progressive',
				streamUrl: '/api/v1/tracks/trk-101/stream?ps=progressive',
				durationMs: 90_000,
				playMethod: 'Transcode',
				rangeSupported: false,
				serverTimeMs: Date.now(),
				timebase: {
					id: `tb_progressive_${starts.length}`,
					startedAt: new Date().toISOString(),
					basePositionMs: body.positionMs ?? 0
				},
				replaced: false
			})
		});
	});
	await page.route('**/api/v1/tracks/trk-101/stream*', async (route) => {
		await route.fulfill({
			status: 200,
			headers: {
				'Content-Type': 'audio/mpeg',
				'Content-Length': String(audio.length),
				'Accept-Ranges': 'none'
			},
			body: audio
		});
	});
	let stops = 0;
	await page.route('**/api/v1/playback/stop', async (route) => {
		stops += 1;
		await route.fulfill({ status: 204 });
	});

	await signIn(page);
	await playFirstAlbumTrack(page);
	expect(starts[0].audioFormats).toContain('mp3');
	expect(starts[0].preferCompatible).toBeUndefined();
	await expect(page.getByText(/Preparing audio/)).toHaveCount(0);
	await expect
		.poll(() =>
			page.evaluate(() =>
				Number((document.querySelector('.player .seek input') as HTMLInputElement).value)
			)
		)
		.toBeLessThan(5_000);

	await page.locator('.player .seek input').evaluate((element) => {
		const range = element as HTMLInputElement;
		range.value = '60000';
		range.dispatchEvent(new Event('input', { bubbles: true }));
	});
	await expect.poll(() => starts.length, { timeout: 10_000 }).toBeGreaterThanOrEqual(2);
	expect(starts[1].positionMs).toBe(60_000);
	expect(starts[1].preferCompatible).toBe(true);
	await expect
		.poll(() =>
			page.evaluate(() =>
				Number((document.querySelector('.player .seek input') as HTMLInputElement).value)
			)
		)
		.toBeGreaterThan(59_000);
	await expect
		.poll(() => page.evaluate(() => document.querySelector('audio')?.currentTime ?? 99), {
			timeout: 10_000
		})
		.toBeLessThan(2);
	await expect
		.poll(() => page.evaluate(() => !document.querySelector('audio')?.paused), {
			timeout: 10_000
		})
		.toBe(true);

	await pause(page);
	await expect.poll(() => stops, { timeout: 10_000 }).toBeGreaterThanOrEqual(1);
	expect(await page.evaluate(() => document.querySelector('audio')?.hasAttribute('src'))).toBe(false);
	await expect(page.locator('.player .title')).toHaveText('Glass Meridian');
	await expect
		.poll(() =>
			page.evaluate(() =>
				Number((document.querySelector('.player .seek input') as HTMLInputElement).value)
			)
		)
		.toBeGreaterThan(59_000);
	const startsBeforePausedSeek = starts.length;
	await page.locator('.player .seek input').evaluate((element) => {
		const range = element as HTMLInputElement;
		range.value = '75000';
		range.dispatchEvent(new Event('input', { bubbles: true }));
	});
	await page.waitForTimeout(800);
	expect(starts.length).toBe(startsBeforePausedSeek);

	await page.locator('.player .play').click();
	await expect.poll(() => starts.length, { timeout: 10_000 }).toBe(startsBeforePausedSeek + 1);
	expect(starts.at(-1)!.positionMs).toBe(75_000);
	expect(starts.at(-1)!.preferCompatible).toBe(true);
	expect(starts.at(-1)!.requestId).toBe(starts[0].requestId);
	await expect
		.poll(() =>
			page.evaluate(() =>
				Number((document.querySelector('.player .seek input') as HTMLInputElement).value)
			)
		)
		.toBeGreaterThan(74_000);
	await expect(page.locator('.player .title')).toHaveText('Glass Meridian');
	await expect.poll(() => storedQueue(page)).toEqual({
		index: 0,
		titles: ['Glass Meridian', 'Paper Orbit', 'Low Tide Letters', 'Meridian Reprise']
	});
});

test('a later rapid track selection wins over a delayed start response', async ({ page }) => {
	await page.setViewportSize({ width: 1440, height: 900 });
	await signIn(page);
	await page.goto('/album/alb-1');

	let releaseFirst: () => void = () => {};
	let firstStartSeen = false;
	await page.route('**/api/v1/playback/start', async (route) => {
		const body = route.request().postDataJSON() as StartBody | null;
		if (body?.trackId === 'trk-101' && !firstStartSeen) {
			firstStartSeen = true;
			await new Promise<void>((resolve) => {
				releaseFirst = resolve;
			});
			await route.continue().catch(() => undefined);
			return;
		}
		await route.continue();
	});

	await page
		.locator('.track-row', { hasText: 'Glass Meridian' })
		.locator('.row-play')
		.click();
	await expect.poll(() => firstStartSeen, { timeout: 10_000 }).toBe(true);
	await page
		.locator('.track-row', { hasText: 'Paper Orbit' })
		.locator('.row-play')
		.click();

	await expect(page.locator('.player .title')).toHaveText('Paper Orbit');
	await expect
		.poll(() => page.evaluate(() => !document.querySelector('audio')?.paused), {
			timeout: 10_000
		})
		.toBe(true);
	expect(await page.evaluate(() => document.querySelector('audio')?.src)).toContain(
		'/tracks/trk-102/stream'
	);

	releaseFirst();
	await page.waitForTimeout(700);
	await expect(page.locator('.player .title')).toHaveText('Paper Orbit');
	expect(await page.evaluate(() => document.querySelector('audio')?.src)).toContain(
		'/tracks/trk-102/stream'
	);
});

test('warms the next recommended track and switches while history is still uploading', async ({ page }) => {
	await page.setViewportSize({ width: 1440, height: 900 });
	await page.addInitScript(() => localStorage.setItem('music.autoplayContinuation', 'false'));
	await signIn(page);

	let releaseHistory!: () => void;
	const holdHistory = new Promise<void>((resolve) => { releaseHistory = resolve; });
	const history: { trackId: string; event: string }[] = [];
	await page.route('**/api/v1/history/events', async (route) => {
		history.push(...route.request().postDataJSON().events);
		await holdHistory;
		await route.continue();
	});
	await page.route('**/api/v1/recommendations/similar?*', (route) => route.fulfill({
		json: {
			items: [{
				type: 'track', id: 'trk-105', title: 'Tidal Notions', subtitle: 'Song',
				artUrl: '/api/v1/art/alb-2?w=320', reason: 'Similar track', signals: []
			}]
		}
	}));
	const starts: string[] = [];
	let detailReads = 0;
	let nextStreams = 0;
	page.on('request', (request) => {
		const path = new URL(request.url()).pathname;
		if (path === '/api/v1/playback/start') starts.push(request.postDataJSON().trackId);
		if (path === '/api/v1/tracks/trk-105') detailReads += 1;
		if (path === '/api/v1/tracks/trk-105/stream') nextStreams += 1;
	});

	try {
		await playFirstAlbumTrack(page);
		await page.locator('.player .meta').click();
		await page.waitForURL('**/now-playing');
		await expect(page.getByRole('heading', { level: 1, name: 'Glass Meridian' })).toBeVisible();
		const warm = page.waitForResponse((response) =>
			new URL(response.url()).pathname === '/api/v1/tracks/trk-105' && response.ok());
		await page.getByLabel('More player options', { exact: true }).click();
		await page.getByRole('menuitem', { name: 'Play similar', exact: true }).click();
		await warm;
		expect(starts).toEqual(['trk-101']);
		expect(nextStreams).toBe(0);
		await expect.poll(() => history.length).toBe(1);

		await page.getByRole('button', { name: 'Next', exact: true }).first().click();
		await expect.poll(() => page.locator('audio').evaluate(
			(audio: HTMLAudioElement) => !audio.paused && audio.currentSrc.includes('/trk-105/stream')
		)).toBe(true);
		expect(detailReads).toBe(1);
		expect(history).toHaveLength(1);
	} finally {
		releaseHistory();
	}
	await expect.poll(() => history.map(({ trackId, event }) => `${trackId}:${event}`)).toEqual([
		'trk-101:start', 'trk-101:skip', 'trk-105:start'
	]);
	await expect(
		page.getByRole('region', { name: 'Player', exact: true }).getByRole('button', { name: 'Next', exact: true })
	).toBeDisabled();
	const position = await page.locator('audio').evaluate((audio: HTMLAudioElement) => audio.currentTime);
	await expect.poll(() => page.locator('audio').evaluate(
		(audio: HTMLAudioElement) => audio.paused ? 0 : audio.currentTime
	)).toBeGreaterThan(position);
	expect(starts).toEqual(['trk-101', 'trk-105']);
});

test('stops the old track before a delayed new start commits', async ({ page }) => {
	await page.setViewportSize({ width: 1440, height: 900 });
	await signIn(page);
	await playFirstAlbumTrack(page);

	let releaseNext: () => void = () => {};
	let nextStartSeen = false;
	await page.route('**/api/v1/playback/start', async (route) => {
		const body = route.request().postDataJSON() as StartBody | null;
		if (body?.trackId === 'trk-102' && !nextStartSeen) {
			nextStartSeen = true;
			await new Promise<void>((resolve) => {
				releaseNext = resolve;
			});
			await route.continue().catch(() => undefined);
			return;
		}
		await route.continue();
	});

	await page
		.locator('.track-row', { hasText: 'Paper Orbit' })
		.locator('.row-play')
		.click();
	await expect.poll(() => nextStartSeen, { timeout: 10_000 }).toBe(true);
	await expect(page.locator('.player .title')).toHaveText('Paper Orbit');
	expect(await page.evaluate(() => document.querySelector('audio')?.paused)).toBe(true);

	releaseNext();
	await expect
		.poll(() => page.evaluate(() => !document.querySelector('audio')?.paused), {
			timeout: 10_000
		})
		.toBe(true);
	await expect(page.locator('.player .title')).toHaveText('Paper Orbit');
});

test('signs out when playback stop reports a revoked session', async ({ page }) => {
	await page.setViewportSize({ width: 1440, height: 900 });
	await signIn(page);
	await playFirstAlbumTrack(page);
	await page.route('**/api/v1/playback/stop', async (route) => {
		await route.fulfill({
			status: 401,
			headers: { 'Content-Type': 'application/json' },
			body: JSON.stringify({
				error: { code: 'session_revoked', message: 'Sign in again.', retryable: false }
			})
		});
	});

	await page.locator('.player button[aria-label="Next"]').click();
	await page.waitForURL('**/setup', { timeout: 10_000 });
	await expect(page.getByRole('button', { name: 'Sign in' })).toBeVisible();
});

test('reuses the native stream on a transient network error', async ({ page }) => {
	await page.setViewportSize({ width: 1440, height: 900 });
	const starts: StartBody[] = [];
	page.on('request', (request) => {
		if (request.method() === 'POST' && request.url().endsWith('/api/v1/playback/start')) {
			try {
				const body = request.postDataJSON() as StartBody;
				if (body?.trackId === 'trk-101') starts.push(body);
			} catch {
				// Ignore a request without a readable body.
			}
		}
	});
	await signIn(page);
	await playFirstAlbumTrack(page);
	const before = starts.length;
	await page.evaluate(() => {
		const audio = document.querySelector('audio');
		if (!audio) return;
		Object.defineProperty(audio, 'error', {
			configurable: true,
			value: { code: 2, message: 'MEDIA_ERR_NETWORK' }
		});
		audio.dispatchEvent(new Event('error'));
	});
	await expect
		.poll(() => page.evaluate(() => !document.querySelector('audio')?.paused), {
			timeout: 12_000
		})
		.toBe(true);
	await page.waitForTimeout(800);
	expect(starts).toHaveLength(before);
	expect(starts.some((start) => start.preferCompatible === true)).toBe(false);
});

test('handles one play NotSupportedError without double recovery', async ({ page }) => {
	await page.setViewportSize({ width: 1440, height: 900 });
	const starts: StartBody[] = [];
	page.on('request', (request) => {
		if (request.method() === 'POST' && request.url().endsWith('/api/v1/playback/start')) {
			try {
				const body = request.postDataJSON() as StartBody;
				if (body?.trackId === 'trk-101') starts.push(body);
			} catch {
				// Ignore a request without a readable body.
			}
		}
	});
	await signIn(page);
	await playFirstAlbumTrack(page);
	await pause(page);
	const before = starts.length;

	await page.evaluate(() => {
		const audio = document.querySelector('audio');
		if (!audio) return;
		const original = audio.play.bind(audio);
		let rejected = false;
		audio.play = () => {
			if (rejected) return original();
			rejected = true;
			Object.defineProperty(audio, 'error', {
				configurable: true,
				value: { code: 4, message: 'MEDIA_ERR_SRC_NOT_SUPPORTED' }
			});
			setTimeout(() => {
				audio.dispatchEvent(new Event('error'));
				Object.defineProperty(audio, 'error', { configurable: true, value: null });
			}, 0);
			return Promise.reject(new DOMException('Unsupported audio', 'NotSupportedError'));
		};
	});

	await page.locator('.player .play').click();
	await expect
		.poll(() => starts.filter((start) => start.preferCompatible === true).length, {
			timeout: 12_000
		})
		.toBe(1);
	expect(starts).toHaveLength(before + 1);
	await expect
		.poll(() => page.evaluate(() => !document.querySelector('audio')?.paused), {
			timeout: 12_000
		})
		.toBe(true);
});

test('downgrades a native decoder error and reconnects compatible streams without trying native again', async ({
	page
}) => {
	await page.setViewportSize({ width: 1440, height: 900 });
	const starts: StartBody[] = [];
	page.on('request', (request) => {
		if (request.method() === 'POST' && request.url().endsWith('/api/v1/playback/start')) {
			try {
				const body = request.postDataJSON() as StartBody;
				if (body?.trackId === 'trk-101') starts.push(body);
			} catch {
				// Ignore a request without a readable body.
			}
		}
	});
	await signIn(page);
	await playFirstAlbumTrack(page);
	await expect
		.poll(() => page.evaluate(() => document.querySelector('audio')?.currentTime ?? 0), {
			timeout: 10_000
		})
		.toBeGreaterThan(0.2);

	const compatibleStart = page.waitForResponse(
		(response) =>
			response.url().endsWith('/api/v1/playback/start') &&
			response.request().method() === 'POST' &&
			(response.request().postDataJSON() as StartBody).preferCompatible === true
	);
	await page.evaluate(() => {
		const audio = document.querySelector('audio');
		if (!audio) return;
		Object.defineProperty(audio, 'error', {
			configurable: true,
			value: { code: 4, message: 'MEDIA_ERR_SRC_NOT_SUPPORTED' }
		});
		audio.dispatchEvent(new Event('error'));
	});
	const compatible = await (await compatibleStart).json();
	const downgrade = starts[1];
	expect(downgrade.preferCompatible).toBe(true);
	expect(downgrade.requestId).toBe(starts[0].requestId);

	await expect
		.poll(
			() => page.locator('audio').evaluate(
				(audio: HTMLAudioElement, streamUrl: string) =>
					!audio.paused && audio.currentSrc === new URL(streamUrl, location.href).href,
				compatible.streamUrl
			),
			{ timeout: 12_000 }
		)
		.toBe(true);
	await page.evaluate(() => {
		const audio = document.querySelector('audio');
		if (!audio) return;
		Object.defineProperty(audio, 'error', { configurable: true, value: null });
		audio.dispatchEvent(new Event('error'));
	});
	if (!compatible.rangeSupported) {
		await expect.poll(() => starts.length).toBe(3);
		expect(starts[2]).toMatchObject({
			preferCompatible: true,
			requestId: downgrade.requestId
		});
	}
	await page.waitForTimeout(1200);
	expect(starts).toHaveLength(compatible.rangeSupported ? 2 : 3);
});
