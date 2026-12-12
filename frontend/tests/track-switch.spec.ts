import { expect, test, type Page } from '@playwright/test';
import { e2ePassword, e2eUsername, isComposed } from './e2e-env.ts';

test.skip(isComposed, 'Needs the fixture library and a delayed art route.');

// Switching songs must not flash an empty cover, an empty title, a moving
// line or a request for data we already hold. The art route is slowed so a
// swap that waits on the network is visible to the frame sampler.

const ART_DELAY_MS = 600;

async function signIn(page: Page): Promise<void> {
	await page.goto('/setup');
	await page.getByLabel('Username').fill(e2eUsername);
	await page.getByLabel('Password').fill(e2ePassword);
	await page.getByRole('button', { name: 'Sign in' }).click();
	await page.waitForURL('/');
	await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
}

function playerBar(page: Page) {
	return page.getByRole('region', { name: 'Player', exact: true });
}

async function playNext(page: Page, album: string, title: string): Promise<void> {
	await page.goto(`/album/${album}`);
	const row = page.locator('.track-row', { hasText: title }).first();
	await row.locator('summary').click();
	await page.getByRole('menuitem', { name: 'Play next', exact: true }).click();
	await page.keyboard.press('Escape');
}

// Glass Meridian (alb-1) → Lantern Hours (alb-3) → Tidal Notions (alb-2) →
// Paper Orbit (alb-1): every step but the last brings a new album's cover.
async function startMixedQueue(page: Page): Promise<void> {
	await signIn(page);
	await page.goto('/album/alb-1');
	await page.locator('.album-hero .button--primary', { hasText: 'Play' }).click();
	await expect(playerBar(page).locator('.title')).toHaveText('Glass Meridian');
	await expect
		.poll(() => page.evaluate(() => !document.querySelector('audio')?.paused), {
			timeout: 10_000
		})
		.toBe(true);
	await playNext(page, 'alb-2', 'Tidal Notions');
	await playNext(page, 'alb-3', 'Lantern Hours');
}

// Full-page loads between steps leave the queue paused; resume it so the
// player prepares the next entry the way it does in a real session.
async function resumePlayback(page: Page): Promise<void> {
	await playerBar(page).getByRole('button', { name: 'Play', exact: true }).click();
	await expect
		.poll(() => page.evaluate(() => !document.querySelector('audio')?.paused), {
			timeout: 10_000
		})
		.toBe(true);
}

// The catalog read for one song (`/tracks/{id}`), not its audio stream.
function catalogReads(paths: string[]): string[] {
	return paths.filter((path) => /^\/api\/v1\/tracks\/[^/]+$/.test(path));
}

interface Frame {
	t: number;
	title: string;
	subtitle: string;
	/** Share of the cover box painted by a decoded image (0 = the placeholder). */
	coverage: number;
	/** Opacity of the cover layer on top, null when none. */
	front: number | null;
	layers: number;
	/** Geometry that must not move while the song changes. */
	box: string;
	/** The bar's elapsed / total text. */
	time: string;
}

interface Sample {
	frames: Frame[];
	shifts: number;
}

type Surface = 'bar' | 'now';

const SELECTORS: Record<Surface, { root: string; art: string; title: string; subtitle: string }> = {
	bar: {
		root: '.player',
		art: '.player .art',
		title: '.player .title',
		subtitle: '.player .subtitle'
	},
	now: {
		root: '.now',
		art: '.now .art-stage .art',
		title: '.now .stage-title',
		subtitle: '.now .stage-details'
	}
};

// One entry per animation frame until `stopSampler`: what the surface shows,
// how much of the cover box is painted by a decoded image, the layer opacity,
// the geometry, and every layout shift.
async function installSampler(page: Page, surface: Surface): Promise<void> {
	await page.evaluate((selectors) => {
		const w = window as unknown as {
			__frames: Frame[];
			__shifts: number;
			__run: boolean;
		};
		w.__frames = [];
		w.__shifts = 0;
		w.__run = true;
		new PerformanceObserver((list) => {
			for (const entry of list.getEntries() as unknown as Array<{
				value: number;
				hadRecentInput: boolean;
			}>) {
				if (!entry.hadRecentInput) w.__shifts += entry.value;
			}
		}).observe({ type: 'layout-shift', buffered: false });

		const start = performance.now();
		const rect = (element: Element | null): string => {
			if (!element) return 'none';
			const { x, y, width, height } = element.getBoundingClientRect();
			return [x, y, width, height].map((value) => Math.round(value * 100) / 100).join(',');
		};
		const tick = () => {
			if (!w.__run) return;
			const art = document.querySelector(selectors.art);
			let hidden = 1;
			let layers = 0;
			let front: number | null = null;
			for (const img of art?.querySelectorAll('img') ?? []) {
				layers += 1;
				const opacity = Number(getComputedStyle(img).opacity);
				if (img.classList.contains('front')) front = opacity;
				if (img.complete && img.naturalWidth > 0) hidden *= 1 - opacity;
			}
			w.__frames.push({
				t: Math.round(performance.now() - start),
				title: document.querySelector(selectors.title)?.textContent?.trim() ?? '',
				subtitle: document.querySelector(selectors.subtitle)?.textContent?.trim() ?? '',
				time: document.querySelector('.player .time')?.textContent?.trim() ?? '',
				coverage: 1 - hidden,
				front,
				layers,
				box: [
					rect(art),
					rect(document.querySelector(selectors.title)),
					rect(document.querySelector(selectors.subtitle))
				].join('|')
			});
			requestAnimationFrame(tick);
		};
		requestAnimationFrame(tick);
	}, SELECTORS[surface]);
}

async function stopSampler(page: Page): Promise<Sample> {
	return page.evaluate(() => {
		const w = window as unknown as { __frames: Frame[]; __shifts: number; __run: boolean };
		w.__run = false;
		return { frames: w.__frames, shifts: w.__shifts };
	});
}

function watchRequests(page: Page): { art: string[]; api: string[] } {
	const seen = { art: [] as string[], api: [] as string[] };
	page.on('request', (request) => {
		const url = new URL(request.url());
		if (url.pathname.startsWith('/api/v1/art/')) {
			seen.art.push(`${url.pathname}${url.search}`);
		} else if (url.pathname.startsWith('/api/v1/')) {
			seen.api.push(url.pathname);
		}
	});
	return seen;
}

async function delayArt(page: Page, delay = ART_DELAY_MS): Promise<void> {
	await page.route('**/api/v1/art/**', async (route) => {
		await new Promise((resolve) => setTimeout(resolve, delay));
		await route.continue();
	});
}

function expectNeverEmpty(sample: Sample): void {
	expect(sample.frames.length).toBeGreaterThan(10);
	for (const frame of sample.frames) {
		expect(frame.title, `title at ${frame.t} ms`).not.toBe('');
		expect(frame.subtitle, `subtitle at ${frame.t} ms`).not.toBe('');
		// The new song's length shows with its title, never a zero placeholder.
		expect(frame.time, `time at ${frame.t} ms`).not.toMatch(/\/ 0:00$/);
		// A decoded cover is painted on every frame: the old one holds until
		// the new one is ready, then they crossfade.
		expect(frame.coverage, `cover at ${frame.t} ms`).toBeGreaterThan(0.99);
	}
	expect(new Set(sample.frames.map((frame) => frame.box.split('|')[0])).size).toBe(1);
	expect(sample.shifts).toBeLessThanOrEqual(0.001);
}

// The player preloads the exact `/api/v1/art/{id}?w=320` cover; shelf and
// hero artwork carry a `&v=` tag and cache under a different key, so only
// this entry proves the preload finished. Polling for a request to start (or
// a fixed wait after one) races the warm-up timer under load.
async function waitForPreloadedCover(page: Page, albumId: string): Promise<void> {
	const suffix = `|/api/v1/art/${albumId}?w=320`;
	await expect
		.poll(
			() =>
				page.evaluate(async (keySuffix) => {
					try {
						const keys = await new Promise<IDBValidKey[]>((resolve, reject) => {
							const open = indexedDB.open('music-cache');
							open.onerror = () => reject(open.error);
							open.onsuccess = () => {
								const db = open.result;
								const request = db.transaction('art').objectStore('art').getAllKeys();
								request.onsuccess = () => {
									db.close();
									resolve(request.result);
								};
								request.onerror = () => {
									db.close();
									reject(request.error);
								};
							};
						});
						return keys.some((key) => typeof key === 'string' && key.endsWith(keySuffix));
					} catch {
						return false;
					}
				}, suffix),
			{ timeout: 15_000 }
		)
		.toBe(true);
}

async function clearArtStore(page: Page): Promise<void> {
	await page.evaluate(
		() =>
			new Promise<void>((resolve, reject) => {
				const open = indexedDB.open('music-cache');
				open.onerror = () => reject(open.error);
				open.onsuccess = () => {
					const db = open.result;
					const tx = db.transaction('art', 'readwrite');
					tx.objectStore('art').clear();
					tx.oncomplete = () => {
						db.close();
						resolve();
					};
					tx.onerror = () => reject(tx.error);
				};
			})
	);
}

test.describe('desktop bar track switching', () => {
	test.use({ viewport: { width: 1440, height: 900 } });

	test('a preloaded next cover swaps without a request or an empty frame', async ({ page }) => {
		await delayArt(page);
		const seen = watchRequests(page);
		await startMixedQueue(page);
		await resumePlayback(page);
		// The cover of the next queue entry is fetched and cached while this
		// one plays; only then is the switch a pure swap.
		await waitForPreloadedCover(page, 'alb-3');
		await expect(playerBar(page).locator('.art img.loaded')).toHaveCount(1);
		seen.art.length = 0;
		seen.api.length = 0;
		await installSampler(page, 'bar');

		await playerBar(page).getByRole('button', { name: 'Next', exact: true }).click();
		await expect(playerBar(page).locator('.title')).toHaveText('Lantern Hours');
		await page.waitForTimeout(ART_DELAY_MS + 400);
		const sample = await stopSampler(page);

		expectNeverEmpty(sample);
		// Nothing new was needed for this song; only the following entry's
		// cover is warmed, and no catalog or metadata request was made.
		expect(seen.art.filter((url) => url.includes('/alb-3'))).toEqual([]);
		expect(seen.art.length).toBeLessThanOrEqual(1);
		expect(catalogReads(seen.api)).toEqual([]);
		// The swap happened (a crossfade ran) and settled on one cover.
		const fades = sample.frames.filter((frame) => frame.front !== null && frame.front < 1);
		expect(fades.length).toBeGreaterThan(0);
		await expect(playerBar(page).locator('.art img.loaded')).toHaveCount(1);
		await expect(playerBar(page).locator('.art img')).toHaveCount(1);
	});

	test('an uncached cover keeps the old one until the new one is ready', async ({ page }) => {
		await delayArt(page);
		const seen = watchRequests(page);
		await startMixedQueue(page);
		await page.goto('/');
		await expect(playerBar(page).locator('.title')).toHaveText('Glass Meridian');
		await expect(playerBar(page).locator('.art img.loaded')).toHaveCSS('opacity', '1');
		await clearArtStore(page);
		seen.art.length = 0;
		seen.api.length = 0;
		await installSampler(page, 'bar');

		await playerBar(page).getByRole('button', { name: 'Next', exact: true }).click();
		await expect(playerBar(page).locator('.title')).toHaveText('Lantern Hours');
		await expect(playerBar(page).locator('.subtitle')).toContainText('Lantern Hours');
		await page.waitForTimeout(ART_DELAY_MS + 600);
		const sample = await stopSampler(page);

		expectNeverEmpty(sample);
		// The new title showed immediately while the old cover waited.
		const first = sample.frames.find((frame) => frame.title === 'Lantern Hours');
		expect(first?.layers).toBe(1);
		expect(seen.art.filter((url) => url.startsWith('/api/v1/art/alb-3?w=320'))).toHaveLength(1);
		expect(catalogReads(seen.api)).toEqual([]);
		await expect(playerBar(page).locator('.art img')).toHaveCount(1);
		await expect(playerBar(page).locator('.art img.loaded')).toHaveCount(1);
		await expect(playerBar(page).locator('.art img.loaded')).toHaveCSS('opacity', '1');
	});

	test('a song whose cover is missing drops the old cover instead of keeping it', async ({
		page
	}) => {
		await page.route('**/api/v1/art/alb-3*', (route) =>
			route.fulfill({ status: 404, contentType: 'application/json', body: '{}' })
		);
		await startMixedQueue(page);
		await resumePlayback(page);
		await expect(playerBar(page).locator('.art img.loaded')).toHaveCount(1);
		await playerBar(page).getByRole('button', { name: 'Next', exact: true }).click();
		await expect(playerBar(page).locator('.title')).toHaveText('Lantern Hours');
		// The old song's cover fades out to the placeholder; it never stands in.
		await expect(playerBar(page).locator('.art img')).toHaveCount(0);
		await expect(playerBar(page).locator('.art .artwork')).not.toHaveClass(/has-art/);
		// The next song's cover comes back normally.
		await playerBar(page).getByRole('button', { name: 'Next', exact: true }).click();
		await expect(playerBar(page).locator('.title')).toHaveText('Tidal Notions');
		await expect(playerBar(page).locator('.art img.loaded')).toHaveCount(1);
	});

	test('the crossfade is instant with reduced motion', async ({ page }) => {
		await page.emulateMedia({ reducedMotion: 'reduce' });
		await delayArt(page, 200);
		await startMixedQueue(page);
		await resumePlayback(page);
		await waitForPreloadedCover(page, 'alb-3');
		await installSampler(page, 'bar');

		await playerBar(page).getByRole('button', { name: 'Next', exact: true }).click();
		await expect(playerBar(page).locator('.title')).toHaveText('Lantern Hours');
		await page.waitForTimeout(600);
		const sample = await stopSampler(page);

		expectNeverEmpty(sample);
		for (const frame of sample.frames) {
			expect(frame.front === null || frame.front === 0 || frame.front === 1).toBe(true);
		}
	});

	test('skipping within an album keeps the cover and asks for nothing', async ({ page }) => {
		await delayArt(page);
		const seen = watchRequests(page);
		await signIn(page);
		await page.goto('/album/alb-1');
		await page.locator('.album-hero .button--primary', { hasText: 'Play' }).click();
		await expect(playerBar(page).locator('.title')).toHaveText('Glass Meridian');
		await expect(playerBar(page).locator('.art img.loaded')).toHaveCSS('opacity', '1');
		await page.waitForTimeout(ART_DELAY_MS + 200);
		seen.art.length = 0;
		seen.api.length = 0;
		await installSampler(page, 'bar');

		await playerBar(page).getByRole('button', { name: 'Next', exact: true }).click();
		await expect(playerBar(page).locator('.title')).toHaveText('Paper Orbit');
		await page.waitForTimeout(400);
		const sample = await stopSampler(page);

		expectNeverEmpty(sample);
		// Same album: the same cover node is never touched.
		expect(sample.frames.every((frame) => frame.front === null || frame.front === 1)).toBe(true);
		expect(sample.frames.every((frame) => frame.layers === 1)).toBe(true);
		expect(seen.art.filter((url) => url.includes('/alb-1'))).toEqual([]);
		expect(catalogReads(seen.api)).toEqual([]);
	});
});

test.describe('Now Playing track switching', () => {
	test.use({ viewport: { width: 1440, height: 900 } });

	test('the large cover crossfades and the title lines stay put', async ({ page }) => {
		await delayArt(page);
		const seen = watchRequests(page);
		await startMixedQueue(page);
		await resumePlayback(page);
		await waitForPreloadedCover(page, 'alb-3');
		await page.goto('/now-playing');
		await expect(page.locator('.now .stage-title')).toHaveText('Glass Meridian');
		await expect(page.locator('.now .art-stage .art img.loaded')).toHaveCSS('opacity', '1');
		await page.waitForTimeout(ART_DELAY_MS + 300);
		seen.api.length = 0;
		await installSampler(page, 'now');

		await playerBar(page).getByRole('button', { name: 'Next', exact: true }).click();
		await expect(page.locator('.now .stage-title')).toHaveText('Lantern Hours');
		await page.waitForTimeout(ART_DELAY_MS + 500);
		const sample = await stopSampler(page);

		expectNeverEmpty(sample);
		expect(catalogReads(seen.api)).toEqual([]);
		await expect(page.locator('.now .art-stage .art img')).toHaveCount(1);
	});

	test('a long title is one ellipsised line and does not move the cover or the credits', async ({
		page
	}) => {
		await signIn(page);
		await page.goto('/album/alb-3');
		await page.locator('.album-hero .button--primary', { hasText: 'Play' }).click();
		await expect(playerBar(page).locator('.title')).toHaveText('Lantern Hours');
		await page.goto('/now-playing');
		const geometry = () =>
			page.evaluate(() => {
				const rect = (selector: string) => {
					const box = document.querySelector(selector)!.getBoundingClientRect();
					return [box.x, box.y, box.width, box.height].map((value) => Math.round(value * 100) / 100);
				};
				return {
					art: rect('.now .art-stage .art'),
					details: rect('.now .stage-details-frame'),
					title: rect('.now .stage-title')
				};
			});
		await expect(page.locator('.now .stage-title')).toHaveText('Lantern Hours');
		const short = await geometry();
		const next = playerBar(page).getByRole('button', { name: 'Next', exact: true });
		await next.click();
		await expect(page.locator('.now .stage-title')).toHaveText('Cinder Path');
		await next.click();
		const title = page.locator('.now .stage-title');
		await expect(title).toContainText('Paper Lanterns Across');
		await expect(title).toHaveAttribute('title', /Long Blue Corridor/);
		const long = await geometry();
		expect(long).toEqual(short);
		// The long title is clamped to its one line, not wrapped to a second.
		expect(await title.evaluate((element) => element.scrollHeight > element.clientHeight)).toBe(true);
	});
});
