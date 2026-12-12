import { expect, test, type Page } from '@playwright/test';
import { mkdirSync } from 'node:fs';
import { e2ePassword, e2eUsername } from './e2e-env.ts';

// The installed-PWA launch: OS launch image (tile + wordmark on the palette
// canvas) handing off to an identical boot splash, which holds until auth +
// Home + first art are ready (350ms minimum, 4s cap), then crossfades out.
// A browser tab keeps the light boot shell and never gets the splash.

const SHOTS = '/var/tmp/opencode/splash-shots';

declare global {
	interface Window {
		__splash?: {
			texts: { t: number; text: string }[];
			cls: number;
			csp: number;
			splashAttr: boolean;
			seen: boolean;
			leaveAt: number | null;
			goneAt: number | null;
			first: { bg: string; startupCount: number } | null;
		};
	}
}

async function signIn(page: Page): Promise<void> {
	await page.goto('/setup');
	await page.getByLabel('Username').fill(e2eUsername);
	await page.getByLabel('Password').fill(e2ePassword);
	await page.getByRole('button', { name: 'Sign in', exact: true }).click();
	await page.waitForURL('/');
	await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
}

async function standalone(page: Page): Promise<void> {
	await page.addInitScript(() => {
		try {
			Object.defineProperty(navigator, 'standalone', {
				value: true,
				configurable: true
			});
		} catch {
			// The display-mode media fallback in the boot script still applies.
		}
		const w = window as Window;
		w.__splash = {
			texts: [],
			cls: 0,
			csp: 0,
			splashAttr: false,
			seen: false,
			leaveAt: null,
			goneAt: null,
			first: null
		};
		new PerformanceObserver((list) => {
			for (const entry of list.getEntries() as unknown as {
				hadRecentInput: boolean;
				value: number;
			}[]) {
				if (!entry.hadRecentInput) w.__splash!.cls += entry.value;
			}
		}).observe({ type: 'layout-shift', buffered: true });
		document.addEventListener('securitypolicyviolation', () => {
			w.__splash!.csp += 1;
		});
		const check = () => {
			const s = w.__splash!;
			if (document.documentElement.hasAttribute('data-music-splash')) s.splashAttr = true;
			const boot = document.getElementById('music-boot');
			if (boot && !s.seen) {
				s.seen = true;
				s.first = {
					bg: getComputedStyle(document.documentElement).getPropertyValue('--boot-bg').trim(),
					// There is no OS launch image any more: the page carries none.
					startupCount: document.querySelectorAll('link[rel="apple-touch-startup-image"]').length
				};
			}
			const status = document.getElementById('music-boot-status');
			if (status?.textContent) {
				const last = s.texts[s.texts.length - 1];
				if (!last || last.text !== status.textContent) {
					s.texts.push({ t: performance.now(), text: status.textContent });
				}
			}
			if (boot?.classList.contains('music-boot--leaving') && s.leaveAt === null) {
				s.leaveAt = performance.now();
			}
			if (!boot && s.seen && s.goneAt === null) s.goneAt = performance.now();
		};
		new MutationObserver(check).observe(document, {
			subtree: true,
			childList: true,
			attributes: true,
			characterData: true
		});
		// Belt and braces: an observer registered before the parser creates
		// the real <html> can miss the boot attributes.
		setInterval(check, 50);
		check();
	});
	try {
		const session = await page.context().newCDPSession(page);
		await session.send('Emulation.setEmulatedMedia', {
			features: [{ name: 'display-mode', value: 'standalone' }]
		});
	} catch {
		// navigator.standalone above is the reliable signal in emulation.
	}
}

async function shot(page: Page, name: string): Promise<void> {
	try {
		mkdirSync(SHOTS, { recursive: true });
		await page.screenshot({ path: `${SHOTS}/${name}` });
	} catch {
		// Screenshots are evidence, not the assertion.
	}
}

function projectionBuilding() {
	return {
		status: 503,
		headers: { 'Content-Type': 'application/json', 'Retry-After': '0' },
		body: JSON.stringify({
			error: { code: 'projection_building', message: 'Preparing your music…', retryable: true }
		})
	};
}

test('standalone cold start: splash composition, minimum display, crossfade, CLS 0', async ({
	page
}) => {
	test.setTimeout(60_000);
	await page.setViewportSize({ width: 390, height: 844 });
	await signIn(page);
	await standalone(page);
	await page.route('**/api/v1/home*', async (route) => {
		await new Promise((resolve) => setTimeout(resolve, 1200));
		await route.continue();
	});

	await page.goto('/', { waitUntil: 'commit' });
	await expect.poll(() => page.evaluate(() => window.__splash?.splashAttr ?? false)).toBe(true);
	await expect(page.locator('#music-boot')).toBeVisible();
	const mark = await page.locator('.music-boot__mark').boundingBox();
	// 24% of the 390px short edge = 93.6px (capped at 144px on wide screens).
	expect(mark?.width).toBeGreaterThan(88);
	expect(mark?.width).toBeLessThan(100);
	await expect
		.poll(() =>
			page.evaluate(() => document.getElementById('music-boot')?.dataset.loading ?? '')
		)
		.toBe('true');
	await shot(page, 'boot-splash-390-loading.png');
	await expect(page.locator('#music-boot')).toHaveCount(0, { timeout: 15_000 });
	await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();

	const seen = await page.evaluate(() => window.__splash);
	expect(seen?.goneAt).not.toBeNull();
	expect(seen!.goneAt!).toBeGreaterThanOrEqual(300);
	expect(seen?.leaveAt).not.toBeNull();
	expect(seen!.goneAt! - seen!.leaveAt!).toBeGreaterThanOrEqual(140);
	expect(seen?.cls).toBe(0);
	expect(seen?.csp).toBe(0);
});

test('standalone: the 4s cap is soft — the splash holds until Home is ready', async ({ page }) => {
	test.setTimeout(60_000);
	await page.setViewportSize({ width: 430, height: 932 });
	await signIn(page);
	await standalone(page);
	await page.route('**/api/v1/home*', async (route) => {
		await new Promise((resolve) => setTimeout(resolve, 6000));
		await route.continue();
	});

	await page.goto('/', { waitUntil: 'commit' });
	await expect(page.locator('#music-boot')).toBeVisible();
	// Past the old 4s cap the splash is still up and nothing blank shows.
	await page.waitForTimeout(4600);
	await expect(page.locator('#music-boot')).toBeVisible();
	await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toHaveCount(0);
	const held = await page.evaluate(() => window.__splash);
	expect(held?.leaveAt).toBeNull();

	await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible({
		timeout: 20_000
	});
	await expect(page.locator('#music-boot')).toHaveCount(0);
	const seen = await page.evaluate(() => window.__splash);
	expect(seen?.goneAt).not.toBeNull();
	expect(seen!.goneAt!).toBeGreaterThan(5000);
});

test('standalone: projection building holds the splash with its status, no separate panel', async ({
	page
}) => {
	test.setTimeout(90_000);
	await page.setViewportSize({ width: 390, height: 844 });
	await signIn(page);
	await standalone(page);
	let homeCalls = 0;
	await page.route('**/api/v1/home*', async (route) => {
		homeCalls += 1;
		if (homeCalls <= 3) {
			await route.fulfill(projectionBuilding());
			return;
		}
		await route.continue();
	});

	await page.goto('/', { waitUntil: 'commit' });
	await expect
		.poll(
			() =>
				page.evaluate(() =>
					(window.__splash?.texts ?? []).some((t) => t.text === 'Preparing your music…')
				),
			{ timeout: 20_000 }
		)
		.toBe(true);
	// The splash carries the phase; the layout pill stays hidden beneath it.
	expect(await page.locator('.preparing-status').isVisible().catch(() => false)).toBe(false);
	await shot(page, 'boot-splash-preparing-390.png');
	await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible({
		timeout: 30_000
	});
	await expect(page.locator('#music-boot')).toHaveCount(0);
});

test('standalone: offline with a snapshot says so under the wordmark', async ({ page }) => {
	test.setTimeout(60_000);
	await page.setViewportSize({ width: 390, height: 844 });
	await signIn(page);
	await page.waitForTimeout(500);
	await standalone(page);
	await page.addInitScript(() => {
		Object.defineProperty(navigator, 'onLine', { value: false, configurable: true });
	});
	await page.route('**/api/v1/**', (route) => route.abort());

	await page.goto('/', { waitUntil: 'commit' });
	await expect
		.poll(
			() =>
				page.evaluate(() =>
					(window.__splash?.texts ?? []).some(
						(t) => t.text === 'Offline — showing saved music'
					)
				),
			{ timeout: 15_000 }
		)
		.toBe(true);
	await expect(page.locator('#music-boot')).toHaveCount(0, { timeout: 15_000 });
});

test('standalone reduced motion: static breathing/progress, instant reveal', async ({ page }) => {
	test.setTimeout(60_000);
	await page.setViewportSize({ width: 768, height: 1024 });
	await page.emulateMedia({ reducedMotion: 'reduce' });
	await signIn(page);
	await standalone(page);
	await page.route('**/api/v1/home*', async (route) => {
		await new Promise((resolve) => setTimeout(resolve, 1500));
		await route.continue();
	});

	await page.goto('/', { waitUntil: 'commit' });
	await expect
		.poll(() =>
			page.evaluate(() => document.getElementById('music-boot')?.dataset.loading ?? '')
		)
		.toBe('true');
	expect(
		await page.locator('.music-boot__mark').evaluate((el) => getComputedStyle(el).animationName)
	).toBe('none');
	expect(
		await page
			.locator('.music-boot__progress > span')
			.evaluate((el) => getComputedStyle(el).animationName)
	).toBe('none');
	// Instant reveal under reduced motion: no fade transition at all
	// (Chromium serialises a zero duration as a tiny epsilon).
	const duration = await page
		.locator('#music-boot')
		.evaluate((el) => getComputedStyle(el).transitionDuration);
	expect(Number.parseFloat(duration)).toBeLessThan(0.001);
	await shot(page, 'boot-splash-768-reduced.png');
	await expect(page.locator('#music-boot')).toHaveCount(0, { timeout: 15_000 });
	const seen = await page.evaluate(() => window.__splash);
	if (seen?.leaveAt !== null && seen?.goneAt !== null) {
		// Recorder resolution is ~50-125ms here; the transition-duration
		// assertion above is the deterministic instant-reveal check.
		expect(seen!.goneAt! - seen!.leaveAt!).toBeLessThanOrEqual(250);
	}
});

test('a browser tab shows the same single splash as the installed app', async ({ page }) => {
	await page.setViewportSize({ width: 390, height: 844 });
	await page.route('**/api/v1/auth/state*', async (route) => {
		await new Promise((resolve) => setTimeout(resolve, 1200));
		await route.continue();
	});
	await page.goto('/', { waitUntil: 'commit' });
	await expect(page.locator('#music-boot')).toBeVisible();
	expect(await page.evaluate(() => document.documentElement.hasAttribute('data-music-splash'))).toBe(
		true
	);
	// The tile is 24% of the short edge: 93.6px on a 390px screen.
	const mark = await page.locator('.music-boot__mark').boundingBox();
	expect(mark?.width).toBeGreaterThan(92);
	expect(mark?.width).toBeLessThan(95);
	await expect(page.locator('#music-boot')).toHaveCount(0, { timeout: 15_000 });
});

test('first paint follows the cached palette and ships no OS launch image', async ({
	page
}) => {
	await page.setViewportSize({ width: 390, height: 844 });
	await standalone(page);
	await page.addInitScript(() => {
		localStorage.setItem(
			'music.account.v1',
			JSON.stringify({ authenticated: true, accountKey: 'acct-boot' })
		);
		localStorage.setItem(
			'music.appearance.acct-boot',
			JSON.stringify({
				palettes: { day: 'ocean', night: 'lilac' },
				mode: 'light',
				modeSet: true
			})
		);
	});
	await page.route('**/api/v1/home*', async (route) => {
		await new Promise((resolve) => setTimeout(resolve, 900));
		await route.continue();
	});
	await page.goto('/setup', { waitUntil: 'commit' });
	await expect.poll(() => page.evaluate(() => window.__splash?.first)).not.toBeNull();
	const first = await page.evaluate(() => window.__splash!.first);
	// Ocean day canvas #edf4f7, before any hydration could swap the links.
	expect(first?.bg.toLowerCase()).toBe('#edf4f7');
	// One splash only: nothing for the OS to show before the page does.
	expect(first?.startupCount).toBe(0);
	await shot(page, 'boot-splash-ocean-day-390.png');
	await page.waitForTimeout(1500);
});

test('standalone adds no API requests compared with a browser tab load', async ({ page }) => {
	test.setTimeout(90_000);
	await page.setViewportSize({ width: 390, height: 844 });
	await signIn(page);

	const collect = async (label: string): Promise<string[]> => {
		const paths: string[] = [];
		const onRequest = (request: import('@playwright/test').Request) => {
			const url = new URL(request.url());
			if (url.pathname.startsWith('/api/v1/')) paths.push(url.pathname);
		};
		page.on('request', onRequest);
		await page.reload({ waitUntil: 'commit' });
		await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible({
			timeout: 30_000
		});
		await page.waitForTimeout(800);
		page.off('request', onRequest);
		void label;
		return [...new Set(paths)].sort();
	};

	// Warm the art/catalog caches first: a cold load fetches art over the
	// network, a warm one reads IndexedDB — that difference is cache
	// warmth, not the splash.
	await page.reload({ waitUntil: 'commit' });
	await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible({
		timeout: 30_000
	});
	await page.waitForTimeout(800);
	const browserTab = await collect('browser');
	await standalone(page);
	const installed = await collect('standalone');
	expect(installed).toEqual(browserTab);
});

interface FlipSample {
	t: number;
	leaving: boolean;
	bootMarkHidden: boolean;
	boot: { cx: number; cy: number; w: number; x: number; y: number; h: number } | null;
	setup: { cx: number; cy: number; w: number; x: number; y: number; h: number } | null;
	setupTransform: string;
}

declare global {
	interface Window {
		__flip?: FlipSample[];
	}
}

test('signed-out splash FLIPs one mark into the sign-in logo (never two logos)', async ({
	page
}) => {
	test.setTimeout(60_000);
	await page.setViewportSize({ width: 390, height: 844 });
	await standalone(page);
	await page.addInitScript(() => {
		const w = window as Window;
		w.__flip = [];
		const centre = (el: Element | null) => {
			if (!el) return null;
			const r = el.getBoundingClientRect();
			return {
				cx: r.left + r.width / 2,
				cy: r.top + r.height / 2,
				w: r.width,
				x: r.left,
				y: r.top,
				h: r.height
			};
		};
		const loop = () => {
			const boot = document.getElementById('music-boot');
			const mark = boot?.querySelector('.music-boot__mark') ?? null;
			const setup = document.querySelector('[data-signin-mark]');
			w.__flip!.push({
				t: performance.now(),
				leaving: boot?.classList.contains('music-boot--leaving') ?? false,
				bootMarkHidden: mark
					? getComputedStyle(mark as HTMLElement).visibility === 'hidden'
					: false,
				boot: centre(mark),
				setup: centre(setup),
				setupTransform: setup
					? getComputedStyle(setup as HTMLElement).transform
					: ''
			});
			if (w.__flip!.length < 400) requestAnimationFrame(loop);
		};
		requestAnimationFrame(loop);
	});

	await page.goto('/', { waitUntil: 'commit' });
	await expect(page.getByRole('heading', { name: 'Sign in with Jellyfin' })).toBeVisible();
	await expect(page.locator('#music-boot')).toHaveCount(0, { timeout: 15_000 });
	await page.waitForTimeout(400);

	const samples = await page.evaluate(() => window.__flip ?? []);
	const leaving = samples.filter((s) => s.leaving && s.boot && s.setup);
	expect(leaving.length, 'FLIP samples during the handoff').toBeGreaterThan(2);
	const first = leaving[0];
	const centreGap = (s: FlipSample) =>
		Math.hypot(s.setup!.cx - s.boot!.cx, s.setup!.cy - s.boot!.cy);
	// The first leaving frame paints the page mark exactly on the splash tile
	// (same rect, not just the same centre)…
	expect(centreGap(first)).toBeLessThanOrEqual(2);
	expect(Math.abs(first.setup!.x - first.boot!.x)).toBeLessThanOrEqual(2);
	expect(Math.abs(first.setup!.y - first.boot!.y)).toBeLessThanOrEqual(2);
	expect(Math.abs(first.setup!.w - first.boot!.w)).toBeLessThanOrEqual(2);
	// …and from then on the splash tile is hidden: only one logo ever shows.
	for (const s of leaving) {
		expect(s.bootMarkHidden || centreGap(s) <= 2).toBe(true);
	}
	// The mark glides from the centred splash tile to its left-aligned
	// anchor (~280ms): a real horizontal component (leftwards) plus the
	// vertical settle, then it lands still. Measured, not assumed.
	const last = leaving[leaving.length - 1];
	const travelX = first.boot!.cx - last.setup!.cx;
	const travelY = last.setup!.cy - first.boot!.cy;
	const travel = Math.hypot(travelX, travelY);
	expect(travelX, 'glide travels left to the anchor').toBeGreaterThan(60);
	expect(Math.abs(travelY)).toBeGreaterThan(20);
	expect(travel).toBeGreaterThan(80);
	expect(travel).toBeLessThan(340);
	const settled = samples.find(
		(s) => s.t > first.t && s.setupTransform === 'none' && s.boot === null
	);
	expect(settled).toBeTruthy();
	expect(settled!.t - first.t).toBeLessThan(700);
	// The settled mark sits on the left-aligned anchor: its left edge is the
	// heading's left edge, at the settled 56px size.
	const settledMark = await page.locator('[data-signin-mark]').boundingBox();
	const settledTitle = await page
		.getByRole('heading', { name: 'Sign in with Jellyfin' })
		.boundingBox();
	expect(settledMark).not.toBeNull();
	expect(settledTitle).not.toBeNull();
	expect(Math.abs(settledMark!.x - settledTitle!.x)).toBeLessThanOrEqual(0.5);
	expect(Math.abs(settledMark!.width - 56)).toBeLessThanOrEqual(1);
	const cls = await page.evaluate(() => window.__splash?.cls ?? -1);
	expect(cls).toBe(0);
});

test('a server palette arriving after first paint updates the boot tokens on the splash', async ({
	page
}) => {
	test.setTimeout(90_000);
	await page.setViewportSize({ width: 390, height: 844 });
	await signIn(page);
	const accountKey = await page.evaluate(() => {
		const raw = localStorage.getItem('music.account.v1');
		return raw ? (JSON.parse(raw).accountKey as string) : '';
	});
	expect(accountKey).toBeTruthy();
	await standalone(page);
	await page.addInitScript((key: string) => {
		localStorage.setItem(
			'music.appearance.' + key,
			JSON.stringify({
				palettes: { day: 'ocean', night: 'lilac' },
				mode: 'light',
				modeSet: true
			})
		);
	}, accountKey);
	await page.route('**/api/v1/preferences/appearance*', async (route) => {
		if (route.request().method() === 'GET') {
			await route.fulfill({
				status: 200,
				contentType: 'application/json',
				body: JSON.stringify({ day: 'classic', night: 'classic', mode: 'light', modeSet: true })
			});
			return;
		}
		await route.continue();
	});
	// Auth lags so the splash is still holding (through its fade) when the
	// appearance refresh lands right after it. A per-frame recorder catches
	// the synced state while #music-boot is still mounted.
	await page.route('**/api/v1/auth/state*', async (route) => {
		await new Promise((resolve) => setTimeout(resolve, 1200));
		await route.continue();
	});
	await page.addInitScript(() => {
		const w = window as unknown as {
			__bootSync?: Array<{ boot: boolean; bootBg: string; bg: string; accent: string; bootAccent: string }>;
		};
		w.__bootSync = [];
		const loop = () => {
			const root = document.documentElement;
			const style = getComputedStyle(root);
			w.__bootSync!.push({
				boot: document.getElementById('music-boot') !== null,
				bootBg: root.style.getPropertyValue('--boot-bg').trim().toLowerCase(),
				bg: style.getPropertyValue('--bg').trim().toLowerCase(),
				bootAccent: root.style.getPropertyValue('--boot-accent').trim().toLowerCase(),
				accent: style.getPropertyValue('--accent').trim().toLowerCase()
			});
			if (w.__bootSync!.length < 600) requestAnimationFrame(loop);
		};
		requestAnimationFrame(loop);
	});

	await page.goto('/', { waitUntil: 'commit' });
	await expect(page.locator('#music-boot')).toBeVisible();
	await expect(page.locator('#music-boot')).toHaveCount(0, { timeout: 20_000 });

	const samples = await page.evaluate(
		() =>
			(window as unknown as {
				__bootSync?: Array<{ boot: boolean; bootBg: string; bg: string; accent: string; bootAccent: string }>;
			}).__bootSync ?? []
	);
	expect(samples.length).toBeGreaterThan(0);
	const firstBoot = samples.find((s) => s.boot && s.bootBg !== '');
	expect(firstBoot).toBeTruthy();
	// While mounted, the boot tokens track the live app tokens — including
	// after the server palette lands (bootBg moves off the cached colour
	// together with --bg, never ghosting between the two).
	const syncedOnSplash = samples.some(
		(s) =>
			s.boot &&
			s.bootBg === s.bg &&
			s.bootAccent === s.accent &&
			s.bootBg !== firstBoot!.bootBg
	);
	expect(
		syncedOnSplash,
		`bootBg samples: ${[...new Set(samples.filter((s) => s.boot).map((s) => s.bootBg))].join(', ')}`
	).toBe(true);
});
