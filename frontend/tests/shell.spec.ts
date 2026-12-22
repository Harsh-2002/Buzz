import { expect, test, type Page } from '@playwright/test';
import { e2ePassword, e2eUsername } from './e2e-env.ts';

async function signIn(page: Page): Promise<void> {
	await page.goto('/setup');
	await page.getByLabel('Username').fill(e2eUsername);
	await page.getByLabel('Password').fill(e2ePassword);
	await page.getByRole('button', { name: 'Sign in' }).click();
	await page.waitForURL('/');
	await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
	await expect(page.getByText('Sign in to listen')).toHaveCount(0);
	await expect(page.getByRole('heading', { level: 2, name: 'Recently added' })).toBeVisible();
}

test.describe('phone shell', () => {
	test.use({ viewport: { width: 320, height: 568 } });

	test('reserves navigation, hides the idle mini player, and shows it while playing', async ({ page }) => {
		await signIn(page);
		await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();

		const overflow = await page.evaluate(
			() => document.documentElement.scrollWidth - document.documentElement.clientWidth
		);
		expect(overflow).toBeLessThanOrEqual(0);

		const nav = page.locator('nav.app-nav');
		const player = page.locator('.player');
		const main = page.locator('main');
		await expect(nav).toBeVisible();
		await expect(player).toBeHidden();

		const navBox = await nav.boundingBox();
		expect(navBox).not.toBeNull();
		expect(Math.round(navBox!.height)).toBe(60);
		expect(Math.round(navBox!.y + navBox!.height)).toBe(568);

		// The idle bar is absent and --mini-player collapses to zero, so the
		// content reserve is exactly the tabs plus the bottom breathing room.
		const idlePadding = parseFloat(await main.evaluate((element) => getComputedStyle(element).paddingBottom));
		expect(Math.round(idlePadding)).toBe(60 + 24);

		const art = page.locator('.hero-art .artwork').first();
		await expect(art).toBeVisible();
		const artBox = await art.boundingBox();
		expect(artBox).not.toBeNull();
		expect(Math.abs(artBox!.width - artBox!.height)).toBeLessThan(1.5);

		await expect(page.getByRole('link', { name: 'Library', exact: true })).toBeVisible();
		// Phone width: Settings stays the fourth upper-nav item.
		await expect(
			page.locator('nav.app-nav .nav-list').getByRole('link', { name: 'Settings', exact: true })
		).toBeVisible();

		await page.goto('/album/alb-1');
		await page.locator('.album-hero .button--primary', { hasText: 'Play' }).click();
		await expect
			.poll(() => page.evaluate(() => !document.querySelector('audio')?.paused), {
				timeout: 10_000
			})
			.toBe(true);
		await expect(player).toBeVisible();
		const playingBox = await player.boundingBox();
		expect(Math.round(playingBox!.height)).toBe(64);
		expect(Math.round(playingBox!.y + playingBox!.height)).toBe(568 - 60);
		const playingPadding = parseFloat(
			await main.evaluate((element) => getComputedStyle(element).paddingBottom)
		);
		expect(Math.round(playingPadding)).toBe(60 + 64 + 24);
	});

	test('the playback alert wraps at large text without resizing its 100% layout', async ({ page }) => {
		await signIn(page);
		await page.route('**/api/v1/playback/start', async (route) => {
			const body = route.request().postDataJSON() as { trackId?: string } | null;
			if (body?.trackId !== 'trk-124') {
				await route.continue();
				return;
			}
			await route.fulfill({
				status: 415,
				headers: { 'Content-Type': 'application/json' },
				body: JSON.stringify({
					error: {
						code: 'unsupported_media',
						message: "Jellyfin couldn't play or convert this track.",
						retryable: false
					}
				})
			});
		});
		await page
			.locator('.shelf')
			.first()
			.locator('.media-card', { hasText: 'Signal Moss' })
			.click();
		const alert = page.locator('.playback-alert');
		await expect(alert).toBeVisible();

		const measure = () =>
			page.evaluate(() => {
				const box = (selector: string) => {
					const element = document.querySelector<HTMLElement>(selector);
					if (!element || getComputedStyle(element).display === 'none') return null;
					const rect = element.getBoundingClientRect();
					return { top: rect.top, bottom: rect.bottom, left: rect.left, right: rect.right };
				};
				const dock = document.querySelector<HTMLElement>('.status-dock')!.getBoundingClientRect();
				return {
					alert: box('.playback-alert'),
					copy: box('.playback-alert .copy'),
					retry: box('.playback-alert .retry'),
					mark: box('.playback-alert .mark'),
					player: box('.player'),
					dockHeight: dock.height,
					reserve: parseFloat(
						document.documentElement.style.getPropertyValue('--transport-alert-reserve')
					),
					mainPadding: parseFloat(getComputedStyle(document.querySelector('main')!).paddingBottom),
					overflow: document.documentElement.scrollWidth - document.documentElement.clientWidth
				};
			});

		// 100% text: the mark, the message and Retry share one row, exactly as before.
		await expect.poll(async () => (await measure()).reserve).toBeGreaterThan(0);
		const normal = await measure();
		expect(normal.mark).not.toBeNull();
		expect(normal.retry!.left, '100% Retry sits beside the message').toBeGreaterThanOrEqual(
			normal.copy!.right - 1
		);
		expect(normal.retry!.top, '100% Retry shares the message row').toBeLessThan(normal.copy!.bottom);
		expect(normal.alert!.bottom).toBeLessThanOrEqual(normal.player!.top + 1);
		expect(normal.reserve).toBeCloseTo(Math.ceil(normal.dockHeight) + 8, 0);

		// 200% text: the message keeps a readable column, Retry wraps below it, nothing
		// overflows, and the dock's reserve still follows its measured height.
		await page.addStyleTag({ content: 'html{font-size:200% !important}' });
		await expect
			.poll(async () => (await measure()).reserve, { message: 'reserve follows the wrapped dock' })
			.toBeCloseTo(Math.ceil((await measure()).dockHeight) + 8, 0);
		const large = await measure();
		expect(large.overflow).toBeLessThanOrEqual(0);
		expect(large.copy!.right - large.copy!.left, '200% message column').toBeGreaterThanOrEqual(170);
		expect(large.retry!.top, '200% Retry wraps below the message').toBeGreaterThanOrEqual(
			large.copy!.bottom - 1
		);
		expect(large.retry!.right).toBeLessThanOrEqual(large.alert!.right + 1);
		expect(large.alert!.top, 'the alert stays on screen').toBeGreaterThanOrEqual(0);
		expect(large.alert!.bottom).toBeLessThanOrEqual(large.player!.top + 1);
		expect(large.mainPadding, 'the page reserve clears the wrapped alert').toBeGreaterThanOrEqual(
			large.reserve
		);
	});
});

test.describe('desktop shell', () => {
	test.use({ viewport: { width: 1440, height: 900 } });

	test('uses the sidebar and bottom player without shifting', async ({ page }) => {
		await signIn(page);
		await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();

		const overflow = await page.evaluate(
			() => document.documentElement.scrollWidth - document.documentElement.clientWidth
		);
		expect(overflow).toBeLessThanOrEqual(0);

		const nav = page.locator('nav.app-nav');
		const player = page.locator('.player');
		const main = page.locator('main');
		const navBox = await nav.boundingBox();
		const playerBox = await player.boundingBox();
		expect(Math.round(navBox!.width)).toBe(232);
		expect(Math.round(playerBox!.height)).toBe(96);
		expect(Math.round(parseFloat(await main.evaluate((element) => getComputedStyle(element).marginLeft)))).toBe(232);

		// Desktop: Home/Search/Library in the upper menu; Settings is the
		// account row (44 px, named Settings) in the footer.
		await expect(nav.locator('.nav-list a:visible')).toHaveCount(3);
		await expect(nav.locator('.nav-list a[href="/settings"]')).toBeHidden();
		const account = nav.locator('.sidebar-foot a.account');
		await expect(account).toBeVisible();
		await expect(account).toHaveAttribute('aria-label', 'Settings');
		expect(Math.round((await account.boundingBox())!.height)).toBe(44);
	});
});

const breakpoints = [
	{ width: 599, navWidth: 599, playerHeight: 64, playerLeft: 0 },
	{ width: 600, navWidth: 72, playerHeight: 64, playerLeft: 72 },
	{ width: 768, navWidth: 72, playerHeight: 64, playerLeft: 72 },
	{ width: 1023, navWidth: 72, playerHeight: 64, playerLeft: 72 },
	{ width: 1024, navWidth: 72, playerHeight: 96, playerLeft: 0 },
	{ width: 1152, navWidth: 232, playerHeight: 96, playerLeft: 0 },
	{ width: 1280, navWidth: 232, playerHeight: 96, playerLeft: 0 }
];

test('keeps navigation and player geometry across breakpoints', async ({ page }) => {
	await signIn(page);
	await page.goto('/album/alb-1');
	await page.locator('.album-hero .button--primary', { hasText: 'Play' }).click();
	await expect
		.poll(() => page.evaluate(() => !document.querySelector('audio')?.paused), { timeout: 10_000 })
		.toBe(true);
	for (const breakpoint of breakpoints) {
		await page.setViewportSize({ width: breakpoint.width, height: 900 });
		const nav = page.locator('nav.app-nav');
		// The compact-viewport media query updates the rail on a change event.
		await expect
			.poll(async () => Math.round((await nav.boundingBox())!.width))
			.toBe(breakpoint.navWidth);
		const playerBox = await page.locator('.player').boundingBox();
		expect(Math.round(playerBox!.height)).toBe(breakpoint.playerHeight);
		expect(Math.round(playerBox!.x)).toBe(breakpoint.playerLeft);
	}
});

test('opens sign-in first for signed-out visitors', async ({ page }) => {
	for (const path of ['/', '/library/albums']) {
		await page.goto(path);
		await expect(page).toHaveURL('/setup');
		await expect(page.getByRole('heading', { name: 'Sign in with Jellyfin' })).toBeVisible();
		await expect(page.getByRole('button', { name: 'Use Quick Connect' })).toBeVisible();
		await expect(page.getByRole('textbox', { name: 'Username' })).toBeVisible();
		await expect(page.getByRole('region', { name: 'Player' })).toHaveCount(0);
	}
});

test('keeps the player box stable across a route change', async ({ page }) => {
	await page.setViewportSize({ width: 390, height: 844 });
	await signIn(page);
	const player = page.locator('.player');
	const nav = page.locator('nav.app-nav');
	const beforePlayer = await player.boundingBox();
	const beforeNav = await nav.boundingBox();

	await page.getByRole('link', { name: 'Library', exact: true }).click();
	await page.waitForURL('/library/albums');
	await expect(page.getByRole('heading', { level: 1, name: 'Albums' })).toBeVisible();

	const afterPlayer = await player.boundingBox();
	const afterNav = await nav.boundingBox();
	expect(afterPlayer).toEqual(beforePlayer);
	expect(afterNav).toEqual(beforeNav);
});

test('signs in and reaches Library, Liked Songs, an album, and Search', async ({ page }) => {
	await page.setViewportSize({ width: 390, height: 844 });
	await signIn(page);

	await expect(page.getByRole('heading', { level: 2, name: 'Recently added' })).toBeVisible();
	await expect(page.getByRole('heading', { level: 2, name: 'Genres' })).toBeVisible();

	await page.getByRole('link', { name: 'Library', exact: true }).click();
	await page.waitForURL('/library/albums');
	await expect(page.getByRole('heading', { level: 1, name: 'Albums' })).toBeVisible();
	await expect(page.locator('.album-grid .album-card')).toHaveCount(6);

	await page.getByRole('link', { name: 'Liked songs', exact: true }).click();
	await page.waitForURL('/library/liked');
	await expect(page.getByRole('heading', { level: 1, name: 'Liked Songs' })).toBeVisible();
	await expect(page.locator('.track-row')).toHaveCount(2);

	await page.goto('/album/alb-6');
	await expect(page.getByRole('heading', { level: 1, name: 'Circuit Bloom' })).toBeVisible();
	await expect(page.locator('.track-row')).toHaveCount(4);
	await expect(page.getByRole('heading', { level: 2, name: 'Disc 2' })).toBeVisible();

	await page.goto('/search?q=glass');
	await expect(page.getByRole('heading', { level: 1, name: 'Search' })).toBeVisible();
	await expect(page.getByRole('heading', { level: 2, name: 'Albums' })).toBeVisible();
	await expect(page.locator('.album-card', { hasText: 'Glass Meridian' })).toBeVisible();

	await page.goto('/library/downloads');
	await expect(page.getByRole('heading', { level: 1, name: 'Downloads' })).toBeVisible();
	await expect(page.getByText('No downloads yet')).toBeVisible();
});

test('keeps track durations at the end of the row', async ({ page }) => {
	await page.setViewportSize({ width: 768, height: 900 });
	await signIn(page);
	await page.goto('/search?q=glass');
	await expect(page.getByRole('heading', { level: 2, name: 'Songs' })).toBeVisible();

	const rows = page.locator('.track-row');
	const count = await rows.count();
	expect(count).toBeGreaterThan(1);
	for (let index = 0; index < Math.min(count, 5); index += 1) {
		const row = rows.nth(index);
		const rowBox = await row.boundingBox();
		const durationBox = await row.locator('.duration').boundingBox();
		expect(rowBox).not.toBeNull();
		expect(durationBox).not.toBeNull();
		const gap = rowBox!.x + rowBox!.width - (durationBox!.x + durationBox!.width);
		expect(gap).toBeLessThan(14);
		expect(gap).toBeGreaterThanOrEqual(0);
	}
});

test('keeps the previous search results visible while the next query loads', async ({ page }) => {
	await page.setViewportSize({ width: 390, height: 844 });
	await signIn(page);

	await page.route('**/api/v1/search*', async (route) => {
		if (route.request().url().includes('q=tidal')) {
			await new Promise((resolve) => setTimeout(resolve, 700));
		}
		await route.continue();
	});

	await page.goto('/search?q=glass');
	await expect(page.locator('.album-card', { hasText: 'Glass Meridian' })).toBeVisible();

	const input = page.getByLabel('Search your library');
	await input.fill('tidal');
	await expect(page.locator('.results')).toHaveAttribute('aria-busy', 'true', { timeout: 5000 });
	await expect(page.locator('.album-card', { hasText: 'Glass Meridian' })).toBeVisible();
	await expect(page.locator('.search-progress')).toBeVisible();

	await expect(page.locator('.album-card', { hasText: 'Tidal Notions' })).toBeVisible({
		timeout: 10_000
	});
	await expect(page.locator('.results')).toHaveAttribute('aria-busy', 'false');
});

test('ignores unsafe API-provided links on Home', async ({ page }) => {
	await page.route('**/api/v1/home', async (route) => {
		const response = await route.fetch();
		const home = await response.json();
		home.fallback = { label: 'All albums', href: '//evil.example/steal' };
		if (home.shelves?.[0]) home.shelves[0].seeAll = 'https://evil.example/steal';
		await route.fulfill({ response, json: home });
	});
	await signIn(page);
	await expect(page.locator('a[href^="//evil"], a[href^="https://evil"]')).toHaveCount(0);
	const firstShelf = page.locator('.shelf').first();
	await expect(firstShelf.getByRole('heading')).toHaveText('Recently added');
	await expect(firstShelf.locator('a.see-all')).toHaveCount(0);
	await expect(page.locator('a.see-all').first()).toHaveAttribute('href', /^\/(?!\/)/);
	await expect(page.locator('span.fallback')).toHaveText('All albums');
	await expect(page.getByRole('link', { name: 'All albums' })).toHaveCount(0);
});
