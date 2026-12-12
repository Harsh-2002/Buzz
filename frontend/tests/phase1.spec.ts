import { expect, test, type Page } from '@playwright/test';
import { e2ePassword, e2eUsername, isComposed } from './e2e-env.ts';

async function signIn(page: Page): Promise<void> {
	await page.goto('/setup');
	const button = page.getByRole('button', { name: 'Sign in' });
	await button.waitFor({ state: 'visible' });
	await page.getByLabel('Username').fill(e2eUsername);
	await page.getByLabel('Password').fill(e2ePassword);
	await button.click();
	await page.getByRole('heading', { level: 2, name: 'Recently added' }).waitFor({
		timeout: 20_000
	});
}

async function playFirstTrack(page: Page): Promise<void> {
	await page.goto('/album/alb-1');
	await page.locator('.album-hero .button--primary', { hasText: 'Play' }).click();
	await expect
		.poll(() => page.evaluate(() => !document.querySelector('audio')?.paused), {
			timeout: 10_000
		})
		.toBe(true);
}

test.describe('phase 1 product', () => {
	test.use({ viewport: { width: 390, height: 844 } });

	test('Home shows continue, explainable shelves, and the fallback', async ({ page }) => {
		await signIn(page);
		await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
		await expect(page.getByRole('heading', { level: 2, name: 'Continue listening' })).toBeVisible();
		await expect(
			page
				.getByRole('region', { name: 'Continue listening' })
				.getByText('Low Tide Letters', { exact: true })
		).toBeVisible();
		// The cover is also a Resume button now; this is the text button.
		await expect(page.getByRole('button', { name: /^Resume ·/ })).toBeVisible();
		await expect(page.getByRole('heading', { level: 2, name: 'Recently added' })).toBeVisible();
		// The canonical library has 24 tracks, so the full recently_added shelf
		// carries every track and recently_played dedupes away behind it.
		await expect(
			page
				.locator('section.shelf', {
					has: page.getByRole('heading', { level: 2, name: 'Recently added' })
				})
				.locator('.rail > *')
		).toHaveCount(24);
		await expect(
			page.getByRole('heading', { level: 2, name: 'Because you played Aster Vale' })
		).toBeVisible();
		await expect(page.getByRole('heading', { level: 2, name: 'Genres' })).toBeVisible();
		await expect(page.getByText('Because you played Aster Vale.', { exact: true })).toHaveCount(0);
		await expect(page.getByRole('link', { name: 'All albums' })).toBeVisible();
	});

	test('Home follows playback and resumes the current queue without leaving Home', async ({ page }) => {
		await signIn(page);
		const hero = page.getByRole('region', { name: 'Continue listening' });
		await expect(hero.locator('.hero-line')).toHaveText('Low Tide Letters');
		await playFirstTrack(page);
		await page.getByRole('navigation', { name: 'Main' }).getByRole('link', { name: 'Home', exact: true }).click();
		const bar = page.getByRole('region', { name: 'Player', exact: true });
		const audio = page.locator('audio');
		await expect(hero.locator('.hero-line')).toHaveText('Glass Meridian');
		await expect(hero.getByRole('button', { name: /^Pause ·/ })).toBeVisible();

		await audio.evaluate((element) => element.dispatchEvent(new Event('ended')));
		await expect(bar.locator('.title')).toHaveText('Paper Orbit');
		await expect(hero.locator('.hero-line')).toHaveText('Paper Orbit');
		await expect(hero.getByAltText('Artwork for Paper Orbit')).toBeVisible();
		const pause = hero.getByRole('button', { name: /^Pause ·/ });
		await expect(pause).toBeVisible();
		const buttonWidth = (await pause.boundingBox())?.width;
		await audio.evaluate((element: HTMLAudioElement) => {
			element.currentTime = 13;
		});
		await expect(pause).toHaveText(/^Pause · 0:1[3-9]$/);
		expect((await pause.boundingBox())?.width).toBe(buttonWidth);
		await expect.poll(() => page.evaluate(() => {
			const scale = (selector: string) => getComputedStyle(document.querySelector(selector)!).transform;
			return scale('.continue-progress span') === scale('.player .progress span');
		})).toBe(true);

		const source = await audio.evaluate((element: HTMLAudioElement) => element.currentSrc);
		await pause.click();
		const resume = hero.getByRole('button', { name: /^Resume · 0:1[3-9]$/ });
		await expect(resume).toBeVisible();
		expect((await resume.boundingBox())?.width).toBe(buttonWidth);
		await resume.click();
		await expect(pause).toBeVisible();
		expect(await audio.evaluate((element: HTMLAudioElement) => element.currentSrc)).toBe(source);
		await pause.click();
		await expect(resume).toBeVisible();
		const savedPosition = await resume.innerText();
		await page.reload();
		await expect(bar.locator('.title')).toHaveText('Paper Orbit');
		await expect(hero.locator('.hero-line')).toHaveText('Paper Orbit');
		await expect(resume).toHaveText(savedPosition);
		expect(await audio.evaluate((element: HTMLAudioElement) => element.paused)).toBe(true);
	});

	test('favorite heart writes through to Liked Songs', async ({ page }) => {
		await signIn(page);
		await page.goto('/album/alb-1');
		const glass = page.locator('.track-row', { hasText: 'Glass Meridian' }).locator('.heart');
		if ((await glass.getAttribute('aria-pressed')) !== 'true') {
			await glass.click();
			await expect(glass).toHaveAttribute('aria-pressed', 'true');
		}
		const row = page.locator('.track-row', { hasText: 'Paper Orbit' });
		const heart = row.locator('.heart');
		// Earlier suites may have exercised this favorite in the shared fixture.
		if ((await heart.getAttribute('aria-pressed')) === 'true') {
			await heart.click();
			await expect(heart).toHaveAttribute('aria-pressed', 'false');
		}
		await expect(heart).toHaveAttribute('aria-pressed', 'false');
		await heart.click();
		await expect(heart).toHaveAttribute('aria-pressed', 'true');
		await page.goto('/library/liked');
		const likedRow = page.locator('.track-row', { hasText: 'Paper Orbit' });
		await expect(likedRow).toBeVisible();
		await likedRow.locator('.heart').click();
		await expect(page.locator('.track-row', { hasText: 'Paper Orbit' })).toHaveCount(0);
		await expect(page.locator('.track-row')).toHaveCount(2);
	});

	test('keeps playback through route changes and restores paused after reload', async ({ page }) => {
		await signIn(page);
		await playFirstTrack(page);
		const before = await page.evaluate(() => {
			const audio = document.querySelector('audio');
			return { src: audio?.src, currentTime: audio?.currentTime, paused: audio?.paused };
		});
		expect(before.paused).toBe(false);
		expect(before.src).toContain('/api/v1/tracks/trk-101/stream');
		expect(
			await page.evaluate(() => navigator.mediaSession?.metadata?.title ?? null)
		).toBe('Glass Meridian');

		await page.getByRole('link', { name: 'Library', exact: true }).click();
		await page.waitForURL('**/library/albums');
		await page.waitForTimeout(700);
		const after = await page.evaluate(() => {
			const audio = document.querySelector('audio');
			return { src: audio?.src, currentTime: audio?.currentTime, paused: audio?.paused };
		});
		expect(after.src).toBe(before.src);
		expect(after.paused).toBe(false);
		expect(after.currentTime ?? 0).toBeGreaterThan(before.currentTime ?? 0);

		await page.locator('.player .play').click();
		await expect
			.poll(() => page.evaluate(() => document.querySelector('audio')?.paused))
			.toBe(true);

		await page.reload();
		await expect(page.locator('.player .title')).toHaveText('Glass Meridian');
		expect(await page.evaluate(() => document.querySelector('audio')?.paused)).toBe(true);
		await page.locator('.player .play').click();
		await expect
			.poll(() => page.evaluate(() => !document.querySelector('audio')?.paused), {
				timeout: 10_000
			})
			.toBe(true);
	});

	test('shows a persistent unsupported-format alert without replacing track text', async ({
		page
	}) => {
		await signIn(page);
		await page.route('**/api/v1/playback/start', async (route) => {
			const body = route.request().postDataJSON() as { trackId?: string } | null;
			if (body?.trackId !== 'trk-124') {
				await route.continue();
				return;
			}
			await route.fulfill({
				status: 415,
				headers: { 'Content-Type': 'application/json' },
				body: JSON.stringify({
					error: {
						code: 'unsupported_media',
						message: "Jellyfin couldn't play or convert this track.",
						retryable: false
					}
				})
			});
		});

		const player = page.locator('.player');
		await page
			.locator('.shelf')
			.first()
			.locator('.media-card', { hasText: 'Signal Moss' })
			.click();

		const alert = page.locator('.playback-alert');
		await expect(alert).toBeVisible();
		await expect(alert).toContainText("Can't play this track");
		await expect(alert).toContainText("Jellyfin couldn't play or convert this track.");
		await expect(alert.getByRole('button', { name: 'Retry' })).toBeVisible();
		await expect(player.locator('.title')).toHaveText('Signal Moss');
		await expect(player.locator('.subtitle')).toHaveText('Fable Circuit · Circuit Bloom');
		await expect(player.locator('.play')).toBeVisible();
		await expect(player.locator('.transport')).toBeVisible();

		const alertBox = await alert.boundingBox();
		const playerBox = await player.boundingBox();
		expect(alertBox).not.toBeNull();
		expect(playerBox).not.toBeNull();
		expect(alertBox!.y + alertBox!.height).toBeLessThanOrEqual(playerBox!.y + 1);

		await page.setViewportSize({ width: 1440, height: 900 });
		await expect(alert).toBeVisible();
		const desktopAlertBox = await alert.boundingBox();
		const desktopPlayerBox = await player.boundingBox();
		expect(desktopAlertBox).not.toBeNull();
		expect(desktopPlayerBox).not.toBeNull();
		expect(desktopAlertBox!.y + desktopAlertBox!.height).toBeLessThanOrEqual(
			desktopPlayerBox!.y + 1
		);
		await expect(player.locator('.title')).toHaveText('Signal Moss');
		await expect(player.locator('.subtitle')).toHaveText('Fable Circuit · Circuit Bloom');

		await page.setViewportSize({ width: 390, height: 844 });
		await player.locator('.meta').click();
		await page.waitForURL('**/now-playing');
		const panelAlert = page.locator('.panel .playback-alert');
		await expect(panelAlert).toBeVisible();
		await expect(panelAlert).toContainText("Can't play this track");
		await expect(panelAlert.getByRole('button', { name: 'Retry' })).toBeVisible();
		await expect(page.locator('.panel h2')).toHaveText('Signal Moss');
		await expect(page.getByRole('region', { name: 'Track details' })).toContainText('Fable Circuit');
	});

	for (const entry of ['Now Playing', 'track menu']) {
		test(`Play similar from ${entry} updates the queue without interrupting the current song`, async ({ page }) => {
			await signIn(page);
			await playFirstTrack(page);
			const audio = page.locator('audio');
			await expect.poll(() => audio.evaluate((element: HTMLAudioElement) => element.currentTime))
				.toBeGreaterThan(0.5);
			const before = await audio.evaluate((element: HTMLAudioElement) => {
				for (const event of ['pause', 'seeking', 'emptied']) {
					element.addEventListener(event, () => { element.dataset.interrupted = event; });
				}
				return { source: element.currentSrc, time: element.currentTime };
			});
			const similar = page.waitForResponse('**/api/v1/recommendations/similar?*');
			const openPlayer = () => page.locator('.player .meta').click();
			if (entry === 'Now Playing') {
				await openPlayer();
				await page.getByRole('button', { name: 'Play similar', exact: true }).click();
			} else {
				await page.getByLabel('More options for Glass Meridian').click();
				await page.getByRole('menuitem', { name: 'Play similar', exact: true }).click();
				await openPlayer();
			}
			const response = await similar;
			expect(response.ok()).toBe(true);
			const recommendations = (await response.json()).items;
			expect(recommendations.length).toBeGreaterThan(0);
			await page.locator('.now header').getByRole('link', { name: 'Queue', exact: true }).click();
			await page.waitForURL('**/queue');
			await expect(page.locator('.queue-list')).toContainText(recommendations[0].title);
			await expect.poll(() => audio.evaluate((element: HTMLAudioElement) => element.currentTime))
				.toBeGreaterThan(before.time + 0.25);
			await expect(audio).not.toHaveAttribute('data-interrupted');
			expect(await audio.evaluate((element: HTMLAudioElement) => element.currentSrc)).toBe(before.source);
		});
	}

	test('Quick Connect starts a code, with composed-mode approval handled separately', async ({ page }) => {
		await page.goto('/setup');
		await page.getByRole('button', { name: 'Use Quick Connect' }).click();
		if (isComposed) {
			await expect(page.locator('.code')).toHaveText(/^\d{6}$/);
			await expect(page.getByText('Waiting for approval…')).toBeVisible();
			await page.getByRole('button', { name: 'Back' }).click();
			await expect(page.locator('.code')).toHaveCount(0);
			return;
		}
		// The fixture seeds 482913 only for the first start on a server, so accept any
		// code: every fixture flow is approved after a second either way.
		await expect(page.locator('.code')).toHaveText(/^\d{6}$/);
		await page.waitForURL('/', { timeout: 20_000 });
		await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
	});

	test('cached Home and Library remain browsable offline', async ({ page, context }) => {
		await signIn(page);
		await page.goto('/library/albums');
		await expect(page.getByRole('heading', { level: 1, name: 'Albums' })).toBeVisible();
		await page.getByRole('link', { name: 'Home', exact: true }).click();
		await page.waitForURL('/');
		await expect(page.getByRole('heading', { level: 2, name: 'Recently added' })).toBeVisible();

		await context.setOffline(true);
		await expect(page.getByText('Offline. Connect to play.')).toBeVisible();
		await page.getByRole('link', { name: 'Library', exact: true }).click();
		await page.waitForURL('**/library/albums');
		await expect(page.getByRole('heading', { level: 1, name: 'Albums' })).toBeVisible();
		await expect(page.getByText(/Offline · showing saved library/)).toBeVisible();
		await page.getByRole('link', { name: 'Home', exact: true }).click();
		await page.waitForURL('/');
		await expect(page.getByRole('heading', { level: 2, name: 'Recently added' })).toBeVisible();
		await context.setOffline(false);
	});
});

test('composed: plays and seeks the transcoded ALAC fallback without moving the queue anchor', async ({
	page
}) => {
	test.skip(!isComposed, 'Requires the composed Go origin with a transcoding fake Jellyfin.');
	test.setTimeout(90_000);
	await page.setViewportSize({ width: 1440, height: 900 });
	await signIn(page);

	const startStatuses: number[] = [];
	const preparingCodes: string[] = [];
	const startBodies: Array<{
		trackId?: string;
		positionMs?: number;
		audioFormats?: string[];
		preferCompatible?: boolean;
	}> = [];
	page.on('request', (request) => {
		if (request.method() === 'POST' && request.url().endsWith('/api/v1/playback/start')) {
			try {
				const body = request.postDataJSON() as {
					trackId?: string;
					positionMs?: number;
					audioFormats?: string[];
					preferCompatible?: boolean;
				};
				if (body?.trackId === 'trk-124') startBodies.push(body);
			} catch {
				// Ignore a request without a readable body.
			}
		}
	});
	page.on('response', (response) => {
		if (
			response.request().method() === 'POST' &&
			response.url().endsWith('/api/v1/playback/start')
		) {
			startStatuses.push(response.status());
			if (response.status() === 503) {
				void response
					.json()
					.then((body: { error?: { code?: string } }) => {
						if (body.error?.code === 'playback_preparing') {
							preparingCodes.push('playback_preparing');
						}
					})
					.catch(() => undefined);
			}
		}
	});

	const startResponsePromise = page.waitForResponse(
		(response) => {
			if (response.status() !== 200) return false;
			if (response.request().method() !== 'POST') return false;
			if (!response.url().endsWith('/api/v1/playback/start')) return false;
			const body = response.request().postDataJSON() as { trackId?: string } | null;
			return body?.trackId === 'trk-124';
		},
		{ timeout: 60_000 }
	);
	const streamResponsePromise = page.waitForResponse(
		(response) =>
			response.url().includes('/api/v1/tracks/trk-124/stream') &&
			(response.status() === 200 || response.status() === 206),
		{ timeout: 60_000 }
	);

	await page
		.locator('.shelf')
		.first()
		.locator('.media-card', { hasText: 'Signal Moss' })
		.click();

	const start = (await (await startResponsePromise).json()) as {
		playMethod: string;
		mediaSourceId: string;
		streamUrl: string;
		rangeSupported: boolean;
		timebase: { basePositionMs: number };
	};
	expect(start.playMethod).toBe('Transcode');
	expect(start.rangeSupported).toBe(false);
	expect(start.mediaSourceId).toBeTruthy();
	expect(start.mediaSourceId).not.toContain('jf-');
	expect(start.streamUrl).toContain('/tracks/trk-124/stream');
	expect(startBodies[0]?.audioFormats).toBeInstanceOf(Array);
	expect(startBodies[0]?.audioFormats).toContain('mp3');
	expect(startBodies[0]?.preferCompatible).toBeUndefined();

	const stream = await streamResponsePromise;
	expect(stream.headers()['content-type']).toMatch(/^audio\/mpeg/);

	await expect
		.poll(() => page.evaluate(() => !document.querySelector('audio')?.paused), {
			timeout: 45_000
		})
		.toBe(true);
	await expect(page.locator('.player .title')).toHaveText('Signal Moss');
	await expect(page.locator('.player .subtitle')).toHaveText('Fable Circuit · Circuit Bloom');
	await expect(page.getByText(/Preparing audio/)).toHaveCount(0);

	const seekStartPromise = page.waitForResponse(
		(response) => {
			if (response.status() !== 200) return false;
			if (response.request().method() !== 'POST') return false;
			if (!response.url().endsWith('/api/v1/playback/start')) return false;
			const body = response.request().postDataJSON() as {
				trackId?: string;
				positionMs?: number;
			} | null;
			return body?.trackId === 'trk-124' && (body.positionMs ?? 0) >= 29_000;
		},
		{ timeout: 60_000 }
	);
	await page.locator('.player .seek input').evaluate((element) => {
		const range = element as HTMLInputElement;
		range.value = '30000';
		range.dispatchEvent(new Event('input', { bubbles: true }));
	});
	const seekStart = (await (await seekStartPromise).json()) as {
		rangeSupported: boolean;
		timebase: { basePositionMs: number };
	};
	expect(seekStart.rangeSupported).toBe(false);
	expect(seekStart.timebase.basePositionMs).toBeGreaterThanOrEqual(29_000);
	expect(startBodies.at(-1)?.preferCompatible).toBe(true);
	await expect
		.poll(() =>
			page.evaluate(() =>
				Number((document.querySelector('.player .seek input') as HTMLInputElement).value)
			)
		)
		.toBeGreaterThan(29_000);
	await expect
		.poll(() => page.evaluate(() => !document.querySelector('audio')?.paused), { timeout: 45_000 })
		.toBe(true);
	await page.waitForTimeout(500);
	expect(preparingCodes).toHaveLength(0);
	expect(startStatuses.every((status) => status === 200)).toBe(true);

	await page.locator('.player').getByRole('link', { name: 'Queue', exact: true }).click();
	await page.waitForURL('**/queue');
	await expect(page.locator('.current h2')).toHaveText('Signal Moss');
	await expect(page.locator('.player .title')).toHaveText('Signal Moss');
	await expect
		.poll(() => page.evaluate(() => !document.querySelector('audio')?.paused), { timeout: 10_000 })
		.toBe(true);
});

test('autoplay continuation appends recommendations when the queue ends', async ({ page }) => {
	await page.setViewportSize({ width: 390, height: 844 });
	await signIn(page);
	await page.locator('.shelf').first().locator('.media-card').first().click();
	await expect
		.poll(() => page.evaluate(() => !document.querySelector('audio')?.paused), { timeout: 10_000 })
		.toBe(true);
	const firstTitle = await page.locator('.player .title').innerText();
	await expect
		.poll(() => page.evaluate(() => document.querySelector('audio')?.duration ?? 0), {
			timeout: 10_000
		})
		.toBeGreaterThan(1);
	await page.evaluate(() => {
		const audio = document.querySelector('audio');
		if (audio) audio.currentTime = Math.max(0, audio.duration - 0.2);
	});
	await expect
		.poll(() => page.locator('.player .title').innerText(), { timeout: 12_000 })
		.not.toBe(firstTitle);
	await expect
		.poll(() => page.evaluate(() => !document.querySelector('audio')?.paused), { timeout: 10_000 })
		.toBe(true);
});

test('offline does not resume a track the listener paused', async ({ page, context }) => {
	await page.setViewportSize({ width: 390, height: 844 });
	await signIn(page);
	await playFirstTrack(page);
	await page.locator('.player .play').click();
	await expect
		.poll(() => page.evaluate(() => document.querySelector('audio')?.paused))
		.toBe(true);
	const pausedAt = await page.evaluate(() => document.querySelector('audio')?.currentTime ?? 0);
	await context.setOffline(true);
	await expect(page.getByText('Offline. Connect to play.')).toBeVisible();
	await context.setOffline(false);
	await page.waitForTimeout(1000);
	expect(await page.evaluate(() => document.querySelector('audio')?.paused)).toBe(true);
	const after = await page.evaluate(() => document.querySelector('audio')?.currentTime ?? 0);
	expect(after).toBeCloseTo(pausedAt, 1);
});

test('cross-tab logout stops playback and returns to setup', async ({ context }) => {
	const first = await context.newPage();
	await first.setViewportSize({ width: 390, height: 844 });
	await signIn(first);
	await playFirstTrack(first);

	const second = await context.newPage();
	await second.setViewportSize({ width: 390, height: 844 });
	await second.goto('/');
	await expect(
		second.getByRole('heading', { level: 2, name: 'Recently added' })
	).toBeVisible();
	await second.locator('.player .play').click();
	await expect
		.poll(() => second.evaluate(() => !document.querySelector('audio')?.paused), { timeout: 10_000 })
		.toBe(true);

	await first.goto('/settings');
	await first.getByRole('button', { name: 'Sign out' }).click();
	await second.waitForURL('**/setup', { timeout: 15_000 });
	await expect
		.poll(() => second.evaluate(() => document.querySelector('audio')?.paused))
		.toBe(true);
	await expect(second.getByRole('button', { name: 'Sign in' })).toBeVisible();
});
