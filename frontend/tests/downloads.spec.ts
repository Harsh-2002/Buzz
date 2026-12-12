import { expect, test, type Page } from '@playwright/test';
import {
	e2ePassword,
	e2eSecondPassword,
	e2eSecondUsername,
	e2eUsername
} from './e2e-env.ts';

async function signInAs(page: Page, username: string, password = 'fixture'): Promise<void> {
	await page.goto('/setup');
	const button = page.getByRole('button', { name: 'Sign in' });
	await button.waitFor({ state: 'visible' });
	await page.getByLabel('Username').fill(username);
	await page.getByLabel('Password').fill(password);
	await button.click();
	await page.waitForURL('/');
	await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
}

async function signIn(page: Page): Promise<void> {
	await signInAs(page, e2eUsername, e2ePassword);
}

async function downloadTrack(page: Page, title: string): Promise<void> {
	const row = page.locator('.track-row', { hasText: title }).first();
	await row.locator('summary').click();
	await page.getByRole('menuitem', { name: 'Download', exact: true }).click();
	await expect.poll(() => hasPersistedDownload(page, title), { timeout: 10_000 }).toBe(true);
}

async function readStore<T>(page: Page, store: string): Promise<T[]> {
	return page.evaluate(async (store) => {
		const db = await new Promise<IDBDatabase>((resolve, reject) => {
			const request = indexedDB.open('music-cache');
			request.onsuccess = () => resolve(request.result);
			request.onerror = () => reject(request.error ?? new Error('IndexedDB open failed.'));
		});
		try {
			return await new Promise<T[]>((resolve, reject) => {
				const request = db.transaction(store, 'readonly').objectStore(store).getAll();
				request.onsuccess = () => resolve(request.result as T[]);
				request.onerror = () => reject(request.error ?? new Error('IndexedDB read failed.'));
			});
		} finally {
			db.close();
		}
	}, store);
}

async function hasPersistedManifest(page: Page, title: string): Promise<boolean> {
	const manifests = await readStore<{ title?: string }>(page, 'downloadManifests');
	return manifests.some((row) => row.title === title);
}

async function jobState(page: Page, title: string): Promise<string | null> {
	const jobs = await readStore<{ title?: string; state?: string }>(page, 'downloadJobs');
	return jobs.find((row) => row.title === title)?.state ?? null;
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

test.describe('downloads', () => {
	test.use({ viewport: { width: 390, height: 844 } });

	test('downloads a song, then reuses it for the album without a second transfer', async ({
		page
	}) => {
		const files: string[] = [];
		page.on('request', (request) => {
			const url = request.url();
			if (url.includes('/api/v1/downloads/renditions/') && url.endsWith('/file')) {
				files.push(url);
			}
		});
		await signIn(page);
		await page.goto('/album/alb-1');
		await downloadTrack(page, 'Glass Meridian');
		await page.goto('/library/downloads');
		await expect(page.locator('.song', { hasText: 'Glass Meridian' })).toBeVisible({
			timeout: 60_000
		});

		await page.goto('/album/alb-1');
		await page.getByRole('button', { name: 'Download album' }).click();
		await expect(page.getByText('Downloaded · 4 songs')).toBeVisible({ timeout: 60_000 });
		await page.goto('/library/downloads');
		await expect(page.locator('.download-album', { hasText: 'Glass Meridian' })).toBeVisible();
		expect(new Set(files).size).toBe(4);
	});

	test('downloads a multi-disc album as partial and preserves ordered rows', async ({ page }) => {
		await signIn(page);
		await page.goto('/album/alb-6');
		await page.getByRole('button', { name: 'Download album' }).click();
		await expect(page.getByText('Partial · 3 of 4 songs')).toBeVisible({ timeout: 60_000 });

		await page.goto('/library/downloads');
		const album = page.locator('.download-album', { hasText: 'Circuit Bloom' });
		await expect(album).toBeVisible();
		await expect(album.getByText('Partial · 3 of 4 songs')).toBeVisible();
		await expect(album.locator('.album-art img')).toHaveAttribute('src', /^blob:/);
		await album.locator('details summary').click();
		expect(await album.locator('.track-row .track-title').allTextContents()).toEqual([
			'Circuit Bloom',
			'Copper Rain',
			'Copper Rain (Reprise)',
			'Signal Moss'
		]);
		await expect(album.locator('.track-row.missing')).toContainText('Signal Moss');
		await expect(album.locator('.track-row.missing')).toContainText('Not downloaded');
	});

	test('retries a failed transfer and then plays from the local file', async ({ page }) => {
		let attempts = 0;
		await page.route(/\/api\/v1\/downloads\/renditions\/[^/]+\/file/, async (route) => {
			attempts += 1;
			if (attempts === 1) {
				await route.abort('failed');
			} else {
				await route.continue();
			}
		});
		await signIn(page);
		await page.goto('/album/alb-1');
		await downloadTrack(page, 'Paper Orbit');
		await expect.poll(() => jobState(page, 'Paper Orbit'), { timeout: 30_000 }).toBe('failed');
		await page.goto('/library/downloads');
		await expect(page.locator('.job', { hasText: 'Paper Orbit' })).toContainText('Failed', {
			timeout: 30_000
		});
		await page.getByRole('button', { name: 'Retry' }).click();
		await expect(page.locator('.song', { hasText: 'Paper Orbit' })).toBeVisible({
			timeout: 60_000
		});
		expect(attempts).toBeGreaterThanOrEqual(2);
		await page.locator('.song .play-button').click();
		await expect
			.poll(() => page.evaluate(() => document.querySelector('audio')?.src.startsWith('blob:')))
			.toBe(true);
		await expect
			.poll(() => page.evaluate(() => !document.querySelector('audio')?.paused), {
				timeout: 10_000
			})
			.toBe(true);
	});

	test('waits for a preparing rendition and refreshes a stale one', async ({ page }) => {
		const statuses = [409, 410];
		let attempts = 0;
		await page.route(/\/api\/v1\/downloads\/renditions\/[^/]+\/file/, async (route) => {
			attempts += 1;
			const status = statuses.shift();
			if (status === 409) {
				await route.fulfill({
					status,
					headers: { 'retry-after': '0', 'content-type': 'application/json' },
					body: JSON.stringify({
						error: { code: 'rendition_preparing', message: 'Preparing.' }
					})
				});
				return;
			}
			if (status === 410) {
				await route.fulfill({
					status,
					headers: { 'content-type': 'application/json' },
					body: JSON.stringify({
						error: { code: 'track_unavailable', message: "This track isn't available." }
					})
				});
				return;
			}
			await route.continue();
		});
		await signIn(page);
		await page.goto('/album/alb-1');
		await downloadTrack(page, 'Glass Meridian');
		await page.goto('/library/downloads');
		await expect(page.locator('.song', { hasText: 'Glass Meridian' })).toBeVisible({
			timeout: 60_000
		});
		expect(attempts).toBeGreaterThanOrEqual(3);
	});

	test('waits for a 202 preparing manifest before transferring', async ({ page }) => {
		let manifestRequests = 0;
		await page.route(/\/api\/v1\/downloads\/tracks\/trk-101/, async (route) => {
			manifestRequests += 1;
			if (manifestRequests === 1) {
				await route.fulfill({
					status: 202,
					headers: { 'content-type': 'application/json' },
					body: JSON.stringify({
						state: 'preparing',
						trackId: 'trk-101',
						retryAfterMs: 50
					})
				});
				return;
			}
			await route.continue();
		});
		await signIn(page);
		await page.goto('/album/alb-1');
		await downloadTrack(page, 'Glass Meridian');
		await page.goto('/library/downloads');
		await expect(page.locator('.song', { hasText: 'Glass Meridian' })).toBeVisible({
			timeout: 60_000
		});
		expect(manifestRequests).toBeGreaterThanOrEqual(2);
	});

	test('refreshes after an unsatisfiable range response', async ({ page }) => {
		let attempts = 0;
		await page.route(/\/api\/v1\/downloads\/renditions\/[^/]+\/file/, async (route) => {
			attempts += 1;
			if (attempts === 1) {
				await route.fulfill({
					status: 416,
					headers: { 'content-range': 'bytes */1' },
					body: ''
				});
				return;
			}
			await route.continue();
		});
		await signIn(page);
		await page.goto('/album/alb-1');
		await downloadTrack(page, 'Paper Orbit');
		await page.goto('/library/downloads');
		await expect(page.locator('.song', { hasText: 'Paper Orbit' })).toBeVisible({
			timeout: 60_000
		});
		expect(attempts).toBeGreaterThanOrEqual(2);
	});

	test('explains an unsupported single-track format without creating a download', async ({
		page
	}) => {
		await signIn(page);
		await page.goto('/album/alb-6');
		const row = page.locator('.track-row', { hasText: 'Signal Moss' }).first();
		await row.locator('summary').click();
		await page.getByRole('menuitem', { name: 'Download', exact: true }).click();
		await expect(
			page.getByRole('status').filter({ hasText: /can't be downloaded/i })
		).toBeVisible();
		await page.goto('/library/downloads');
		await expect(page.locator('.job', { hasText: 'Signal Moss' })).toHaveCount(0);
		await expect(page.locator('.song', { hasText: 'Signal Moss' })).toHaveCount(0);
	});

	test('rejects a corrupt byte stream and retries cleanly', async ({ page }) => {
		let corrupt = true;
		await page.route(/\/api\/v1\/downloads\/renditions\/[^/]+\/file/, async (route) => {
			if (!corrupt) {
				await route.continue();
				return;
			}
			const response = await route.fetch();
			const body = await response.body();
			await route.fulfill({ response, body: Buffer.alloc(body.length) });
		});
		await signIn(page);
		await page.goto('/album/alb-1');
		await downloadTrack(page, 'Paper Orbit');
		// Let the transfer finish and persist its failed journal row before a
		// document navigation can resume it from the last checkpoint.
		await expect.poll(() => jobState(page, 'Paper Orbit'), { timeout: 30_000 }).toBe('failed');
		corrupt = false;
		await page.goto('/library/downloads');
		await expect(page.locator('.job', { hasText: 'Paper Orbit' })).toContainText(
			'did not match its digest',
			{ timeout: 30_000 }
		);
		await page.getByRole('button', { name: 'Retry' }).click();
		await expect(page.locator('.song', { hasText: 'Paper Orbit' })).toBeVisible({
			timeout: 60_000
		});
	});

	test('removes album and song references without deleting shared files', async ({ page }) => {
		page.on('dialog', (dialog) => void dialog.accept());
		await signIn(page);
		await page.goto('/album/alb-1');
		await downloadTrack(page, 'Glass Meridian');
		await page.goto('/library/downloads');
		await expect(page.locator('.song', { hasText: 'Glass Meridian' })).toBeVisible({
			timeout: 60_000
		});

		await page.goto('/album/alb-1');
		await page.getByRole('button', { name: 'Download album' }).click();
		await expect(page.getByText('Downloaded · 4 songs')).toBeVisible({ timeout: 60_000 });
		await page.goto('/library/downloads');
		const album = page.locator('.download-album', { hasText: 'Glass Meridian' });
		await album.getByRole('button', { name: 'Remove', exact: true }).click();
		await expect(album).toHaveCount(0);
		await expect(page.locator('.song', { hasText: 'Glass Meridian' })).toBeVisible();
		await page.locator('.song .play-button').click();
		await expect
			.poll(() => page.evaluate(() => document.querySelector('audio')?.src.startsWith('blob:')))
			.toBe(true);

		await page.goto('/album/alb-1');
		await page.getByRole('button', { name: 'Download album' }).click();
		await expect(page.getByText('Downloaded · 4 songs')).toBeVisible({ timeout: 60_000 });
		await page.goto('/library/downloads');
		await expect(page.locator('.download-album', { hasText: 'Glass Meridian' })).toBeVisible();
		await page.getByRole('button', { name: 'Remove Glass Meridian download' }).click();
		await expect(page.locator('.song', { hasText: 'Glass Meridian' })).toHaveCount(0);
		const keptAlbum = page.locator('.download-album', { hasText: 'Glass Meridian' });
		await expect(keptAlbum).toBeVisible();
		await keptAlbum.getByRole('button', { name: 'Play', exact: true }).click();
		await expect
			.poll(() => page.evaluate(() => document.querySelector('audio')?.src.startsWith('blob:')))
			.toBe(true);
	});

	test('accepts a legal full 200 response as bounded checkpoints', async ({ page }) => {
		let requests = 0;
		await page.route(/\/api\/v1\/downloads\/renditions\/[^/]+\/file/, async (route) => {
			requests += 1;
			if (requests > 1) {
				await route.continue();
				return;
			}
			const headers = Object.fromEntries(
				Object.entries(route.request().headers()).filter(
					([name]) => name.toLowerCase() !== 'range'
				)
			);
			const response = await route.fetch({ headers });
			const body = await response.body();
			await route.fulfill({
				status: 200,
				headers: {
					...response.headers(),
					'content-type': 'audio/mpeg',
					'content-length': String(body.byteLength)
				},
				body
			});
		});
		await signIn(page);
		await page.goto('/album/alb-1');
		await downloadTrack(page, 'Glass Meridian');
		await expect.poll(() => hasPersistedManifest(page, 'Glass Meridian'), {
			timeout: 60_000
		}).toBe(true);
		await page.goto('/library/downloads');
		await expect(page.locator('.song', { hasText: 'Glass Meridian' })).toBeVisible({
			timeout: 60_000
		});
		expect(requests).toBe(1);
	});

	test('relaunches from the last durable checkpoint after a killed page', async ({
		page,
		context
	}) => {
		const requests = new Map<string, string[]>();
		let firstUrl: string | null = null;
		let interruptedUrl: string | null = null;
		let releaseBlocked: (() => void) | null = null;
		const blocked = new Promise<void>((resolve) => {
			releaseBlocked = resolve;
		});
		await page.route(/\/api\/v1\/downloads\/renditions\/[^/]+\/file/, async (route) => {
			const url = route.request().url();
			const range = route.request().headers()['range'] ?? '';
			if (!firstUrl) firstUrl = url;
			else if (url !== firstUrl && !interruptedUrl) interruptedUrl = url;
			const list = requests.get(url) ?? [];
			list.push(range);
			requests.set(url, list);
			if (url === interruptedUrl && url !== firstUrl && list.length === 2) {
				releaseBlocked?.();
				await new Promise(() => {});
				return;
			}
			await route.continue();
		});
		await signIn(page);
		await page.goto('/album/alb-1');
		await page.getByRole('button', { name: 'Download album' }).click();
		await Promise.race([
			blocked,
			new Promise((_, reject) =>
				setTimeout(() => reject(new Error('The second range was not blocked.')), 30_000)
			)
		]);
		expect(interruptedUrl).not.toBeNull();

		const beforeClose = await page.evaluate(async () => {
			const db = await new Promise<IDBDatabase>((resolve, reject) => {
				const request = indexedDB.open('music-cache');
				request.onsuccess = () => resolve(request.result);
				request.onerror = () => reject(request.error);
			});
			const getAll = <T,>(store: string) =>
				new Promise<T[]>((resolve, reject) => {
					const request = db.transaction(store, 'readonly').objectStore(store).getAll();
					request.onsuccess = () => resolve(request.result as T[]);
					request.onerror = () => reject(request.error);
				});
			const parts = await getAll<{ offset: number }>('downloadParts');
			const tracks = await getAll<{ trackId: string }>('downloadTracks');
			db.close();
			return { parts, tracks: tracks.map((track) => track.trackId) };
		});
		expect(beforeClose.tracks).toContain('trk-101');
		expect(beforeClose.parts.some((part) => part.offset === 2 * 1024 * 1024)).toBe(true);
		await page.close();

		const resumed = await context.newPage();
		const resumedRequests: Array<{ url: string; range: string }> = [];
		await resumed.route(/\/api\/v1\/downloads\/renditions\/[^/]+\/file/, async (route) => {
			resumedRequests.push({
				url: route.request().url(),
				range: route.request().headers()['range'] ?? ''
			});
			await route.continue();
		});
		await resumed.goto('/library/downloads');
		await expect(resumed.getByRole('heading', { level: 1, name: 'Downloads' })).toBeVisible();
		await expect(
			resumed.locator('.download-album', { hasText: 'Glass Meridian' })
		).toBeVisible({ timeout: 60_000 });
		const resumedInterrupted = resumedRequests.find((entry) => entry.url === interruptedUrl);
		expect(resumedInterrupted).toBeTruthy();
		expect(resumedInterrupted!.range).toMatch(/^bytes=2097152-\d+$/);
		expect(resumedRequests.some((entry) => entry.url === firstUrl)).toBe(false);
	});

	test('keeps downloads private to the account that made them', async ({ page }) => {
		await signIn(page);
		await page.goto('/album/alb-1');
		await downloadTrack(page, 'Paper Orbit');
		await page.goto('/library/downloads');
		await expect(page.locator('.song', { hasText: 'Paper Orbit' })).toBeVisible({
			timeout: 60_000
		});

		await page.goto('/settings');
		await page.getByRole('button', { name: 'Sign out' }).click();
		await page.waitForURL('**/setup');
		await signInAs(page, e2eSecondUsername, e2eSecondPassword);
		await page.goto('/library/downloads');
		await expect(page.getByText('No downloads yet')).toBeVisible();
		await expect(page.locator('.song', { hasText: 'Paper Orbit' })).toHaveCount(0);

		await page.goto('/settings');
		await page.getByRole('button', { name: 'Sign out' }).click();
		await page.waitForURL('**/setup');
		await signInAs(page, e2eUsername, e2ePassword);
		await page.goto('/library/downloads');
		await expect(page.locator('.song', { hasText: 'Paper Orbit' })).toBeVisible({
			timeout: 30_000
		});
	});
});
