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

async function openTrackDownload(page: Page, title: string): Promise<void> {
	const row = page.locator('.track-row', { hasText: title }).first();
	await row.locator('summary').click();
}

async function downloadTrack(page: Page, title: string): Promise<void> {
	await openTrackDownload(page, title);
	await page.getByRole('menuitem', { name: 'Download', exact: true }).click();
	await expect
		.poll(async () => {
			const { jobs, manifests } = await readDownloads(page);
			return [...jobs, ...manifests].some((row) => row.title === title);
		}, { timeout: 15_000 })
		.toBe(true);
}

async function readDownloads(page: Page): Promise<{
	jobs: Array<{ title?: string; state?: string }>;
	manifests: Array<Record<string, unknown>>;
	tracks: Array<Record<string, unknown>>;
}> {
	return page.evaluate(async () => {
		const db = await new Promise<IDBDatabase>((resolve, reject) => {
			const request = indexedDB.open('music-cache');
			request.onsuccess = () => resolve(request.result);
			request.onerror = () => reject(request.error ?? new Error('IndexedDB open failed.'));
		});
		const getAll = <T,>(store: string): Promise<T[]> =>
			new Promise((resolve, reject) => {
				const request = db.transaction(store, 'readonly').objectStore(store).getAll();
				request.onsuccess = () => resolve(request.result as T[]);
				request.onerror = () => reject(request.error ?? new Error('IndexedDB read failed.'));
			});
		try {
			const [jobs, manifests, tracks] = await Promise.all([
				getAll<{ title?: string; state?: string }>('downloadJobs'),
				getAll<Record<string, unknown>>('downloadManifests'),
				getAll<Record<string, unknown>>('downloadTracks')
			]);
			return { jobs, manifests, tracks };
		} finally {
			db.close();
		}
	});
}

async function opfsFileSize(
	page: Page,
	accountKey: string,
	path: string
): Promise<number | null> {
	return page.evaluate(
		async ({ accountKey, path }) => {
			const safe = accountKey.replace(/[^A-Za-z0-9._-]/g, '_').slice(0, 180) || 'account';
			try {
				let directory = await navigator.storage.getDirectory();
				for (const part of ['music-downloads', safe]) {
					directory = await directory.getDirectoryHandle(part, { create: false });
				}
				const parts = path.split('/').filter(Boolean);
				const name = parts.pop()!;
				for (const part of parts) {
					directory = await directory.getDirectoryHandle(part, { create: false });
				}
				const file = await (await directory.getFileHandle(name)).getFile();
				return file.size;
			} catch {
				return null;
			}
		},
		{ accountKey, path }
	);
}

async function audioState(page: Page) {
	return page.evaluate(() => {
		const audio = document.querySelector('audio');
		return {
			src: audio?.src ?? '',
			paused: audio?.paused ?? true,
			currentTime: audio?.currentTime ?? 0
		};
	});
}

test('stores an Opus original with its exact manifest digest', async ({ page }) => {
	await page.setViewportSize({ width: 390, height: 844 });
	await signIn(page);
	await page.goto('/album/alb-2');
	await downloadTrack(page, 'Tidal Notions');
	await page.goto('/library/downloads');
	await expect(page.locator('.song', { hasText: 'Tidal Notions' })).toBeVisible({
		timeout: 60_000
	});

	const { manifests, tracks, jobs } = await readDownloads(page);
	expect(jobs.some((job) => job.title === 'Tidal Notions' && job.state === 'failed')).toBe(false);
	const manifest = manifests.find((entry) => entry.trackId === 'trk-105');
	expect(manifest?.contentType).toBe('audio/ogg');
	expect(Number(manifest?.bytes)).toBeGreaterThan(0);
	expect(String(manifest?.sha256)).toMatch(/^[0-9a-f]{64}$/);
	const record = tracks.find((entry) => entry.trackId === 'trk-105');
	expect(record?.contentType).toBe('audio/ogg');
	expect(record?.sha256).toBe(manifest?.sha256);
	const size = await opfsFileSize(
		page,
		String(record?.accountKey),
		String(record?.path)
	);
	expect(size).toBe(Number(manifest?.bytes));
});

test('stores a mixed Opus, MP3 and WAV album and plays the WAV offline', async ({
	page,
	context
}) => {
	await page.setViewportSize({ width: 390, height: 844 });
	await signIn(page);
	await page.goto('/album/alb-2');
	await page.getByRole('button', { name: 'Download album' }).click();
	await expect(page.getByText('Downloaded · 4 songs')).toBeVisible({ timeout: 90_000 });
	await page.goto('/library/downloads');
	const album = page.locator('.download-album', { hasText: 'Tidal Notions' });
	await expect(album).toBeVisible();

	const { manifests } = await readDownloads(page);
	const local = manifests.find((entry) => entry.albumId === 'alb-2') as
		| { tracks?: Array<{ trackId: string; contentType: string }> }
		| undefined;
	expect(local?.tracks?.map((track) => track.contentType)).toEqual([
		'audio/ogg',
		'audio/mpeg',
		'audio/wav',
		'audio/mpeg'
	]);

	await page.evaluate(() => navigator.serviceWorker.ready);
	await page.reload();
	await expect(page.getByRole('heading', { level: 1, name: 'Downloads' })).toBeVisible();
	await page.waitForTimeout(1200);
	await context.setOffline(true);
	await page.reload({ waitUntil: 'domcontentloaded' });
	await expect(page.locator('.page-header__meta')).toContainText(/playable offline/);
	// The status dock is the one offline message; the page adds no second one.
	await expect(page.locator('main .page-header')).not.toContainText('Offline ·');

	const offlineAlbum = page.locator('.download-album', { hasText: 'Tidal Notions' });
	await offlineAlbum.locator('details summary').click();
	await offlineAlbum.getByRole('button', { name: 'Play Harbor Lights' }).click();
	await expect
		.poll(async () => (await audioState(page)).src.startsWith('blob:'))
		.toBe(true);
	await expect.poll(async () => !(await audioState(page)).paused).toBe(true);
	await expect
		.poll(async () => (await audioState(page)).currentTime)
		.toBeGreaterThan(0);
});

test('converts formats the device cannot play through the manifest flow', async ({ page }) => {
	// Simulate a device whose only declared format is MP3. Opus and WAV tracks
	// must arrive as converted MP3 renditions, not as unplayable originals.
	await page.route('**/api/v1/downloads/**', async (route) => {
		const url = new URL(route.request().url());
		if (
			url.pathname.includes('/downloads/albums/') ||
			url.pathname.includes('/downloads/tracks/')
		) {
			url.searchParams.delete('audioFormats');
			url.searchParams.append('audioFormats', 'mp3');
			await route.continue({ url: url.toString() });
			return;
		}
		await route.continue();
	});
	await page.setViewportSize({ width: 390, height: 844 });
	await signIn(page);
	await page.goto('/album/alb-2');
	await page.getByRole('button', { name: 'Download album' }).click();
	await expect(page.getByText('Downloaded · 4 songs')).toBeVisible({ timeout: 90_000 });

	const { manifests } = await readDownloads(page);
	const local = manifests.find((entry) => entry.albumId === 'alb-2') as
		| { tracks?: Array<{ contentType: string }> }
		| undefined;
	expect(local?.tracks?.map((track) => track.contentType)).toEqual([
		'audio/mpeg',
		'audio/mpeg',
		'audio/mpeg',
		'audio/mpeg'
	]);
});

test('explains an unsupported format inline and creates no failed job', async ({ page }) => {
	await page.setViewportSize({ width: 390, height: 844 });
	await signIn(page);
	await page.goto('/album/alb-6');
	await openTrackDownload(page, 'Signal Moss');
	await page.getByRole('menuitem', { name: 'Download', exact: true }).click();
	await expect(page.getByRole('status').filter({ hasText: /can't be downloaded/i })).toBeVisible();
	await page.goto('/library/downloads');
	await expect(page.locator('.job', { hasText: 'Signal Moss' })).toHaveCount(0);
	const { jobs } = await readDownloads(page);
	expect(jobs.some((job) => job.title === 'Signal Moss')).toBe(false);
});
