import { expect, test, type Page } from '@playwright/test';
import { e2ePassword, e2eUsername } from './e2e-env.ts';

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

async function downloadTrack(page: Page, title: string): Promise<void> {
	const row = page.locator('.track-row', { hasText: title }).first();
	await row.locator('summary').click();
	await page.getByRole('menuitem', { name: 'Download', exact: true }).click();
	await expect.poll(() => hasPersistedDownload(page, title), { timeout: 10_000 }).toBe(true);
}

async function hasPersistedDownload(page: Page, title: string): Promise<boolean> {
	return page.evaluate(async (title) => {
		try {
			const db = await new Promise<IDBDatabase>((resolve, reject) => {
				const request = indexedDB.open('music-cache');
				request.onsuccess = () => resolve(request.result);
				request.onerror = () => reject(request.error ?? new Error('IndexedDB open failed.'));
			});
			const getAll = <T,>(store: string): Promise<T[]> =>
				new Promise((resolve, reject) => {
					const request = db.transaction(store, 'readonly').objectStore(store).getAll();
					request.onsuccess = () => resolve(request.result as T[]);
					request.onerror = () =>
						reject(request.error ?? new Error('IndexedDB read failed.'));
				});
			try {
				const [jobs, manifests] = await Promise.all([
					getAll<{ title?: string }>('downloadJobs'),
					getAll<{ title?: string }>('downloadManifests')
				]);
				return [...jobs, ...manifests].some((row) => row.title === title);
			} finally {
				db.close();
			}
		} catch {
			return false;
		}
	}, title);
}

async function hasCompletedDownload(page: Page, title: string): Promise<boolean> {
	return page.evaluate(async (title) => {
		try {
			const db = await new Promise<IDBDatabase>((resolve, reject) => {
				const request = indexedDB.open('music-cache');
				request.onsuccess = () => resolve(request.result);
				request.onerror = () => reject(request.error ?? new Error('IndexedDB open failed.'));
			});
			const manifests = await new Promise<
				Array<{ title?: string; tracks?: Array<{ title?: string }> }>
			>((resolve, reject) => {
				const request = db
					.transaction('downloadManifests', 'readonly')
					.objectStore('downloadManifests')
					.getAll();
				request.onsuccess = () => resolve(request.result);
				request.onerror = () => reject(request.error ?? new Error('IndexedDB read failed.'));
			});
			db.close();
			return manifests.some(
				(manifest) =>
					manifest.title === title ||
					manifest.tracks?.some((track) => track.title === title)
			);
		} catch {
			return false;
		}
	}, title);
}

async function queueWriteCount(page: Page): Promise<number> {
	return page.evaluate(
		() => (window as unknown as { __queueWrites?: number }).__queueWrites ?? 0
	);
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

test('coalesces seek drag progress and queue persistence while keeping the position immediate', async ({
	page
}) => {
	await page.setViewportSize({ width: 1440, height: 900 });
	await page.addInitScript(() => {
		const original = Storage.prototype.setItem;
		Object.defineProperty(window, '__queueWrites', {
			value: 0,
			writable: true,
			configurable: true
		});
		Storage.prototype.setItem = function (this: Storage, key: string, value: string) {
			if (key.startsWith('music.queue.')) {
				(window as unknown as { __queueWrites: number }).__queueWrites += 1;
			}
			return original.call(this, key, value);
		};
	});

	let progressCalls = 0;
	const progressBodies: Array<{ positionMs?: number; isPaused?: boolean }> = [];
	page.on('request', (request) => {
		if (
			request.method() === 'POST' &&
			request.url().endsWith('/api/v1/playback/progress')
		) {
			progressCalls += 1;
			try {
				const body = request.postDataJSON() as { positionMs?: number };
				if (body) progressBodies.push(body);
			} catch {
				// Ignore a request without a readable body.
			}
		}
	});

	await signIn(page);
	await page.goto('/album/alb-1');
	await page.locator('.album-hero .button--primary', { hasText: 'Play' }).click();
	await expect
		.poll(() => page.evaluate(() => !document.querySelector('audio')?.paused), {
			timeout: 10_000
		})
		.toBe(true);
	await expect
		.poll(() => page.evaluate(() => document.querySelector('audio')?.duration ?? 0), {
			timeout: 10_000
		})
		.toBeGreaterThan(1);
	await expect.poll(() => storedQueue(page)).toEqual({
		index: 0,
		titles: ['Glass Meridian', 'Paper Orbit', 'Low Tide Letters', 'Meridian Reprise']
	});

	const beforeProgress = progressCalls;
	const beforeWrites = await queueWriteCount(page);
	await page.locator('.player .seek input').evaluate((element) => {
		const range = element as HTMLInputElement;
		for (let step = 1; step <= 25; step += 1) {
			range.value = String(step * 1000);
			range.dispatchEvent(new Event('input', { bubbles: true }));
		}
	});

	const immediate = await page.evaluate(
		() =>
			new Promise<{ time: number; value: string }>((resolve) => {
				requestAnimationFrame(() => {
					const audio = document.querySelector('audio');
					const input = document.querySelector('.player .seek input') as HTMLInputElement | null;
					resolve({ time: audio?.currentTime ?? 0, value: input?.value ?? '' });
				});
			})
	);
	expect(immediate.time).toBeGreaterThan(24);
	expect(Number(immediate.value)).toBe(25_000);

	await expect.poll(() => progressCalls, { timeout: 3000 }).toBeGreaterThan(beforeProgress);
	await page.waitForTimeout(350);
	expect(progressCalls - beforeProgress).toBeLessThanOrEqual(1);
	expect((await queueWriteCount(page)) - beforeWrites).toBeLessThanOrEqual(1);

	const seekReport = progressBodies.at(-1);
	expect(seekReport?.positionMs ?? 0).toBeGreaterThan(24_000);
});

async function serverAutoplay(page: Page): Promise<boolean | null> {
	return page.evaluate(async () => {
		const snap = (await (await fetch('/api/v1/devices')).json()) as {
			playback?: { autoplayContinuation?: boolean } | null;
		};
		return snap.playback?.autoplayContinuation ?? null;
	});
}

test('persists autoplay as account state and states Jellyfin conversion in Settings', async ({
	page
}) => {
	await page.setViewportSize({ width: 390, height: 844 });
	await signIn(page);
	// Autoplay rides the active player's account playback state, so claim
	// the epoch first (an explicit Play) for the server to hold a value.
	await page.goto('/album/alb-1');
	await page.locator('.album-hero .button--primary', { hasText: 'Play' }).click();
	await expect
		.poll(() => page.evaluate(() => !document.querySelector('audio')?.paused), {
			timeout: 10_000
		})
		.toBe(true);
	await expect.poll(() => serverAutoplay(page)).toBe(true);

	await page.goto('/settings');
	// The same switch component as every other toggle, not a native checkbox.
	const toggle = page.getByRole('switch', { name: /Keep playing similar tracks/ });
	await expect(toggle).toBeChecked();
	await expect(page.getByText(/Jellyfin can\s+serve a compatible MP3 stream/)).toBeVisible();
	const box = await toggle.boundingBox();
	expect(box?.height ?? 0).toBeGreaterThanOrEqual(44);
	expect(box?.width ?? 0).toBeGreaterThanOrEqual(44);
	// Its label is a real <label>: tapping the words flips the switch too.
	await page.getByText('Keep playing similar tracks when the queue ends').click();
	await expect(toggle).not.toBeChecked();
	await toggle.click();
	await expect(toggle).toBeChecked();

	await toggle.click();
	await expect(toggle).not.toBeChecked();
	// The toggle reports through the player: the server account state flips.
	await expect.poll(() => serverAutoplay(page)).toBe(false);
	await page.reload();
	await expect(page.getByRole('heading', { level: 1, name: 'Settings' })).toBeVisible();
	await expect(page.getByRole('switch', { name: /Keep playing similar tracks/ })).not.toBeChecked();

	await page.getByRole('switch', { name: /Keep playing similar tracks/ }).click();
	await expect
		.poll(() => page.getByRole('switch', { name: /Keep playing similar tracks/ }).isChecked())
		.toBe(true);
	await expect.poll(() => serverAutoplay(page)).toBe(true);
	await page.reload();
	await expect(page.getByRole('heading', { level: 1, name: 'Settings' })).toBeVisible();
	await expect(page.getByRole('switch', { name: /Keep playing similar tracks/ })).toBeChecked();
});

test('a legacy local autoplay choice seeds the account value once', async ({ page }) => {
	await page.setViewportSize({ width: 390, height: 844 });
	// The pre-account-state device-local key, as an upgrading browser has it.
	await page.addInitScript(() => {
		if (localStorage.getItem('music.autoplayContinuation') === null) {
			localStorage.setItem('music.autoplayContinuation', 'false');
		}
	});
	await signIn(page);
	await page.goto('/settings');
	await expect(
		page.getByRole('switch', { name: /Keep playing similar tracks/ })
	).not.toBeChecked();

	// The first claim carries the seeded value into the account state.
	await page.goto('/album/alb-1');
	await page.locator('.album-hero .button--primary', { hasText: 'Play' }).click();
	await expect
		.poll(() => page.evaluate(() => !document.querySelector('audio')?.paused), {
			timeout: 10_000
		})
		.toBe(true);
	await expect.poll(() => serverAutoplay(page)).toBe(false);
});

test('skips mixed online queue entries offline, keeps order, notice, and intentional pause', async ({
	page,
	context
}) => {
	await page.setViewportSize({ width: 1440, height: 900 });
	await signIn(page);
	await page.goto('/album/alb-1');
	await downloadTrack(page, 'Paper Orbit');
	await expect.poll(() => hasCompletedDownload(page, 'Paper Orbit'), { timeout: 60_000 }).toBe(true);
	await downloadTrack(page, 'Meridian Reprise');
	await expect
		.poll(() => hasCompletedDownload(page, 'Meridian Reprise'), { timeout: 60_000 })
		.toBe(true);

	await page.locator('.album-hero .button--primary', { hasText: 'Play' }).click();
	await expect(page.locator('.player .title')).toHaveText('Glass Meridian');
	await expect
		.poll(() => page.evaluate(() => !document.querySelector('audio')?.paused), {
			timeout: 10_000
		})
		.toBe(true);
	await page.locator('.player .play').click();
	await expect
		.poll(() => page.evaluate(() => document.querySelector('audio')?.paused))
		.toBe(true);

	await context.setOffline(true);
	await expect(page.getByText('Offline. Connect to play.')).toBeVisible();

	await page.locator('.player .play').click();
	await expect(page.locator('.player .title')).toHaveText('Paper Orbit');
	await expect
		.poll(() => page.evaluate(() => document.querySelector('audio')?.src.startsWith('blob:')))
		.toBe(true);
	await expect
		.poll(() => page.evaluate(() => !document.querySelector('audio')?.paused), {
			timeout: 10_000
		})
		.toBe(true);
	// Informational notices never open a floating alert.
	await expect(page.locator('.playback-alert')).toHaveCount(0);
	await expect.poll(() => storedQueue(page)).toEqual({
		index: 1,
		titles: ['Glass Meridian', 'Paper Orbit', 'Low Tide Letters', 'Meridian Reprise']
	});

	await page.locator('.player button[aria-label="Next"]').click();
	await expect(page.locator('.player .title')).toHaveText('Meridian Reprise');
	await expect(page.locator('.playback-alert')).toHaveCount(0);
	await expect
		.poll(() => page.evaluate(() => !document.querySelector('audio')?.paused), {
			timeout: 10_000
		})
		.toBe(true);
	await expect.poll(() => storedQueue(page)).toEqual({
		index: 3,
		titles: ['Glass Meridian', 'Paper Orbit', 'Low Tide Letters', 'Meridian Reprise']
	});

	await page.locator('.player .play').click();
	await expect
		.poll(() => page.evaluate(() => document.querySelector('audio')?.paused))
		.toBe(true);
	const pausedAt = await page.evaluate(() => document.querySelector('audio')?.currentTime ?? 0);
	await page.waitForTimeout(1000);
	expect(await page.evaluate(() => document.querySelector('audio')?.paused)).toBe(true);
	const after = await page.evaluate(() => document.querySelector('audio')?.currentTime ?? 0);
	expect(Math.abs(after - pausedAt)).toBeLessThan(0.5);
});

test('caps recommendation exclusions for a long queue', async ({ page }) => {
	await page.setViewportSize({ width: 1440, height: 900 });
	await page.addInitScript(() => {
		const raw = sessionStorage.getItem('__queueOverride');
		if (!raw) return;
		sessionStorage.removeItem('__queueOverride');
		try {
			const override = JSON.parse(raw) as { key: string; value: Record<string, unknown> };
			// The planted queue is the stored state at this load: stamp it
			// now, so the boot freshness rule keeps it over the server's
			// older anchor (the previous page's pagehide persist is older).
			override.value.updatedAt = new Date().toISOString();
			localStorage.setItem(override.key, JSON.stringify(override.value));
		} catch {
			// Ignore an unreadable test override.
		}
	});
	await signIn(page);
	await page.goto('/album/alb-1');
	await page.locator('.album-hero .button--primary', { hasText: 'Play' }).click();
	await expect
		.poll(() => page.evaluate(() => !document.querySelector('audio')?.paused), {
			timeout: 10_000
		})
		.toBe(true);
	await page.locator('.player .play').click();
	await expect
		.poll(() => page.evaluate(() => document.querySelector('audio')?.paused))
		.toBe(true);

	const replaced = await page.evaluate(() => {
		const key = Object.keys(localStorage).find((entry) => entry.startsWith('music.queue.'));
		if (!key) return false;
		const stored = JSON.parse(localStorage.getItem(key) ?? '{}') as {
			items?: Array<Record<string, unknown>>;
			index?: number;
			positionMs?: number;
			updatedAt?: string;
		};
		const template = stored.items?.[0];
		if (!template) return false;
		stored.items = Array.from({ length: 120 }, (_, index) => ({
			...template,
			id: `trk-${1000 + index}`,
			title: `Recovery ${index}`,
			subtitle: 'Recovery test',
			track: null,
			unavailable: false,
			offline: false,
			renditionId: null
		}));
		stored.index = 119;
		stored.positionMs = 0;
		stored.updatedAt = new Date().toISOString();
		sessionStorage.setItem('__queueOverride', JSON.stringify({ key, value: stored }));
		return true;
	});
	expect(replaced).toBe(true);

	let seedId: string | null = null;
	let excludeParam = '';
	await page.route('**/api/v1/recommendations/next*', async (route) => {
		const url = new URL(route.request().url());
		seedId = url.searchParams.get('seedTrackId');
		excludeParam = url.searchParams.get('exclude') ?? '';
		await route.fulfill({
			status: 200,
			headers: { 'Content-Type': 'application/json' },
			body: JSON.stringify({ items: [] })
		});
	});

	await page.goto('/');
	await expect(page.locator('.player .title')).toHaveText('Recovery 119', { timeout: 10_000 });
	await page.locator('.player button[aria-label="Next"]').click();
	await expect.poll(() => excludeParam.length, { timeout: 10_000 }).toBeGreaterThan(0);

	expect(seedId).toBe('trk-1119');
	const excluded = excludeParam.split(',').filter(Boolean);
	expect(excluded.length).toBeLessThanOrEqual(100);
	expect(new Set(excluded).size).toBe(excluded.length);
});
