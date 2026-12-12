import { expect, test, type Page } from '@playwright/test';
import { e2ePassword, e2eUsername } from './e2e-env.ts';

async function signIn(page: Page): Promise<void> {
	await page.goto('/setup');
	await page.getByLabel('Username').fill(e2eUsername);
	await page.getByLabel('Password').fill(e2ePassword);
	await page.getByRole('button', { name: 'Sign in' }).click();
	await page.waitForURL('/');
	await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
	await expect(page.locator('#music-boot')).toHaveCount(0);
}

const playing = (page: Page) =>
	expect.poll(() => page.evaluate(() => !document.querySelector('audio')?.paused), {
		timeout: 10_000
	});

async function clickCenterOf(page: Page, box: { x: number; y: number; width: number; height: number } | null): Promise<void> {
	expect(box).not.toBeNull();
	await page.mouse.click(box!.x + box!.width / 2, box!.y + box!.height / 2);
}

test('tapping a Home shelf track queues the shelf from that track', async ({ page }) => {
	await page.setViewportSize({ width: 1440, height: 900 });
	await signIn(page);

	const shelf = page.locator('section.shelf').first();
	await expect(shelf).toBeVisible();
	// Track cards are buttons; album/artist/genre cards are links.
	const cards = shelf.locator('button.media-card');
	const titles = (await cards.locator('.title').allTextContents()).map((title) => title.trim());
	expect(titles.length).toBeGreaterThan(3);

	await cards.nth(2).click();
	await playing(page);
	await expect(page.locator('.player .title')).toHaveText(titles[2]);

	// The Queue page lists the rest of the shelf after the tapped track.
	await page.goto('/queue');
	await expect(page.locator('.current h2')).toHaveText(titles[2]);
	const upcoming = (await page.locator('.queue-list .title').allTextContents()).map((title) =>
		title.trim()
	);
	expect(upcoming.slice(0, 2)).toEqual(titles.slice(3, 5));
	expect(upcoming).toHaveLength(titles.length - 3);

	// Next advances within the shelf instead of dying after one song.
	await page.locator('.player').getByRole('button', { name: 'Next' }).click();
	await expect(page.locator('.player .title')).toHaveText(titles[3]);
	await playing(page);
});

test('the Search top-result track keeps its following songs on Next', async ({ page }) => {
	await page.setViewportSize({ width: 1440, height: 900 });
	await signIn(page);
	await page.goto('/search?q=Copper%20Rain');
	await expect(page.locator('#music-boot')).toHaveCount(0);

	const top = page.locator('.top-action');
	await expect(top).toBeVisible();
	await expect(top.locator('.top-title')).toHaveText('Copper Rain');
	const following = (
		await page.locator('.track-row .title-label').first().innerText()
	).trim();
	expect(following).toBe('Copper Rain (Reprise)');

	await top.click();
	await playing(page);
	await expect(page.locator('.player .title')).toHaveText('Copper Rain');

	await page.locator('.player').getByRole('button', { name: 'Next' }).click();
	await expect(page.locator('.player .title')).toHaveText(following);
	await playing(page);
});

test('a Related row plays the full related list from that row', async ({ page }) => {
	await page.setViewportSize({ width: 1440, height: 900 });
	await signIn(page);
	await page.goto('/album/alb-1');
	await page
		.getByRole('group', { name: 'Album actions' })
		.getByRole('button', { name: 'Play', exact: true })
		.click();
	await expect(page.locator('.player .title')).toHaveText('Glass Meridian');
	await playing(page);

	await page.locator('.player .meta').click();
	await page.waitForURL('**/now-playing');
	await page.getByRole('tab', { name: 'Related' }).click();
	await expect(page.locator('.related-list li')).toHaveCount(4);
	const titles = (await page.locator('.related-row .row-title').allTextContents()).map((title) =>
		title.trim()
	);
	expect(titles.length).toBeGreaterThan(2);

	await page.locator('.related-row').nth(1).click();
	await playing(page);
	await expect(page.locator('.player .title')).toHaveText(titles[1]);

	// Next stays inside the related list: the tapped row did not truncate it.
	await page.locator('.player').getByRole('button', { name: 'Next' }).click();
	await expect(page.locator('.player .title')).toHaveText(titles[2]);
	await playing(page);
});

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

async function downloadTrack(page: Page, title: string): Promise<void> {
	const row = page.locator('.track-row', { hasText: title }).first();
	await row.locator('summary').click();
	await page.getByRole('menuitem', { name: 'Download', exact: true }).click();
	await expect.poll(() => hasPersistedDownload(page, title), { timeout: 10_000 }).toBe(true);
}

test('tapping a downloads row title plays it', async ({ page }) => {
	test.setTimeout(120_000);
	await page.setViewportSize({ width: 390, height: 844 });
	await signIn(page);

	await page.goto('/album/alb-1');
	await downloadTrack(page, 'Glass Meridian');
	await page.goto('/library/downloads');
	const song = page.locator('.song', { hasText: 'Glass Meridian' });
	await expect(song).toBeVisible({ timeout: 60_000 });

	// A tap on the title text itself, not the small play button.
	await clickCenterOf(page, await song.locator('.track-title').boundingBox());
	await playing(page);
	await expect(page.locator('.player .title')).toHaveText('Glass Meridian');

	// Album sub-rows play the whole downloaded album from the tapped track.
	await page.goto('/album/alb-1');
	await page.getByRole('button', { name: 'Download album' }).click();
	await expect(page.getByText('Downloaded · 4 songs')).toBeVisible({ timeout: 60_000 });
	await page.goto('/library/downloads');
	const album = page.locator('.download-album', { hasText: 'Glass Meridian' });
	await expect(album).toBeVisible();
	await album.locator('details summary').click();
	const albumRow = album.locator('.track-row', { hasText: 'Paper Orbit' }).first();
	await expect(albumRow).toBeVisible();
	await clickCenterOf(page, await albumRow.locator('.track-title').boundingBox());
	await playing(page);
	await expect(page.locator('.player .title')).toHaveText('Paper Orbit');
});

async function createPlaylist(page: Page, name: string, trackIds: string[]): Promise<string> {
	const result = await page.evaluate(
		async ({ name, trackIds }) => {
			const state = await (await fetch('/api/v1/auth/state')).json();
			const response = await fetch('/api/v1/playlists', {
				method: 'POST',
				headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': state.csrfToken },
				body: JSON.stringify({ name, trackIds, isPublic: false })
			});
			return { status: response.status, body: await response.json().catch(() => null) };
		},
		{ name, trackIds }
	);
	expect(result.status, JSON.stringify(result.body)).toBe(201);
	return (result.body as { id: string }).id;
}

test('tapping a suggestion previews it and Add still adds', async ({ page }) => {
	await page.setViewportSize({ width: 1440, height: 900 });
	await signIn(page);
	const name = `Context Suggest ${Date.now()}`;
	const id = await createPlaylist(page, name, ['trk-101', 'trk-102']);
	await page.goto(`/playlist/${id}`);
	await expect(page.getByRole('heading', { level: 1, name })).toBeVisible();

	const section = page.locator('section.suggestions');
	await section.getByRole('button', { name: 'Suggested songs' }).click();
	const rows = section.locator('.item');
	await expect(rows.first()).toBeVisible();
	const titles = (await rows.locator('.title').allTextContents()).map((title) => title.trim());
	expect(titles.length).toBeGreaterThan(1);

	// A tap on the row's title text previews that suggestion.
	await clickCenterOf(page, await rows.first().locator('.title').boundingBox());
	await playing(page);
	await expect(page.locator('.player .title')).toHaveText(titles[0]);

	// Add on another row still commits that row, without playing it instead.
	await rows.nth(1).getByRole('button', { name: /^Add / }).click();
	await expect(rows.nth(1).getByRole('button', { name: `${titles[1]} added` })).toBeDisabled();
	await expect(page.locator('.playlist-row', { hasText: titles[1] })).toHaveCount(1);
	await expect(page.locator('.player .title')).toHaveText(titles[0]);
});
