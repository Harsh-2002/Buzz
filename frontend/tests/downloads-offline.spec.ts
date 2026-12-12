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

async function downloadTrack(page: Page, title: string): Promise<void> {
	const row = page.locator('.track-row', { hasText: title }).first();
	await row.locator('summary').click();
	await page.getByRole('menuitem', { name: 'Download', exact: true }).click();
	await expect
		.poll(
			async () =>
				(await readStore<{ title?: string }>(page, 'downloadManifests')).some(
					(manifest) => manifest.title === title
				),
			{ timeout: 60_000 }
		)
		.toBe(true);
}

async function audioState(page: Page) {
	return page.evaluate(() => {
		const audio = document.querySelector('audio');
		return {
			src: audio?.src ?? '',
			paused: audio?.paused ?? true,
			currentTime: audio?.currentTime ?? 0,
			duration: audio?.duration ?? 0
		};
	});
}

test('cold relaunch offline plays the downloaded album with local art and order', async ({
	page,
	context
}) => {
	await page.setViewportSize({ width: 390, height: 844 });
	await signIn(page);
	await page.goto('/album/alb-6');
	await page.getByRole('button', { name: 'Download album' }).click();
	await expect(page.getByText('Partial · 3 of 4 songs')).toBeVisible({ timeout: 60_000 });
	await page.goto('/library/downloads');
	await expect(page.getByRole('heading', { level: 1, name: 'Downloads' })).toBeVisible();
	await expect(page.locator('.download-album', { hasText: 'Circuit Bloom' })).toBeVisible();

	await page.evaluate(() => navigator.serviceWorker.ready);
	await page.reload();
	await expect(page.getByRole('heading', { level: 1, name: 'Downloads' })).toBeVisible();
	await expect(page.locator('.download-album .album-art img')).toHaveAttribute('src', /^blob:/);
	await expect
		.poll(() => page.evaluate(() => Boolean(navigator.serviceWorker.controller)))
		.toBe(true);
	await page.goto('/now-playing');
	await expect(page.getByRole('heading', { level: 1, name: 'Now Playing' })).toBeVisible();
	await page.goto('/library/downloads');
	await expect(page.getByRole('heading', { level: 1, name: 'Downloads' })).toBeVisible();
	await page.waitForTimeout(1200);

	await context.setOffline(true);
	await page.reload({ waitUntil: 'domcontentloaded' });
	await expect(page.getByRole('heading', { level: 1, name: 'Downloads' })).toBeVisible();
	await expect(page.locator('.page-header__meta')).toContainText(/playable offline/);
	// The status dock is the one offline message; the page adds no second one.
	await expect(page.locator('main .page-header')).not.toContainText('Offline ·');
	const album = page.locator('.download-album', { hasText: 'Circuit Bloom' });
	await expect(album).toBeVisible();
	await expect(album.locator('.album-art img')).toHaveAttribute('src', /^blob:/);

	await album.getByRole('button', { name: 'Play', exact: true }).click();
	await expect.poll(async () => (await audioState(page)).src.startsWith('blob:')).toBe(true);
	await expect.poll(async () => !(await audioState(page)).paused).toBe(true);
	await expect(page.locator('.player .title')).toHaveText('Circuit Bloom');
	// The lock screen and Control Centre cover works offline too: the local
	// cover becomes embedded JPEGs, with no network.
	await expect
		.poll(
			() =>
				page.evaluate(() =>
					(navigator.mediaSession.metadata?.artwork ?? []).every((art) =>
						art.src.startsWith('data:image/jpeg')
					) && (navigator.mediaSession.metadata?.artwork ?? []).length > 0
				),
			{ timeout: 10_000 }
		)
		.toBe(true);

	await page.locator('.player .meta').click();
	await page.waitForURL('**/now-playing');
	await page.locator('.now input[type="range"]').evaluate((element) => {
		const input = element as HTMLInputElement;
		input.value = String(Number(input.max) / 2);
		input.dispatchEvent(new Event('input', { bubbles: true }));
	});
	await expect.poll(async () => (await audioState(page)).currentTime).toBeGreaterThan(10);

	await page.getByRole('button', { name: 'Next' }).click();
	await expect(page.locator('.player .title')).toHaveText('Copper Rain');
	await page.getByRole('button', { name: 'Next' }).click();
	await expect(page.locator('.player .title')).toHaveText('Copper Rain (Reprise)');

	await page.locator('.now input[type="range"]').evaluate((element) => {
		const input = element as HTMLInputElement;
		input.value = String(Number(input.max) / 3);
		input.dispatchEvent(new Event('input', { bubbles: true }));
	});
	await expect.poll(async () => (await audioState(page)).currentTime).toBeGreaterThan(5);
	await page.locator('.now .play').click();
	await expect.poll(async () => (await audioState(page)).paused).toBe(true);
	const pausedAt = (await audioState(page)).currentTime;
	await page.reload({ waitUntil: 'domcontentloaded' });
	await expect(page.locator('.player .title')).toHaveText('Copper Rain (Reprise)', {
		timeout: 20_000
	});
	expect((await audioState(page)).paused).toBe(true);

	await page.locator('.now .play').click();
	await expect.poll(async () => (await audioState(page)).src.startsWith('blob:')).toBe(true);
	await expect.poll(async () => !(await audioState(page)).paused).toBe(true);
	await expect
		.poll(async () => Math.abs((await audioState(page)).currentTime - pausedAt))
		.toBeLessThan(2);
	await page.getByRole('button', { name: 'Next' }).click();
	await expect(page.locator('.player .title')).toHaveText('Copper Rain (Reprise)');
	await expect(page.locator('.now .status')).toContainText(
		'Skipped 1 track not downloaded. Queue finished.'
	);
});

test('cold relaunch offline plays the remaining song after deleting another download', async ({
	page,
	context
}) => {
	page.on('dialog', (dialog) => void dialog.accept());
	await page.setViewportSize({ width: 390, height: 844 });
	await signIn(page);
	await page.goto('/album/alb-1');
	await downloadTrack(page, 'Glass Meridian');
	await downloadTrack(page, 'Paper Orbit');
	await page.goto('/library/downloads');
	await expect(page.locator('.song')).toHaveCount(2, { timeout: 60_000 });
	await page.getByRole('button', { name: 'Remove Paper Orbit download' }).click();
	await expect(page.locator('.song')).toHaveCount(1);
	await expect(page.locator('.song', { hasText: 'Glass Meridian' })).toBeVisible();

	await page.evaluate(() => navigator.serviceWorker.ready);
	await page.reload();
	await expect(page.locator('.song', { hasText: 'Glass Meridian' })).toBeVisible();
	await expect(page.locator('.song', { hasText: 'Paper Orbit' })).toHaveCount(0);
	await page.waitForTimeout(1200);

	await context.setOffline(true);
	await page.reload({ waitUntil: 'domcontentloaded' });
	await expect(page.getByRole('heading', { level: 1, name: 'Downloads' })).toBeVisible();
	await expect(page.locator('.page-header__meta')).toContainText(/playable offline/);
	// The status dock is the one offline message; the page adds no second one.
	await expect(page.locator('main .page-header')).not.toContainText('Offline ·');
	await expect(page.locator('.song', { hasText: 'Glass Meridian' })).toBeVisible();
	await expect(page.locator('.song', { hasText: 'Paper Orbit' })).toHaveCount(0);
	await page.locator('.song', { hasText: 'Glass Meridian' }).locator('.play-button').click();
	await expect.poll(async () => (await audioState(page)).src.startsWith('blob:')).toBe(true);
	await expect.poll(async () => !(await audioState(page)).paused).toBe(true);
	await expect(page.locator('.player .title')).toHaveText('Glass Meridian');
	await context.setOffline(false);
});
