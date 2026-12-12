import { expect, test, type Page } from '@playwright/test';
import { e2ePassword, e2eUsername, isComposed } from './e2e-env.ts';

test.skip(isComposed, 'Playlist quick-play writes through the fixture app.');

let sequence = 0;

function unique(prefix: string): string {
	sequence += 1;
	return `${prefix} ${sequence}`;
}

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

// Tapping a playlist should hear it, not open a page that asks again: the
// cover badge plays in place; the card itself still opens the playlist.
test('the playlist card badge plays without opening the playlist', async ({ page }) => {
	await page.setViewportSize({ width: 390, height: 844 });
	await signIn(page);
	const name = unique('Badge Mix');
	await createPlaylist(page, name, ['trk-101', 'trk-102']);
	await page.goto('/library/playlists');
	await expect(page.locator('#music-boot')).toHaveCount(0);

	const card = page.locator('.playlist-card-wrap', { hasText: name });
	await expect(card).toBeVisible();
	const badge = card.getByRole('button', { name: `Play ${name}` });
	expect44(await badge.boundingBox());
	await badge.click();
	await playing(page);
	await expect(page).toHaveURL(/\/library\/playlists$/);

	await card.locator('a.playlist-card').click();
	await expect(page).toHaveURL(/\/playlist\/pl-/);
});

// The desktop sidebar row offers the same one-tap play, revealed on hover or
// keyboard focus; the row itself still navigates.
test('the sidebar playlist row plays on focus and still navigates', async ({ page }) => {
	await page.setViewportSize({ width: 1280, height: 900 });
	await signIn(page);
	const name = unique('Sidebar Mix');
	await createPlaylist(page, name, ['trk-101', 'trk-103']);
	await page.reload();
	await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();

	const row = page.locator('.sidebar-scroll .playlists .row', { hasText: name });
	await expect(row).toBeVisible();
	const play = row.getByRole('button', { name: `Play ${name}` });
	expect44(await play.boundingBox());
	await expect(play).toHaveCSS('opacity', '0');

	// Keyboard focus reveals the button, then Enter plays from the sidebar.
	await play.focus();
	await expect(play).toHaveCSS('opacity', '1');
	await page.keyboard.press('Enter');
	await playing(page);
	await expect(page).toHaveURL(/\/$/);

	await row.locator('.row-link').click();
	await expect(page).toHaveURL(/\/playlist\/pl-/);
});

test('the playlist menu plays as its first item', async ({ page }) => {
	await page.setViewportSize({ width: 1280, height: 900 });
	await signIn(page);
	const name = unique('Menu Mix');
	await createPlaylist(page, name, ['trk-102']);
	await page.reload();
	await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();

	const row = page.locator('.sidebar-scroll .playlists .row', { hasText: name });
	await expect(row).toBeVisible();
	await row.locator('.actions button').click();
	const menu = page.getByRole('menu', { name: `Actions for ${name}` });
	await expect(menu).toBeVisible();
	const first = menu.getByRole('menuitem').first();
	await expect(first).toHaveText('Play');
	await first.click();
	await playing(page);
	await expect(page).toHaveURL(/\/$/);
});

// Liked Songs gets the same treatment on its card: play in place, or open it.
test('the Liked Songs card plays without opening Liked Songs', async ({ page }) => {
	await page.setViewportSize({ width: 390, height: 844 });
	await signIn(page);
	await likeTrack(page, 'trk-101');
	await page.goto('/library/playlists');
	await expect(page.locator('#music-boot')).toHaveCount(0);

	const card = page.locator('.liked-card');
	await expect(card).toBeVisible();
	const play = card.getByRole('button', { name: 'Play Liked Songs' });
	expect44(await play.boundingBox());
	await play.click();
	await playing(page);
	await expect(page).toHaveURL(/\/library\/playlists$/);

	await card.locator('a.liked-main').click();
	await expect(page).toHaveURL(/\/library\/liked$/);
});

test('the sidebar Liked Songs row plays without opening the page', async ({ page }) => {
	await page.setViewportSize({ width: 1280, height: 900 });
	await signIn(page);
	await likeTrack(page, 'trk-105');

	const nav = page.locator('nav.app-nav');
	const wrap = nav.locator('.liked-wrap');
	await expect(wrap).toBeVisible();
	const play = wrap.getByRole('button', { name: 'Play Liked Songs' });
	expect44(await play.boundingBox());
	await expect(play).toHaveCSS('opacity', '0');
	await play.focus();
	await expect(play).toHaveCSS('opacity', '1');
	await page.keyboard.press('Enter');
	await playing(page);
	await expect(page).toHaveURL(/\/$/);

	await nav.locator('a.liked').click();
	await expect(page).toHaveURL(/\/library\/liked$/);
});
