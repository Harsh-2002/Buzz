import { expect, test, type Locator, type Page } from '@playwright/test';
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

async function expectPlayBadge(scope: Locator, name: string): Promise<void> {
	const badge = scope.getByRole('button', { name: `Play ${name}` });
	await expect(badge).toBeVisible();
	const box = await badge.boundingBox();
	expect(box, 'play badge has a box').not.toBeNull();
	expect(box!.width).toBeGreaterThanOrEqual(44);
	expect(box!.height).toBeGreaterThanOrEqual(44);
}

test('a library artist card plays from its cover and the card still opens the artist', async ({
	page
}) => {
	await page.setViewportSize({ width: 390, height: 844 });
	await signIn(page);
	await page.goto('/library/artists');
	await expect(page.locator('#music-boot')).toHaveCount(0);
	const card = page.locator('.artist-card-wrap').first();
	await expect(card).toBeVisible();
	const name = (await card.locator('.title').innerText()).trim();
	const before = page.url();

	await expectPlayBadge(card, name);
	await card.getByRole('button', { name: `Play ${name}` }).click();
	await playing(page);
	expect(page.url()).toBe(before);

	await card.locator('a.artist-card').click();
	await expect(page).toHaveURL(/\/artist\//);
});

test('a library genre card plays from its cover and the card still opens the genre', async ({
	page
}) => {
	await page.setViewportSize({ width: 390, height: 844 });
	await signIn(page);
	await page.goto('/library/genres');
	await expect(page.locator('#music-boot')).toHaveCount(0);
	const card = page.locator('.genre-card-wrap').first();
	await expect(card).toBeVisible();
	const name = (await card.locator('.title').innerText()).trim();
	const before = page.url();

	await expectPlayBadge(card, name);
	await card.getByRole('button', { name: `Play ${name}` }).click();
	await playing(page);
	expect(page.url()).toBe(before);

	await card.locator('a.genre-card').click();
	await expect(page).toHaveURL(/\/genre\//);
});

test('a search artist card plays from its cover and the card still opens the artist', async ({
	page
}) => {
	await page.setViewportSize({ width: 390, height: 844 });
	await signIn(page);
	await page.goto('/search?q=aster&type=artists');
	await expect(page.locator('#music-boot')).toHaveCount(0);
	const card = page.locator('.artist-card-wrap').first();
	await expect(card).toBeVisible();
	const name = (await card.locator('.title').innerText()).trim();
	const before = page.url();

	await expectPlayBadge(card, name);
	await card.getByRole('button', { name: `Play ${name}` }).click();
	await playing(page);
	expect(page.url()).toBe(before);

	await card.locator('a.artist-card').click();
	await expect(page).toHaveURL(/\/artist\//);
});

test('a search genre card plays from its cover and the card still opens the genre', async ({
	page
}) => {
	await page.setViewportSize({ width: 390, height: 844 });
	await signIn(page);
	await page.goto('/search?q=ambient&type=genres');
	await expect(page.locator('#music-boot')).toHaveCount(0);
	const card = page.locator('.genre-card-wrap').first();
	await expect(card).toBeVisible();
	const name = (await card.locator('.title').innerText()).trim();
	const before = page.url();

	await expectPlayBadge(card, name);
	await card.getByRole('button', { name: `Play ${name}` }).click();
	await playing(page);
	expect(page.url()).toBe(before);

	await card.locator('a.genre-card').click();
	await expect(page).toHaveURL(/\/genre\//);
});

test('the artist top result plays from its badge and the card still opens the artist', async ({
	page
}) => {
	await page.setViewportSize({ width: 390, height: 844 });
	await signIn(page);
	await page.goto('/search?q=Aster%20Vale');
	await expect(page.locator('#music-boot')).toHaveCount(0);
	const wrap = page.locator('.top-wrap');
	await expect(wrap).toBeVisible();
	await expect(wrap.locator('.top-title')).toHaveText('Aster Vale');
	const before = page.url();

	await expectPlayBadge(wrap, 'Aster Vale');
	await wrap.getByRole('button', { name: 'Play Aster Vale' }).click();
	await playing(page);
	expect(page.url()).toBe(before);

	await wrap.locator('a.top-result').click();
	await expect(page).toHaveURL(/\/artist\/art-1/);
});

test('the genre top result plays from its badge and the card still opens the genre', async ({
	page
}) => {
	await page.setViewportSize({ width: 390, height: 844 });
	await signIn(page);
	// The fixture ranks an artist above a genre for an exact genre name (the
	// artist carries the same genre), so feed the overview a genre top result
	// with the real seed genre; playing it still loads through the fixture.
	await page.route('**/api/v1/search*', async (route) => {
		if (new URL(route.request().url()).pathname !== '/api/v1/search') {
			await route.continue();
			return;
		}
		await route.fulfill({
			status: 200,
			headers: { 'Content-Type': 'application/json' },
			body: JSON.stringify({
				query: 'Ambient Pop',
				partial: false,
				groups: {
					top: {
						type: 'genre',
						id: 'gen-1',
						title: 'Ambient Pop',
						subtitle: '2 albums',
						artUrl: null
					},
					songs: [],
					albums: [],
					artists: [],
					genres: [{ id: 'gen-1', name: 'Ambient Pop', albumCount: 2, trackCount: 8 }]
				}
			})
		});
	});
	await page.goto('/search?q=Ambient%20Pop');
	await expect(page.locator('#music-boot')).toHaveCount(0);
	const wrap = page.locator('.top-wrap');
	await expect(wrap).toBeVisible();
	await expect(wrap.locator('.top-title')).toHaveText('Ambient Pop');
	const before = page.url();

	await expectPlayBadge(wrap, 'Ambient Pop');
	await wrap.getByRole('button', { name: 'Play Ambient Pop' }).click();
	await playing(page);
	expect(page.url()).toBe(before);

	await wrap.locator('a.top-result').click();
	await expect(page).toHaveURL(/\/genre\/gen-1/);
});

test('a Home genre shelf card plays from its cover and the card still opens the genre', async ({
	page
}) => {
	await page.setViewportSize({ width: 390, height: 844 });
	await signIn(page);
	await page.goto('/');
	await expect(page.locator('#music-boot')).toHaveCount(0);
	const card = page
		.locator('.card-wrap', { has: page.locator('a.media-card[href^="/genre/"]') })
		.first();
	await expect(card).toBeVisible();
	const name = (await card.locator('.title').innerText()).trim();
	const before = page.url();

	await expectPlayBadge(card, name);
	await card.getByRole('button', { name: `Play ${name}` }).click();
	await playing(page);
	expect(page.url()).toBe(before);

	await card.locator('a.media-card').click();
	await expect(page).toHaveURL(/\/genre\//);
});

test('a Home artist shelf card plays from its cover and the card still opens the artist', async ({
	page
}) => {
	await page.setViewportSize({ width: 390, height: 844 });
	await signIn(page);
	// The fixture Home has no artist-type shelf, so serve one built from the
	// real seed artists; playing still loads through the fixture catalog.
	await page.route('**/api/v1/home*', async (route) => {
		if (new URL(route.request().url()).pathname !== '/api/v1/home') {
			await route.continue();
			return;
		}
		const item = (id: string, title: string, subtitle: string) => ({
			type: 'artist',
			id,
			title,
			subtitle,
			artUrl: null
		});
		await route.fulfill({
			status: 200,
			headers: { 'Content-Type': 'application/json' },
			body: JSON.stringify({
				generatedAt: new Date().toISOString(),
				revision: 'quick-play-test',
				continue: null,
				shelves: [
					{
						id: 'your-top-artists',
						kind: 'top_artists',
						title: 'Your top artists',
						reason: null,
						signals: [],
						dismissible: false,
						seeAll: '/library/artists',
						items: [
							item('art-1', 'Aster Vale', '1 album'),
							item('art-2', 'Brine Harbor', '1 album'),
							item('art-3', 'Cinder Lantern', '1 album'),
							item('art-4', 'Dove Static', '1 album')
						]
					}
				],
				fallback: { label: 'All albums', href: '/library/albums' }
			})
		});
	});
	await page.goto('/');
	await expect(page.locator('#music-boot')).toHaveCount(0);
	const card = page
		.locator('.card-wrap', { has: page.locator('a.media-card[href^="/artist/"]') })
		.first();
	await expect(card).toBeVisible();
	await expect(card.locator('.title')).toHaveText('Aster Vale');
	const before = page.url();

	await expectPlayBadge(card, 'Aster Vale');
	await card.getByRole('button', { name: 'Play Aster Vale' }).click();
	await playing(page);
	expect(page.url()).toBe(before);

	await card.locator('a.media-card').click();
	await expect(page).toHaveURL(/\/artist\/art-1/);
});
