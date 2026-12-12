// The four small UX gaps: a downloaded song's heart on Now Playing (online
// it enriches to the server's favorite state; offline it stays present and
// usable through the offline-like queue), an album-less song's cover via
// the track art route, the Home Continue cover as a play/pause button, and
// the sidebar play buttons staying visible on coarse pointers at desktop
// width while fine pointers keep the hover/focus reveal.
import { expect, test, type Page } from '@playwright/test';
import { e2ePassword, e2eUsername, isComposed } from './e2e-env.ts';

test.skip(isComposed, 'Requires the fixture app (downloads, touch emulation).');

async function signIn(page: Page): Promise<void> {
	await page.goto('/setup');
	const button = page.getByRole('button', { name: 'Sign in' });
	await button.waitFor({ state: 'visible' });
	await page.getByLabel('Username').fill(e2eUsername);
	await page.getByLabel('Password').fill(e2ePassword);
	await button.click();
	await page.waitForURL('/');
	await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
	await expect(page.locator('#music-boot')).toHaveCount(0);
}

const playing = (page: Page) =>
	expect.poll(() => page.evaluate(() => !document.querySelector('audio')?.paused), {
		timeout: 15_000
	});

const paused = (page: Page) =>
	expect.poll(() => page.evaluate(() => document.querySelector('audio')?.paused), {
		timeout: 15_000
	});

async function createPlaylist(page: Page, name: string, trackIds: string[]): Promise<void> {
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
}

/** Like a seed track through the API so Liked Songs is never empty mid-run. */
async function likeTrack(page: Page, trackId: string): Promise<void> {
	const status = await page.evaluate(async (id) => {
		const state = await (await fetch('/api/v1/auth/state')).json();
		const response = await fetch(`/api/v1/tracks/${id}/favorite`, {
			method: 'PUT',
			headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': state.csrfToken }
		});
		await response.text().catch(() => '');
		return response.status;
	}, trackId);
	expect(status).toBe(200);
}

function expect44(box: { width: number; height: number } | null): void {
	expect(box, 'a bounding box').toBeTruthy();
	expect(box!.width).toBeGreaterThanOrEqual(44);
	expect(box!.height).toBeGreaterThanOrEqual(44);
}

test('a downloaded song shows its heart on Now Playing, enriched online and usable offline', async ({
	page,
	context
}) => {
	test.setTimeout(180_000);
	await page.setViewportSize({ width: 390, height: 844 });
	await signIn(page);
	await page.goto('/album/alb-1');
	await page.getByRole('button', { name: 'Download album' }).click();
	await expect(page.getByText('Downloaded · 4 songs')).toBeVisible({ timeout: 60_000 });

	await page.goto('/library/downloads');
	await expect(page.getByRole('heading', { level: 1, name: 'Downloads' })).toBeVisible();
	const album = page.locator('.download-album', { hasText: 'Glass Meridian' });
	await expect(album).toBeVisible();
	await album.getByRole('button', { name: 'Play', exact: true }).click();
	await expect(page.locator('.player .title')).toHaveText('Glass Meridian');
	await playing(page);

	await page.locator('.player .meta').click();
	await page.waitForURL('**/now-playing');
	await expect(page.locator('.now .title-frame h2')).toHaveText('Glass Meridian');

	// trk-101 is a Demo A favorite in the seed. The downloaded queue item
	// starts from a thin manifest song (favorite unknown); online the
	// enrichment replaces it with the full read, so the heart ends up
	// pressed — and enabled.
	const heart = page.locator('.now .transport .heart');
	await expect(heart).toBeVisible();
	await expect.poll(() => heart.getAttribute('aria-pressed'), { timeout: 15_000 }).toBe('true');
	await expect(heart).toBeEnabled();
	await expect(heart).toHaveAttribute('aria-label', 'Remove from Liked Songs');

	// Offline the same heart stays present, pressed and enabled: a tap
	// queues the like change on this device and syncs when back online
	// (the favorites store's offline queue), so it is never disabled
	// with a "connect to change" state.
	await context.setOffline(true);
	await expect(heart).toBeVisible();
	await expect(heart).toBeEnabled();
	await expect(heart).toHaveAttribute('aria-pressed', 'true');
	await expect(heart).toHaveAttribute('aria-label', 'Remove from Liked Songs');
	await context.setOffline(false);
	await expect(heart).toBeEnabled();
});

test('an album-less song gets its cover from the track art route', async ({ page }) => {
	test.setTimeout(120_000);
	await page.emulateMedia({ colorScheme: 'dark' });
	await page.setViewportSize({ width: 390, height: 844 });
	await signIn(page);

	// A solid blue cover served only for the track id: if the client asks
	// for the album art (or nothing) the request never happens.
	const covers = await page.evaluate(() => {
		const canvas = document.createElement('canvas');
		canvas.width = canvas.height = 4;
		const context = canvas.getContext('2d')!;
		context.fillStyle = '#2846c0';
		context.fillRect(0, 0, 4, 4);
		return canvas.toDataURL().split(',')[1];
	});
	const trackArtRequests: string[] = [];
	await page.route('**/api/v1/art/trk-104*', async (route) => {
		trackArtRequests.push(route.request().url());
		await route.fulfill({
			contentType: 'image/png',
			body: Buffer.from(covers, 'base64')
		});
	});
	await page.route('**/api/v1/albums/alb-1', async (route) => {
		const response = await route.fetch();
		const album = await response.json();
		album.tracks[3].album = null;
		await route.fulfill({ response, json: album });
	});

	await page.goto('/album/alb-1');
	await page
		.getByRole('group', { name: 'Album actions' })
		.getByRole('button', { name: 'Play', exact: true })
		.click();
	await page.locator('.player .meta').click();
	await page.waitForURL('**/now-playing');
	const next = page.getByRole('button', { name: 'Next', exact: true });
	await next.click();
	await next.click();
	await next.click();
	await expect(page.locator('.now .title-frame h2')).toHaveText('Meridian Reprise');

	await expect(page.locator('.now .art .artwork img.loaded')).toBeVisible();
	expect(trackArtRequests.length).toBeGreaterThan(0);
	expect(trackArtRequests[0]).toContain('/api/v1/art/trk-104');
	const backdrop = page.locator('.art-ambient');
	await expect
		.poll(() =>
			backdrop.evaluate((element) =>
				getComputedStyle(element).getPropertyValue('--music-cover-tone').trim()
			)
		)
		.not.toBe('rgb(20, 20, 20)');
});

test('the Home Continue cover resumes and pauses like the Resume button', async ({ page }) => {
	test.setTimeout(120_000);
	await page.setViewportSize({ width: 1280, height: 900 });
	await signIn(page);
	await page.goto('/');
	const hero = page.getByRole('region', { name: 'Continue listening' });
	await expect(hero).toBeVisible();
	const title = (await hero.locator('.hero-line').innerText()).trim();
	expect(title).not.toBe('');

	const cover = hero.getByRole('button', { name: `Resume ${title}` });
	await expect(cover).toBeVisible();
	expect44(await cover.boundingBox());
	const box = await cover.boundingBox();
	expect(Math.abs(box!.width - box!.height)).toBeLessThan(1.5);

	await cover.click();
	await playing(page);
	const pauseCover = hero.getByRole('button', { name: 'Pause', exact: true });
	await expect(pauseCover).toBeVisible();

	await pauseCover.click();
	await paused(page);
	await expect(hero.getByRole('button', { name: `Resume ${title}` })).toBeVisible();
});

test.describe('sidebar play buttons on coarse pointers at desktop width', () => {
	test.use({
		viewport: { width: 1280, height: 800 },
		hasTouch: true,
		isMobile: true,
		deviceScaleFactor: 1
	});

	test('playlist and Liked Songs play targets are visible without hover', async ({ page }) => {
		test.setTimeout(120_000);
		await signIn(page);
		expect(
			await page.evaluate(() => ({
				hover: matchMedia('(hover: hover)').matches,
				fine: matchMedia('(pointer: fine)').matches,
				coarse: matchMedia('(pointer: coarse)').matches
			}))
		).toEqual({ hover: false, fine: false, coarse: true });
		const name = `Gap Mix ${Date.now()}`;
		await createPlaylist(page, name, ['trk-101', 'trk-103']);
		await likeTrack(page, 'trk-105');
		await page.reload();
		await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();

		const row = page.locator('.sidebar-scroll .playlists .row', { hasText: name });
		await expect(row).toBeVisible();
		const rowPlay = row.getByRole('button', { name: `Play ${name}` });
		expect44(await rowPlay.boundingBox());
		await expect(rowPlay).toHaveCSS('opacity', '1');

		const likedPlay = page.locator('nav.app-nav .liked-wrap').getByRole('button', {
			name: 'Play Liked Songs'
		});
		await expect(likedPlay).toBeVisible();
		expect44(await likedPlay.boundingBox());
		await expect(likedPlay).toHaveCSS('opacity', '1');
	});
});

test('sidebar play buttons keep the hover/focus reveal for fine pointers', async ({ page }) => {
	test.setTimeout(120_000);
	await page.setViewportSize({ width: 1280, height: 900 });
	await signIn(page);
	expect(
		await page.evaluate(() => ({
			hover: matchMedia('(hover: hover)').matches,
			fine: matchMedia('(pointer: fine)').matches
		}))
	).toEqual({ hover: true, fine: true });
	const name = `Gap Fine ${Date.now()}`;
	await createPlaylist(page, name, ['trk-101', 'trk-103']);
	await likeTrack(page, 'trk-105');
	await page.reload();
	await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();

	const row = page.locator('.sidebar-scroll .playlists .row', { hasText: name });
	await expect(row).toBeVisible();
	const rowPlay = row.getByRole('button', { name: `Play ${name}` });
	expect44(await rowPlay.boundingBox());
	await expect(rowPlay).toHaveCSS('opacity', '0');
	await row.hover();
	await expect(rowPlay).toHaveCSS('opacity', '1');

	const likedPlay = page.locator('nav.app-nav .liked-wrap').getByRole('button', {
		name: 'Play Liked Songs'
	});
	await expect(likedPlay).toBeVisible();
	expect44(await likedPlay.boundingBox());
	await expect(likedPlay).toHaveCSS('opacity', '0');
	await likedPlay.focus();
	await expect(likedPlay).toHaveCSS('opacity', '1');
});
