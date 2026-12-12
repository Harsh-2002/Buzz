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

// Searching is for finding something to hear: a tap on a result plays it, or
// at least offers play on the spot, instead of opening a page that asks again.
test('tapping a song result anywhere on its row plays it', async ({ page }) => {
	await page.setViewportSize({ width: 390, height: 844 });
	await signIn(page);
	await page.goto('/search?q=glass&type=songs');
	await expect(page.locator('#music-boot')).toHaveCount(0);
	const row = page.locator('.track-row').first();
	await expect(row).toBeVisible();
	const title = (await row.locator('.title-label').innerText()).trim();

	// A real tap on the title text, not on the small play icon: the whole row plays.
	const at = (await row.locator('.title-label').boundingBox())!;
	await page.mouse.click(at.x + at.width / 2, at.y + at.height / 2);
	await playing(page);
	await expect(page.locator('.player .title')).toHaveText(title);
	await expect(page).toHaveURL(/\/search\?/);

	// Pause, then: the heart still likes and the artist link still opens the
	// artist; neither starts playback.
	await page.locator('.player').getByRole('button', { name: 'Pause', exact: true }).click();
	await expect.poll(() => page.evaluate(() => document.querySelector('audio')?.paused)).toBe(true);
	const heart = row.locator('.heart');
	const wasLiked = (await heart.getAttribute('aria-pressed')) === 'true';
	await heart.click();
	await expect(heart).toHaveAttribute('aria-pressed', wasLiked ? 'false' : 'true');
	await page.waitForTimeout(500);
	expect(await page.evaluate(() => document.querySelector('audio')?.paused)).toBe(true);
	// Put the heart back: the fixture account is shared by other specs.
	await heart.click();
	await expect(heart).toHaveAttribute('aria-pressed', wasLiked ? 'true' : 'false');
	await row.locator('.artist-link').click();
	await expect(page).toHaveURL(/\/artist\//);
});

test('an album result plays from its cover without opening the album', async ({ page }) => {
	await page.setViewportSize({ width: 390, height: 844 });
	await signIn(page);
	await page.goto('/search?q=glass&type=albums');
	await expect(page.locator('#music-boot')).toHaveCount(0);
	const card = page.locator('.album-card-wrap').first();
	await expect(card).toBeVisible();
	const name = (await card.locator('.title').innerText()).trim();

	const badge = card.getByRole('button', { name: `Play ${name}` });
	const box = await badge.boundingBox();
	expect(box!.width).toBeGreaterThanOrEqual(44);
	expect(box!.height).toBeGreaterThanOrEqual(44);
	await badge.click();
	await playing(page);
	await expect(page).toHaveURL(/\/search\?/);

	// The card itself still opens the album.
	await card.locator('a.album-card').click();
	await expect(page).toHaveURL(/\/album\//);
});

test('the album top result has its own play button', async ({ page }) => {
	await page.setViewportSize({ width: 390, height: 844 });
	await signIn(page);
	await page.goto('/search?q=glass%20meridian');
	await expect(page.locator('#music-boot')).toHaveCount(0);
	const wrap = page.locator('.top-wrap');
	test.skip((await wrap.count()) === 0, 'The fixture ranks a song first for this query.');
	const play = wrap.getByRole('button', { name: /^Play / });
	const box = await play.boundingBox();
	expect(box!.height).toBeGreaterThanOrEqual(44);
	await play.click();
	await playing(page);
	await expect(page).toHaveURL(/\/search/);
});
