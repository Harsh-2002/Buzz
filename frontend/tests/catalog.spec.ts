import { expect, test, type Page } from '@playwright/test';
import {
	e2ePassword,
	e2eSecondPassword,
	e2eSecondUsername,
	e2eUsername,
	isComposed
} from './e2e-env.ts';
import type { AlbumSummary, ArtistSummary, GenreSummary, Track } from '../src/lib/api/types.ts';

const PAGE_SIZE = 100;
const syncedAt = '2026-12-08T10:00:00Z';

function album(index: number): AlbumSummary {
	return {
		id: `syn-alb-${index}`,
		title: `Synthetic Album ${String(index).padStart(3, '0')}`,
		artist: { id: 'art-syn', name: 'Synthetic Artist' },
		year: 2000 + (index % 20),
		genres: [],
		trackCount: 1,
		durationMs: 180_000,
		favorite: false,
		artUrl: null,
		addedAt: syncedAt,
		played: false,
		playCount: 0
	};
}

function track(index: number): Track {
	return {
		id: `syn-trk-${index}`,
		title: `Synthetic Song ${String(index).padStart(3, '0')}`,
		artist: { id: 'art-syn', name: 'Synthetic Artist' },
		album: null,
		discNumber: 1,
		trackNumber: index,
		durationMs: 180_000,
		genres: [],
		favorite: false,
		played: false,
		playCount: 0,
		lastPlayedAt: null,
		addedAt: syncedAt
	};
}

function artist(index: number): ArtistSummary {
	return {
		id: `syn-art-${index}`,
		name: `Synthetic Artist ${String(index).padStart(3, '0')}`,
		albumCount: 1,
		trackCount: 1,
		genres: [],
		artUrl: null
	};
}

function genre(index: number): GenreSummary {
	return {
		id: `syn-gen-${index}`,
		name: `Synthetic Genre ${String(index).padStart(3, '0')}`,
		albumCount: 1,
		trackCount: 1
	};
}

function makeItems(count: number, factory: (index: number) => unknown): unknown[] {
	return Array.from({ length: count }, (_, index) => factory(index + 1));
}

async function mockList(page: Page, endpoint: string, items: unknown[]): Promise<void> {
	await page.route(`**/api/v1/${endpoint}*`, async (route) => {
		const url = new URL(route.request().url());
		if (url.pathname !== `/api/v1/${endpoint}`) {
			await route.continue();
			return;
		}
		const offset = Number(url.searchParams.get('offset') ?? 0);
		const limit = Math.min(Number(url.searchParams.get('limit') ?? 60), PAGE_SIZE);
		await route.fulfill({
			status: 200,
			headers: { 'Content-Type': 'application/json' },
			body: JSON.stringify({
				items: items.slice(offset, offset + limit),
				offset,
				limit,
				total: items.length,
				hasMore: offset + limit < items.length,
				syncedAt
			})
		});
	});
}

async function signIn(page: Page, username = e2eUsername, password = e2ePassword): Promise<void> {
	await page.goto('/setup');
	const button = page.getByRole('button', { name: 'Sign in' });
	await button.waitFor({ state: 'visible' });
	await page.getByLabel('Username').fill(username);
	await page.getByLabel('Password').fill(password);
	await button.click();
	await page.waitForURL('/');
	await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
	// The one splash hands focus to the heading when it leaves.
	await expect(page.locator('#music-boot')).toHaveCount(0);
}

async function signOut(page: Page): Promise<void> {
	await page.goto('/settings');
	await page.getByRole('button', { name: 'Sign out' }).click();
	await page.waitForURL('/setup');
}

async function waitForAppBoot(page: Page): Promise<void> {
	await expect(page.locator('#music-boot')).toHaveCount(0);
	await expect(page.locator('#svelte-root')).not.toHaveAttribute('inert', '');
	await page.evaluate(
		() =>
			new Promise<void>((resolve) => {
				requestAnimationFrame(() => requestAnimationFrame(() => resolve()));
			})
	);
}

interface CatalogCase {
	name: string;
	path: string;
	endpoint: string;
	items: unknown[];
	selector: string;
	navigation: string;
	expectedOnSecondPage: number;
	firstTitle: string;
}

const catalogCases: CatalogCase[] = [
	{
		name: 'albums',
		path: '/library/albums',
		endpoint: 'albums',
		items: makeItems(145, album),
		selector: '.album-card',
		navigation: 'Album pages',
		expectedOnSecondPage: 45,
		firstTitle: 'Synthetic Album 101'
	},
	{
		name: 'songs',
		path: '/library/songs',
		endpoint: 'tracks',
		items: makeItems(145, track),
		selector: '.track-row',
		navigation: 'Song pages',
		expectedOnSecondPage: 45,
		firstTitle: 'Synthetic Song 101'
	},
	{
		name: 'liked songs',
		path: '/library/liked',
		endpoint: 'tracks',
		items: makeItems(145, track),
		selector: '.track-row',
		navigation: 'Liked song pages',
		expectedOnSecondPage: 45,
		firstTitle: 'Synthetic Song 101'
	},
	{
		name: 'artists',
		path: '/library/artists',
		endpoint: 'artists',
		items: makeItems(145, artist),
		selector: '.artist-card',
		navigation: 'Artist pages',
		expectedOnSecondPage: 45,
		firstTitle: 'Synthetic Artist 101'
	},
	{
		name: 'genres',
		path: '/library/genres',
		endpoint: 'genres',
		items: makeItems(145, genre),
		selector: '.genre-card',
		navigation: 'Genre pages',
		expectedOnSecondPage: 45,
		firstTitle: 'Synthetic Genre 101'
	}
];

for (const catalog of catalogCases) {
	test(`paginates ${catalog.name} past the first 100`, async ({ page }) => {
		test.skip(isComposed, 'Synthesized catalog is fixture-only.');
		await signIn(page);
		await mockList(page, catalog.endpoint, catalog.items);

		await page.goto(catalog.path);
		await expect(page.locator(catalog.selector)).toHaveCount(PAGE_SIZE);

		const pager = page.getByRole('navigation', { name: catalog.navigation });
		await expect(pager).toBeVisible();
		await expect(pager).toContainText('Page 1 of 2');
		await expect(pager.getByRole('link', { name: 'Previous page' })).toHaveCount(0);

		await pager.getByRole('link', { name: 'Next page' }).click();
		await expect(page).toHaveURL(/[?&]page=2/);
		await expect(page.locator(catalog.selector)).toHaveCount(
			catalog.expectedOnSecondPage
		);
		await expect(page.locator(catalog.selector).first()).toContainText(catalog.firstTitle);
		await expect(page.getByRole('navigation', { name: catalog.navigation })).toContainText(
			'Page 2 of 2'
		);
		await expect(
			page
				.getByRole('navigation', { name: catalog.navigation })
				.getByRole('link', { name: 'Next page' })
		).toHaveCount(0);

		await page.goBack();
		await expect(page.locator(catalog.selector)).toHaveCount(PAGE_SIZE);
		expect(new URL(page.url()).searchParams.get('page')).toBeNull();
	});
}

test('album sorting returns to the first page', async ({ page }) => {
	test.skip(isComposed, 'Synthesized catalog is fixture-only.');
	await signIn(page);
	await mockList(page, 'albums', makeItems(145, album));

	await page.goto('/library/albums?sort=title&order=asc&page=2');
	await expect(page.locator('.album-card')).toHaveCount(45);

	await page.getByLabel('Sort albums').selectOption('added:desc');
	await expect(page).toHaveURL(/sort=added/);
	await expect(page).toHaveURL(/order=desc/);
	expect(new URL(page.url()).searchParams.get('page')).toBeNull();
	await expect(page.locator('.album-card')).toHaveCount(PAGE_SIZE);
});

test('library tabs and headers keep one stable geometry', async ({ page }) => {
	await page.setViewportSize({ width: 390, height: 844 });
	await signIn(page);

	async function settle(): Promise<void> {
		await page.evaluate(
			() =>
				new Promise<void>((resolve) => {
					requestAnimationFrame(() => requestAnimationFrame(() => resolve()));
				})
		);
	}

	const heads: number[] = [];
	const headings: Record<string, string> = {
		'/library/albums': 'Albums',
		'/library/artists': 'Artists',
		'/library/genres': 'Genres',
		'/library/songs': 'Songs',
		'/library/liked': 'Liked Songs'
	};
	for (const path of Object.keys(headings)) {
		await page.goto(path);
		await expect(page.getByRole('heading', { level: 1, name: headings[path] })).toBeVisible();
		await settle();
		heads.push(
			await page.locator('.page-head').evaluate((element) => element.getBoundingClientRect().height)
		);
	}
	expect(Math.max(...heads) - Math.min(...heads)).toBeLessThanOrEqual(1);

	const tabs = page.locator('.library-nav a');
	await expect(tabs).toHaveCount(7);
	for (const tab of await tabs.all()) {
		const box = await tab.boundingBox();
		expect(box).not.toBeNull();
		expect(box!.height).toBeGreaterThanOrEqual(44);
	}
	const likedTab = page.locator('.library-nav').getByRole('link', { name: 'Liked songs', exact: true });
	const downloadsTab = page.locator('.library-nav').getByRole('link', { name: 'Downloads', exact: true });
	for (const tab of [likedTab, downloadsTab]) {
		await expect(tab.locator('svg')).toBeVisible();
		await expect(tab).toHaveText('');
		const box = await tab.boundingBox();
		expect(box).not.toBeNull();
		expect(box!.width).toBeGreaterThanOrEqual(44);
		expect(box!.height).toBeGreaterThanOrEqual(44);
	}

	const rail = page.locator('.library-nav .rail');
	const playlistsTab = page.locator('.library-nav').getByRole('link', { name: 'Playlists', exact: true });
	await playlistsTab.focus();
	await expect(playlistsTab).toBeFocused();
	await page.waitForTimeout(100);
	const playlistsBox = await playlistsTab.boundingBox();
	const playlistsRailBox = await rail.boundingBox();
	expect(playlistsBox).not.toBeNull();
	expect(playlistsRailBox).not.toBeNull();
	expect(playlistsBox!.x).toBeGreaterThanOrEqual(playlistsRailBox!.x - 1);
	expect(playlistsBox!.x + playlistsBox!.width).toBeLessThanOrEqual(
		playlistsRailBox!.x + playlistsRailBox!.width + 1
	);
	const downloads = page.locator('.library-nav').getByRole('link', { name: 'Downloads' });
	await downloads.focus();
	await expect(downloads).toBeFocused();
	await page.waitForTimeout(100);
	const mainNavBox = await page.locator('.library-nav').boundingBox();
	const targetBox = await downloads.boundingBox();
	expect(mainNavBox).not.toBeNull();
	expect(targetBox).not.toBeNull();
	expect(targetBox!.x).toBeGreaterThanOrEqual(mainNavBox!.x - 1);
	expect(targetBox!.x + targetBox!.width).toBeLessThanOrEqual(mainNavBox!.x + mainNavBox!.width + 1);

	await page.setViewportSize({ width: 320, height: 700 });
	for (const path of ['/library/albums', '/library/artists']) {
		await page.goto(path);
		await expect(page.getByRole('heading', { level: 1, name: headings[path] })).toBeVisible();
		await settle();
		heads.push(
			await page.locator('.page-head').evaluate((element) => element.getBoundingClientRect().height)
		);
	}
	expect(Math.max(...heads) - Math.min(...heads)).toBeLessThanOrEqual(1);

	await page.goto('/library/liked');
	await expect(page.getByRole('heading', { level: 1, name: 'Liked Songs' })).toBeVisible();
	await settle();
	const active = page.locator('.library-nav a[aria-current="page"]');
	expect(await active.evaluate((link) => getComputedStyle(link, '::before').content)).toBe('none');
	await expect(active).not.toHaveCSS('background-color', 'rgba(0, 0, 0, 0)');
	const activeBox = await active.boundingBox();
	const navBox = await page.locator('.library-nav').boundingBox();
	expect(activeBox).not.toBeNull();
	expect(navBox).not.toBeNull();
	expect(activeBox!.x).toBeGreaterThanOrEqual(navBox!.x - 1);
	expect(activeBox!.x + activeBox!.width).toBeLessThanOrEqual(navBox!.x + navBox!.width + 1);
});

test('library utility tabs stay icon-only and reachable with large text', async ({ page }) => {
	await page.setViewportSize({ width: 320, height: 568 });
	await signIn(page);
	await page.goto('/library/albums');
	const liked = page.locator('.library-nav').getByRole('link', { name: 'Liked songs', exact: true });
	const downloads = page.locator('.library-nav').getByRole('link', { name: 'Downloads', exact: true });
	const mainLibrary = page
		.getByRole('navigation', { name: 'Main' })
		.getByRole('link', { name: 'Library', exact: true });

	await page.addStyleTag({ content: 'html { font-size: 200%; }' });
	await page.waitForTimeout(100);
	for (const tab of [liked, downloads]) {
		await expect(tab.locator('svg')).toBeVisible();
		await expect(tab).toHaveText('');
		const box = await tab.boundingBox();
		expect(box).not.toBeNull();
		expect(box!.width).toBeGreaterThanOrEqual(44);
		expect(box!.height).toBeGreaterThanOrEqual(44);
	}
	expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(320);

	await liked.click();
	await page.waitForURL('**/library/liked');
	await expect(liked).toHaveAttribute('aria-current', 'page');
	await expect(mainLibrary).toHaveAttribute('aria-current', 'page');
	await expect(liked.locator('path')).toHaveAttribute('fill', 'currentColor');

	await page.goto('/library/downloads');
	await expect(page.getByRole('heading', { level: 1, name: 'Downloads' })).toBeVisible();
	await expect(downloads).toHaveAttribute('aria-current', 'page');
	await expect(mainLibrary).toHaveAttribute('aria-current', 'page');
	await expect(liked.locator('path')).toHaveAttribute('fill', 'none');
});

test('phone album sort keeps keyboard focus inside the control', async ({ page }) => {
	await page.setViewportSize({ width: 390, height: 844 });
	await signIn(page);
	await page.goto('/library/albums');
	await waitForAppBoot(page);
	const sort = page.getByLabel('Sort albums');
	const control = page.locator('.sort');
	const border = await control.evaluate((element) => getComputedStyle(element).borderColor);
	await page.keyboard.press('Tab');
	await sort.focus();
	await expect(sort).toBeFocused();
	await expect(control).toHaveCSS('outline-style', 'none');
	await expect(control).not.toHaveCSS('border-color', border);
});

test('Home, song lists and Downloads fit at 320px with large text and insets', async ({ page }) => {
	await page.setViewportSize({ width: 320, height: 568 });
	await signIn(page);
	for (const path of ['/', '/library/songs', '/library/liked', '/library/downloads']) {
		await page.goto(path);
		await expect(page.getByRole('heading', { level: 1 }).first()).toBeVisible();
		await page.addStyleTag({
			content: 'html { font-size: 200%; --safe-left: 12px; --safe-right: 12px; --safe-bottom: 24px; }'
		});
		expect(await page.evaluate(() => document.documentElement.scrollWidth), path).toBe(320);
	}
});

test('library and search grids use the same column scale', async ({ page }) => {
	await signIn(page);
	await page.setViewportSize({ width: 1440, height: 900 });

	async function columns(selector: string): Promise<number> {
		const value = await page.locator(selector).evaluate((element) => getComputedStyle(element).gridTemplateColumns);
		return value.split(' ').length;
	}

	await page.goto('/library/albums');
	await expect(page.locator('.album-grid')).toBeVisible();
	expect(await columns('.album-grid')).toBe(6);
	await page.goto('/library/artists');
	await expect(page.locator('.artist-grid')).toBeVisible();
	expect(await columns('.artist-grid')).toBe(6);
	await page.goto('/library/genres');
	await expect(page.locator('.genre-grid')).toBeVisible();
	expect(await columns('.genre-grid')).toBe(6);
	await page.goto('/search?q=aster');
	await expect(page.locator('.album-grid')).toBeVisible();
	expect(await columns('.album-grid')).toBe(6);

	await page.setViewportSize({ width: 390, height: 844 });
	await page.goto('/library/albums');
	expect(await columns('.album-grid')).toBe(2);
	await page.goto('/search?q=aster');
	expect(await columns('.album-grid')).toBe(2);
});

const searchCases = [
	{ type: 'songs', endpoint: 'tracks', items: makeItems(130, track), selector: '.track-row' },
	{ type: 'albums', endpoint: 'albums', items: makeItems(130, album), selector: '.album-card' },
	{ type: 'artists', endpoint: 'artists', items: makeItems(130, artist), selector: '.artist-card' },
	{ type: 'genres', endpoint: 'genres', items: makeItems(130, genre), selector: '.genre-card' }
];

for (const scope of searchCases) {
	test(`search scope ${scope.type} reaches results past 100`, async ({ page }) => {
		test.skip(isComposed, 'Synthesized catalog is fixture-only.');
		await signIn(page);
		await mockList(page, scope.endpoint, scope.items);

		await page.goto(`/search?q=synthetic&type=${scope.type}`);
		await expect(page.locator(scope.selector)).toHaveCount(PAGE_SIZE);
		await expect(page.locator('.status')).toContainText('130 results');

		const pager = page.getByRole('navigation', { name: 'Search result pages' });
		await expect(pager).toContainText('Page 1 of 2');
		await pager.getByRole('link', { name: 'Next page' }).click();

		await expect(page).toHaveURL(/[?&]page=2/);
		await expect(page).toHaveURL(new RegExp(`type=${scope.type}`));
		await expect(page.locator(scope.selector)).toHaveCount(30);
		await expect(page.getByRole('navigation', { name: 'Search result pages' })).toContainText(
			'Page 2 of 2'
		);

		if (scope.type === 'songs') {
			await page.locator('.track-row .row-play').first().click();
			await expect(page.locator('.player .title')).toHaveText('Synthetic Song 101');
		}
	});
}

test('search overview keeps scoped paths and plays a top song', async ({ page }) => {
	await signIn(page);

	await page.goto('/search?q=paper');
	const top = page.locator('.top-result');
	await expect(top).toHaveRole('button');
	await expect(top).toContainText('Top result · Play');
	await top.click();
	await expect(page.locator('.player .title')).toContainText('Paper');

	await page.goto('/search?q=glass');
	const albums = page.locator('section', {
		has: page.getByRole('heading', { level: 2, name: 'Albums' })
	});
	await expect(albums.getByRole('link', { name: 'See all' })).toHaveAttribute(
		'href',
		/\/search\?q=glass&type=albums/
	);
	await albums.getByRole('link', { name: 'See all' }).click();
	await expect(page).toHaveURL(/type=albums/);
	await expect(page.getByRole('heading', { level: 1, name: 'Search' })).toBeVisible();
	await expect(page.locator('.album-card', { hasText: 'Glass Meridian' })).toBeVisible();
});

test('a pending debounce does not navigate after leaving search', async ({ page }) => {
	await signIn(page);
	await page.goto('/search?q=glass');

	const input = page.getByLabel('Search your library');
	await input.fill('tidal');
	await page.getByRole('link', { name: 'Home', exact: true }).click();
	await page.waitForURL('/');
	await page.waitForTimeout(500);

	expect(new URL(page.url()).pathname).toBe('/');
	await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
});

test('scope changes use the current input value and a valid type', async ({ page }) => {
	await signIn(page);
	await page.goto('/search?q=glass');

	const input = page.getByLabel('Search your library');
	await input.fill('tidal');
	await page
		.getByRole('navigation', { name: 'Search scope' })
		.getByRole('link', { name: 'Songs', exact: true })
		.click();

	await expect(page).toHaveURL(/q=tidal/);
	await expect(page).toHaveURL(/type=songs/);
	const url = new URL(page.url());
	expect(url.searchParams.get('q')).toBe('tidal');
	expect(url.searchParams.get('type')).toBe('songs');
	expect(page.url()).not.toContain('undefined');
	const results = page.getByRole('region', { name: 'Search results' });
	await expect(results).not.toBeFocused();
	await input.focus();
	await page.keyboard.press('Enter');
	await expect(results).toBeFocused();
	await expect(results).toHaveCSS('outline-style', 'none');
});

test('a late response cannot overwrite newer typed input', async ({ page }) => {
	await signIn(page);
	await page.route('**/api/v1/search*', async (route) => {
		const query = new URL(route.request().url()).searchParams.get('q');
		if (query === 'glass') {
			await new Promise((resolve) => setTimeout(resolve, 1200));
		}
		await route.continue();
	});

	await page.goto('/search?q=start');
	const input = page.getByLabel('Search your library');
	await input.fill('glass');
	await page.waitForTimeout(350);
	await input.fill('tidal');
	await page.locator('h1').click();

	await expect(page).toHaveURL(/q=tidal/, { timeout: 10_000 });
	await page.waitForTimeout(1400);
	await expect(input).toHaveValue('tidal');
	await expect(page.locator('.album-card', { hasText: 'Tidal Notions' })).toBeVisible();
});

test('back and forward restore the search input', async ({ page }) => {
	await signIn(page);
	await page.goto('/search?q=glass');

	const input = page.getByLabel('Search your library');
	await input.fill('tidal');
	await input.press('Enter');
	await expect(page).toHaveURL(/q=tidal/, { timeout: 10_000 });

	await page.goBack();
	await expect(page).toHaveURL(/q=glass/);
	await expect(input).toHaveValue('glass');

	await page.goForward();
	await expect(page).toHaveURL(/q=tidal/);
	await expect(input).toHaveValue('tidal');
});

test('search handles typos in All and every category', async ({ page }) => {
	await signIn(page);
	for (const { query, scope, expected } of [
		{ query: 'coppper rain', scope: 'all', expected: 'Copper Rain' },
		{ query: 'coppper rain', scope: 'songs', expected: 'Copper Rain' },
		{ query: 'glass meridain', scope: 'albums', expected: 'Glass Meridian' },
		{ query: 'atser vale', scope: 'artists', expected: 'Aster Vale' },
		{ query: 'ambinet pop', scope: 'genres', expected: 'Ambient Pop' }
	]) {
		const params = new URLSearchParams({ q: query, type: scope });
		await page.goto(`/search?${params}`);
		await expect(page.getByRole('region', { name: 'Search results' }).getByText(expected, { exact: true }).first()).toBeVisible();
		await expect(page.getByLabel('Search your library')).toHaveValue(query);
	}
});

test('hides scrollbar chrome while Music still scrolls on phone and desktop', async ({ page }) => {
	await signIn(page);
	for (const width of [390, 1440]) {
		await page.setViewportSize({ width, height: 600 });
		await page.goto('/library/songs');
		await expect(page.getByRole('heading', { name: 'Songs', exact: true })).toBeVisible();
		await expect(page.locator('html')).toHaveCSS('scrollbar-width', 'none');
		await expect(page.locator('.track-row').first()).toHaveCSS('scrollbar-width', 'none');
		await page.mouse.move(width / 2, 240);
		await page.mouse.wheel(0, 460);
		await expect.poll(() => page.evaluate(() => window.scrollY)).toBeGreaterThan(0);
		expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(width);
	}
});

test.describe('mobile live search', () => {
	test.use({ viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true });

	test('keeps the focus, caret, and spaces between words across result updates', async ({ page }) => {
		await signIn(page);
		await page.goto('/search');
		await expect(page.locator('#music-boot')).toHaveCount(0);
		const input = page.getByLabel('Search your library');
		await expect(input).not.toBeFocused();
		await input.tap();
		await page.keyboard.type('glass ');
		await expect(page).toHaveURL(/q=glass$/);
		await expect(input).toBeFocused();
		await expect(input).toHaveValue('glass ');
		await page.keyboard.type('meridian');
		await expect(page).toHaveURL(/q=glass\+meridian$/);
		await expect(input).toBeFocused();
		await expect(input).toHaveValue('glass meridian');
		await page.keyboard.press('Home');
		await page.keyboard.press('Shift+ArrowRight');
		await page.keyboard.type('G');
		await expect(page).toHaveURL(/q=Glass\+meridian$/);
		expect(await input.evaluate((field: HTMLInputElement) => field.selectionStart)).toBe(1);
		await page.keyboard.press('Enter');
		await expect(page.getByRole('region', { name: 'Search results' })).toBeFocused();
		await page.getByRole('button', { name: 'Clear search' }).tap();
		await expect(page).toHaveURL('/search');
		await expect(input).toBeFocused();
		await expect(input).toHaveValue('');
	});

	test('returning to the current query supersedes a search that is still loading', async ({ page }) => {
		await signIn(page);
		await page.goto('/search?q=glass');
		let release = () => {};
		const held = new Promise<void>((resolve) => { release = resolve; });
		await page.route('**/api/v1/search?*', async (route) => {
			if (new URL(route.request().url()).searchParams.get('q') === 'tidal') await held;
			await route.continue();
		});
		const input = page.getByLabel('Search your library');
		const started = page.waitForRequest((request) => new URL(request.url()).searchParams.get('q') === 'tidal');
		try {
			await input.fill('tidal');
			await started;
			await input.fill('glass');
			await expect(page.getByRole('region', { name: 'Search results' })).toHaveAttribute('aria-busy', 'false');
			const finished = page.waitForResponse((response) => new URL(response.url()).searchParams.get('q') === 'tidal');
			release();
			await finished;
			await expect(page).toHaveURL('/search?q=glass');
			await expect(input).toHaveValue('glass');
			await expect(input).toBeFocused();
		} finally {
			release();
		}
	});
});

test('focused search results stay clear of the sticky search form', async ({ page }) => {
	test.skip(isComposed, 'Synthesized catalog is fixture-only.');
	await signIn(page);
	await mockList(page, 'tracks', makeItems(120, track));

	for (const scenario of [
		{ width: 390, zoom: false },
		{ width: 320, zoom: false },
		{ width: 320, zoom: true }
	]) {
		await page.setViewportSize({ width: scenario.width, height: 600 });
		await page.goto('/search?q=synthetic&type=songs');
		await expect(page.locator('#music-boot')).toHaveCount(0);
		if (scenario.zoom) {
			await page.addStyleTag({ content: 'html { font-size: 200% !important; }' });
		}
		await expect(page.locator('.track-row')).toHaveCount(PAGE_SIZE);
		await page.evaluate(() => window.scrollTo(0, document.body.scrollHeight));

		const firstTitle = page.locator('.track-row .row-play').first();
		await firstTitle.focus();
		await expect(firstTitle).toBeFocused();
		await page.waitForTimeout(200);

		const sticky = await page.locator('.search-top').boundingBox();
		const focused = await firstTitle.boundingBox();
		expect(sticky).not.toBeNull();
		expect(focused).not.toBeNull();
		expect(focused!.y).toBeGreaterThanOrEqual(sticky!.y + sticky!.height - 1);
	}
});

test('search shows each track once and keeps artwork and the count truthful', async ({ page }) => {
	await signIn(page);
	await page.goto('/search?q=copper');

	await expect(page.locator('.status')).toContainText('2 results');
	await expect(page.locator('.top-result')).toContainText('Copper Rain');
	await expect(page.locator('.track-row')).toHaveCount(1);
	await expect(page.locator('.track-row')).toContainText('Copper Rain (Reprise)');
	await expect(page.locator('.track-row .thumb')).toBeVisible();
	await expect(page.locator('.track-row .row-play')).toBeVisible();
	await expect(page.locator('.track-row .album')).toBeVisible();
	// At this width the album is its own column, so the separator dot is gone.
	await expect(page.locator('.track-row .dot')).toBeHidden();
	// Narrower (but still desktop): the album joins the credits line after the dot.
	await page.setViewportSize({ width: 1024, height: 860 });
	await page.getByRole('button', { name: 'Expand sidebar' }).click();
	await expect(page.locator('.track-row .album')).toBeVisible();
	await expect(page.locator('.track-row .dot')).toBeVisible();
	await page.setViewportSize({ width: 390, height: 844 });
	await expect(page.locator('.track-row .album')).toBeHidden();
	await expect(page.locator('.track-row .dot')).toBeHidden();
});

test('search scopes stay reachable at 320', async ({ page }) => {
	await page.setViewportSize({ width: 320, height: 700 });
	await signIn(page);
	await page.goto('/search?q=copper');
	const scopes = page.locator('.scopes');
	const box = await scopes.boundingBox();
	expect(box).not.toBeNull();
	expect(Math.round(box!.height)).toBe(44);
	expect(
		await scopes.evaluate((element) => getComputedStyle(element).flexWrap)
	).toBe('nowrap');
	expect(
		await scopes.evaluate((element) => element.scrollWidth > element.clientWidth + 1)
	).toBe(true);
	const genres = scopes.getByRole('link', { name: 'Genres', exact: true });
	await genres.focus();
	await expect(genres).toBeFocused();
	await page.waitForTimeout(100);
	const genreBox = await genres.boundingBox();
	expect(genreBox).not.toBeNull();
	expect(genreBox!.x).toBeGreaterThanOrEqual(box!.x - 1);
	expect(genreBox!.x + genreBox!.width).toBeLessThanOrEqual(box!.x + box!.width + 1);

	await page.goto('/search?q=copper&type=genres');
	const selected = scopes.getByRole('link', { name: 'Genres', exact: true });
	await expect(selected).toHaveAttribute('aria-current', 'page');
	await page.waitForTimeout(150);
	const selectedBox = await selected.boundingBox();
	expect(selectedBox).not.toBeNull();
	expect(selectedBox!.x).toBeGreaterThanOrEqual(box!.x - 1);
	expect(selectedBox!.x + selectedBox!.width).toBeLessThanOrEqual(box!.x + box!.width + 1);
});

test('search focus changes its border quietly without a ring', async ({ page }) => {
	await signIn(page);
	await page.goto('/search');
	await waitForAppBoot(page);

	const input = page.getByLabel('Search your library');
	const form = page.getByRole('search');
	const heading = page.getByRole('heading', { name: 'Search', exact: true });
	for (const forcedColors of ['none', 'active'] as const) {
		await page.emulateMedia({ forcedColors });
		await heading.focus();
		const idle = await form.evaluate((element) => getComputedStyle(element).borderTopColor);
		const box = await form.boundingBox();
		await page.keyboard.press('Tab');
		await expect(input).toBeFocused();
		await expect(form).toHaveCSS('border-top-width', '2px');
		await expect(form).toHaveCSS('border-top-style', 'solid');
		if (forcedColors === 'none') {
			// Quiet local focus: muted border, no accent border, ring or glow.
			expect(
				await form.evaluate((element) => getComputedStyle(element).borderTopColor)
			).not.toBe(idle);
		}
		await expect(form).toHaveCSS('outline-style', 'none');
		await expect(form).toHaveCSS('box-shadow', 'none');
		await expect(input).toHaveCSS('outline-style', 'none');
		expect(await form.boundingBox()).toEqual(box);
	}
});

test('search and library lists stay within 320px at 200% root text', async ({ page }) => {
	test.skip(isComposed, 'Synthesized catalog is fixture-only.');
	await page.setViewportSize({ width: 320, height: 700 });
	await signIn(page);
	await mockList(page, 'albums', makeItems(145, album));
	await mockList(page, 'tracks', makeItems(130, track));

	async function expectNoHorizontalOverflow(): Promise<void> {
		const overflow = await page.evaluate(
			() =>
				Math.max(document.documentElement.scrollWidth, document.body.scrollWidth) -
				document.documentElement.clientWidth
		);
		expect(overflow).toBeLessThanOrEqual(0);
	}

	async function enlargeRootText(): Promise<void> {
		await page.addStyleTag({ content: 'html { font-size: 200% !important; }' });
		await page.waitForTimeout(150);
	}

	await page.goto('/search?q=glass');
	await waitForAppBoot(page);
	await expect(page.locator('.album-card', { hasText: 'Glass Meridian' })).toBeVisible();
	await enlargeRootText();
	await expectNoHorizontalOverflow();

	await page.goto('/search?q=synthetic&type=songs');
	await waitForAppBoot(page);
	await expect(page.locator('.track-row')).toHaveCount(PAGE_SIZE);
	await enlargeRootText();
	await expectNoHorizontalOverflow();
	await page.getByRole('navigation', { name: 'Search result pages' }).getByRole('link', { name: 'Next page' }).click();
	await expect(page.locator('.track-row')).toHaveCount(30);
	await expectNoHorizontalOverflow();

	await page.goto('/library/albums');
	await waitForAppBoot(page);
	await expect(page.locator('.album-card')).toHaveCount(PAGE_SIZE);
	await enlargeRootText();
	await expect(page.getByLabel('Sort albums')).toBeVisible();
	await expectNoHorizontalOverflow();
	await page.getByRole('navigation', { name: 'Album pages' }).getByRole('link', { name: 'Next page' }).click();
	await expect(page.locator('.album-card')).toHaveCount(45);
	await expectNoHorizontalOverflow();
});

test('search recents are isolated per account and legacy entries do not appear', async ({
	page
}) => {
	await signIn(page);
	await page.evaluate(() => {
		localStorage.setItem('music.recentSearches', JSON.stringify(['legacy-leak']));
	});

	await page.goto('/search');
	await expect(page.getByRole('button', { name: 'legacy-leak' })).toHaveCount(0);
	await expect
		.poll(() => page.evaluate(() => localStorage.getItem('music.recentSearches')))
		.toBeNull();

	await page.goto('/search?q=alpha');
	await expect(page.locator('.status')).toContainText('Nothing matches');
	await expect
		.poll(() =>
			page.evaluate(
				() =>
					Object.keys(localStorage).filter((key) => key.startsWith('music.recentSearches.'))
						.length
			)
		)
		.toBe(1);

	const firstKey = await page.evaluate(
		() => Object.keys(localStorage).find((key) => key.startsWith('music.recentSearches.')) ?? ''
	);
	expect(firstKey).not.toBe('');
	expect(await page.evaluate((key) => localStorage.getItem(key), firstKey)).toContain('alpha');

	await page.goto('/search');
	await expect(page.getByRole('button', { name: 'alpha' })).toBeVisible();

	await signOut(page);
	await signIn(page, e2eSecondUsername, e2eSecondPassword);
	await page.goto('/search');
	await expect(page.getByRole('button', { name: 'alpha' })).toHaveCount(0);
	await expect(page.locator('.recent')).toHaveCount(0);

	await page.goto('/search?q=beta');
	await expect
		.poll(() =>
			page.evaluate(
				() =>
					Object.keys(localStorage).filter((key) => key.startsWith('music.recentSearches.'))
						.length
			)
		)
		.toBe(2);
	await page.goto('/search');
	await expect(page.getByRole('button', { name: 'beta' })).toBeVisible();

	await signOut(page);
	await signIn(page);
	await page.goto('/search');
	await expect(page.getByRole('button', { name: 'alpha' })).toBeVisible();
	await expect(page.getByRole('button', { name: 'beta' })).toHaveCount(0);

	const keys = await page.evaluate(() =>
		Object.keys(localStorage).filter((key) => key.startsWith('music.recentSearches'))
	);
	expect(keys).toHaveLength(2);
	expect(keys).not.toContain('music.recentSearches');
});
