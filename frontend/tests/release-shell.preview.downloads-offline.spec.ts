import { expect, test, type Page } from '@playwright/test';
import { e2ePassword, e2eUsername } from './e2e-env.ts';
import { watchCsp, type CspWatch } from './csp-shell.ts';

declare global {
	interface Window {
		__musicBootRemoval: { targetReady: boolean; at: number } | null;
		__rafCount: number;
		__cls: Array<{ value: number; time: number }>;
	}
}

// This filename deliberately ends with downloads-offline.spec.ts so it runs only
// through playwright.preview.config.ts (the dev config ignores that pattern).
// It verifies the release-only static boot and service worker precache.

async function signIn(page: Page): Promise<void> {
	await page.goto('/setup');
	const button = page.getByRole('button', { name: 'Sign in' });
	await button.waitFor({ state: 'visible' });
	await page.getByLabel('Username').fill(e2eUsername);
	await page.getByLabel('Password').fill(e2ePassword);
	await button.click();
	await page.waitForURL('/');
	await page.getByRole('heading', { level: 2, name: 'Recently added' }).waitFor({
		timeout: 20_000
	});
}

async function installBootObserver(page: Page): Promise<void> {
	await page.addInitScript(() => {
		window.__musicBootRemoval = null;
		new MutationObserver((records) => {
			const bootRemoved = records.some((record) =>
				Array.from(record.removedNodes).some(
					(node) => node instanceof HTMLElement && node.id === 'music-boot'
				)
			);
			if (!bootRemoved || window.__musicBootRemoval) return;
			window.__musicBootRemoval = {
				targetReady: Boolean(document.querySelector('.app-nav, .setup')),
				at: performance.now()
			};
		}).observe(document, { childList: true, subtree: true });
	});
}

test.describe('release shell', () => {
	// Against the Go service (MUSIC_E2E_ORIGIN) the page policy is the real one,
	// including for the shell the service worker serves offline. No test here may
	// trip it. (csp-party-guest.preview.spec.ts enforces the same policy on the
	// fixture preview build, where the server sends none.)
	let csp: CspWatch;
	test.beforeEach(async ({ page }) => {
		csp = await watchCsp(page);
	});
	test.afterEach(async () => {
		expect(await csp.violations(), 'content security policy violations').toEqual([]);
	});

	test('serves an instant accessible boot before the signed-out layout', async ({ page }) => {
		await page.setViewportSize({ width: 320, height: 568 });
		await installBootObserver(page);
		await page.route('**/api/v1/auth/state', async (route) => {
			await new Promise((resolve) => setTimeout(resolve, 1200));
			await route.continue();
		});

		await page.goto('/', { waitUntil: 'domcontentloaded' });

		const boot = page.locator('#music-boot');
		await expect(boot).toBeVisible({ timeout: 2_000 });
		await expect(boot).toHaveAttribute('role', 'status');
		await expect(boot).toContainText('Opening your music');
		await expect(boot.locator('input, form, nav, .player')).toHaveCount(0);
		await expect(page.locator('#svelte-root')).toHaveAttribute('inert', '');
		await expect(page.locator('#svelte-root')).toHaveCSS('visibility', 'hidden');
		expect(
			await page.evaluate(() => document.documentElement.scrollWidth)
		).toBeLessThanOrEqual(320);

		await expect(page.getByRole('heading', { name: 'Sign in with Jellyfin' })).toBeVisible({
			timeout: 10_000
		});
		await expect(boot).toHaveCount(0);
		await expect(page.locator('#svelte-root')).not.toHaveAttribute('inert', '');
		await expect(page.locator('#svelte-root')).toHaveCSS('visibility', 'visible');
		await expect
			.poll(() => page.evaluate(() => document.activeElement?.tagName))
			.toBe('H1');
		expect(await page.evaluate(() => window.__musicBootRemoval?.targetReady)).toBe(true);
	});

	test('reveals the signed-in shell once, with no duplicate player or login UI', async ({
		page
	}) => {
		await page.setViewportSize({ width: 1440, height: 900 });
		await signIn(page);
		await installBootObserver(page);
		await page.route('**/api/v1/auth/state', async (route) => {
			await new Promise((resolve) => setTimeout(resolve, 1200));
			await route.continue();
		});

		await page.goto('/', { waitUntil: 'domcontentloaded' });

		const boot = page.locator('#music-boot');
		await expect(boot).toBeVisible({ timeout: 2_000 });
		await expect(boot.locator('input, form, nav, .player')).toHaveCount(0);
		await expect(page.locator('#svelte-root')).toHaveCSS('visibility', 'hidden');
		const box = await boot.boundingBox();
		expect(box?.width).toBeGreaterThanOrEqual(1439);
		expect(box?.height).toBeGreaterThanOrEqual(899);

		await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible({
			timeout: 10_000
		});
		await expect(boot).toHaveCount(0);
		await expect(page.locator('.player')).toHaveCount(1);
		await expect(page.locator('nav.app-nav')).toHaveCount(1);
		await expect(page.locator('#svelte-root')).not.toHaveAttribute('inert', '');
		await expect(page.locator('#svelte-root')).toHaveCSS('visibility', 'visible');
		await expect
			.poll(() => page.evaluate(() => document.activeElement?.tagName))
			.toBe('H1');
		expect(await page.evaluate(() => window.__musicBootRemoval?.targetReady)).toBe(true);
	});

	test('stops observing the mount after reveal and does not schedule extra frames', async ({
		page
	}) => {
		await page.setViewportSize({ width: 390, height: 844 });
		await signIn(page);
		await page.addInitScript(() => {
			const raf = window.requestAnimationFrame.bind(window);
			window.__rafCount = 0;
			window.requestAnimationFrame = (callback) => {
				window.__rafCount += 1;
				return raf(callback);
			};
		});

		await page.goto('/', { waitUntil: 'domcontentloaded' });
		await expect(page.locator('#music-boot')).toHaveCount(0);
		await page.waitForTimeout(500);
		const before = await page.evaluate(() => window.__rafCount);
		await page.evaluate(() => {
			const root = document.getElementById('svelte-root');
			if (!root) throw new Error('mount root missing');
			for (let index = 0; index < 8; index += 1) {
				root.appendChild(document.createElement('span'));
			}
		});
		await page.waitForTimeout(200);
		const after = await page.evaluate(() => window.__rafCount);
		// The old observer scheduled two frames on every mutation batch. The
		// observer must be disconnected once reveal is scheduled.
		expect(after - before).toBeLessThan(2);
	});

	test('shows a bounded recovery link when hydration never completes', async ({ page }) => {
		await page.setViewportSize({ width: 320, height: 568 });
		await page.route('**/_app/immutable/entry/start*', (route) => route.abort());
		await page.goto('/', { waitUntil: 'domcontentloaded' });

		const boot = page.locator('#music-boot');
		const recovery = page.getByRole('link', { name: 'Reload Buzz' });
		await expect(boot).toBeVisible({ timeout: 2_000 });
		await expect(recovery).toBeHidden();
		await expect(recovery).toBeVisible({ timeout: 12_000 });
		await expect(recovery).toHaveAttribute('href', '/');
		await expect(page.locator('#music-boot-status')).toContainText('Still loading');
		expect(
			await page.locator('.music-boot__mark').evaluate((element) => getComputedStyle(element).animationName)
		).toBe('none');
		await expect(page.locator('#svelte-root')).toHaveAttribute('inert', '');
	});

	test('keeps cold-route CLS at or below 0.05 while the app is genuinely hidden', async ({
		page
	}) => {
		await signIn(page);
		await page.addInitScript(() => {
			window.__cls = [];
			new PerformanceObserver((list) => {
				for (const entry of list.getEntries()) {
					const shift = entry as PerformanceEntry & {
						value: number;
						hadRecentInput: boolean;
					};
					if (shift.hadRecentInput) continue;
					window.__cls.push({ value: shift.value, time: shift.startTime });
				}
			}).observe({ type: 'layout-shift', buffered: true });
		});

		const routes = ['/queue', '/now-playing', '/settings', '/library/downloads'];
		const results: Array<{ viewport: string; route: string; cls: number }> = [];
		for (const viewport of [
			{ width: 390, height: 844 },
			{ width: 1440, height: 900 }
		]) {
			await page.setViewportSize(viewport);
			for (const route of routes) {
				await page.goto(route, { waitUntil: 'load', timeout: 30_000 });
				await page.locator('#music-boot').waitFor({ state: 'detached', timeout: 15_000 });
				await page.waitForTimeout(800);
				const cls = await page.evaluate(() =>
					window.__cls.reduce((sum, entry) => sum + entry.value, 0)
				);
				results.push({ viewport: `${viewport.width}x${viewport.height}`, route, cls });
				expect(cls, `${viewport.width}px ${route} CLS`).toBeLessThanOrEqual(0.05);
			}
		}
		console.log('RELEASE_COLD_CLS', JSON.stringify(results));
	});

	test('precaches built routes and mounts unvisited pages offline without a 500', async ({
		page,
		context
	}) => {
		await page.setViewportSize({ width: 390, height: 844 });
		await signIn(page);

		// Warm an authenticated catalog page, but deliberately do not visit Songs
		// or Liked Songs. The static build must still provide their route modules.
		await page.goto('/library/albums');
		await expect(page.getByRole('heading', { level: 1, name: 'Albums' })).toBeVisible();
		await page.evaluate(() => navigator.serviceWorker.ready);
		await page.reload();
		await expect
			.poll(() => page.evaluate(() => Boolean(navigator.serviceWorker.controller)), {
				timeout: 15_000
			})
			.toBe(true);

		const precache = await page.evaluate(async () => {
			// The build embeds the manifest in the service worker; the standalone
			// JSON file is for operators and older/custom servers.
			const script = await fetch('/sw.js', { cache: 'no-store' }).then((response) =>
				response.text()
			);
			const marker = 'self.__MUSIC_PRECACHE_MANIFEST__ = ';
			const start = script.indexOf(marker);
			if (start < 0) throw new Error('embedded precache manifest not found');
			const jsonStart = start + marker.length;
			const end = script.indexOf(';\n', jsonStart);
			if (end < 0) throw new Error('embedded precache manifest is unterminated');
			const manifest = JSON.parse(script.slice(jsonStart, end)) as {
				version: string;
				urls: string[];
			};
			const expectedCache = `music-shell-${manifest.version}`;
			const keys = await caches.keys();
			const cacheName = keys.find((key) => key === expectedCache) ?? null;
			if (!cacheName) {
				return { manifest, expectedCache, keys, cacheName, missing: [], api: [], hasBoot: false };
			}
			const cache = await caches.open(cacheName);
			const missing = [];
			for (const url of manifest.urls) {
				if (!(await cache.match(url, { ignoreVary: true }))) missing.push(url);
			}
			const entries = await cache.keys();
			const paths = entries.map((request) => new URL(request.url).pathname);
			const shell = await cache.match('/200.html', { ignoreVary: true });
			return {
				manifest,
				expectedCache,
				keys,
				cacheName,
				missing,
				api: paths.filter((path) => path.startsWith('/api/')),
				hasBoot: shell ? (await shell.text()).includes('id="music-boot"') : false
			};
		});

		expect(precache.cacheName).toBe(precache.expectedCache);
		expect(precache.manifest.urls.length).toBeGreaterThan(20);
		expect(precache.manifest.urls).toContain('/200.html');
		expect(precache.manifest.urls.some((url: string) => url.startsWith('/_app/immutable/nodes/'))).toBe(
			true
		);
		expect(precache.manifest.urls.some((url: string) => url.startsWith('/_app/immutable/assets/'))).toBe(
			true
		);
		expect(precache.missing).toEqual([]);
		expect(precache.api).toEqual([]);
		expect(precache.hasBoot).toBe(true);
		// Only the default palette's icons and manifest belong to the shell.
		// Per-palette manifests, icons, and iOS launch images stay out of install
		// and are cached lazily when the live appearance asks for them.
		expect(precache.manifest.urls).toContain('/manifest.webmanifest');
		expect(precache.manifest.urls).toContain('/icons/apple-touch-icon.png');
		expect(precache.manifest.urls.some((url: string) => url.startsWith('/manifests/'))).toBe(
			false
		);
		expect(precache.manifest.urls.some((url: string) => url.startsWith('/splash/'))).toBe(
			false
		);
		expect(
			precache.manifest.urls.some((url: string) => url.startsWith('/icons/favicon-'))
		).toBe(false);
		expect(
			precache.manifest.urls.some((url: string) => url.startsWith('/icons/icon-') && ![
				'/icons/icon.svg',
				'/icons/icon-192.png',
				'/icons/icon-512.png',
				'/icons/icon-maskable-512.png'
			].includes(url))
		).toBe(false);

		await context.setOffline(true);
		await page.goto('/library/songs', { waitUntil: 'domcontentloaded' });
		await expect(page.getByRole('heading', { level: 1, name: 'Songs' })).toBeVisible({
			timeout: 15_000
		});
		await expect(page.locator('body')).not.toContainText('500 Internal Error');
		await expect(page.locator('.track-row')).toHaveCount(0);
		await expect(page.getByText("Can't reach your server.").first()).toBeVisible();
		// The route's own CSS must be precached too; if it is missing the heading
		// falls back to the user-agent 2em size.
		const headingSize = await page
			.locator('h1')
			.evaluate((element) => parseFloat(getComputedStyle(element).fontSize));
		expect(headingSize).toBeLessThan(31);

		await page.reload({ waitUntil: 'domcontentloaded' });
		await expect(page.getByRole('heading', { level: 1, name: 'Songs' })).toBeVisible({
			timeout: 15_000
		});
		await expect(page.locator('body')).not.toContainText('500 Internal Error');

		await page.goto('/library/liked', { waitUntil: 'domcontentloaded' });
		await expect(page.getByRole('heading', { level: 1, name: 'Liked Songs' })).toBeVisible({
			timeout: 15_000
		});
		await expect(page.locator('body')).not.toContainText('500 Internal Error');

		const cachedApiPaths = await page.evaluate(async () => {
			const paths = [];
			for (const key of await caches.keys()) {
				const cache = await caches.open(key);
				for (const request of await cache.keys()) {
					const path = new URL(request.url).pathname;
					if (path.startsWith('/api/')) paths.push(path);
				}
			}
			return paths;
		});
		expect(cachedApiPaths).toEqual([]);
		await context.setOffline(false);
	});
});
