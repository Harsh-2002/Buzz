import { expect, test, type Page } from '@playwright/test';
import { e2ePassword, e2eUsername, isComposed } from './e2e-env.ts';
import { countSurvivingNodes, installFlickerProbe, snapshotNodes } from './helpers/no-flicker.ts';

async function signIn(page: Page): Promise<void> {
	await page.goto('/setup');
	await page.getByLabel('Username').fill(e2eUsername);
	await page.getByLabel('Password').fill(e2ePassword);
	await page.getByRole('button', { name: 'Sign in' }).click();
	await page.waitForURL('/');
	await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
}

async function centerRow(page: Page, row: ReturnType<Page['locator']>): Promise<void> {
	await row.evaluate((el) => el.scrollIntoView({ block: 'center', behavior: 'instant' }));
	await page.waitForTimeout(150);
}

/** API calls seen after `since` was cleared, minus artwork byte loads. */
function trackRequests(page: Page): { list: string[] } {
	const seen: string[] = [];
	page.on('request', (request) => {
		const url = new URL(request.url());
		if (url.pathname.startsWith('/api/v1/') && !url.pathname.startsWith('/api/v1/art/')) {
			seen.push(`${request.method()} ${url.pathname}${url.search}`);
		}
	});
	return {
		get list() {
			return seen;
		}
	};
}

function waitForFavoriteWrite(page: Page): Promise<import('@playwright/test').Response> {
	return page.waitForResponse(
		(response) =>
			/\/api\/v1\/(?:tracks|albums)\/[^/]+\/favorite$/.test(new URL(response.url()).pathname) &&
			response.request().method() !== 'GET'
	);
}

test.describe('no flicker on state changes', () => {
	test('liking a song row patches only that heart', async ({ page }) => {
		test.skip(isComposed, 'Fixture-only mutation probe.');
		await signIn(page);
		await page.goto('/library/songs');
		await expect(page.getByRole('heading', { level: 1, name: 'Songs' })).toBeVisible();
		const row = page.locator('.track-row').nth(7);
		await centerRow(page, row);
		const heart = row.locator('.heart');
		const wasPressed = (await heart.getAttribute('aria-pressed')) === 'true';
		const rowsTotal = await snapshotNodes(page, '.track-row');
		const imgsTotal = await snapshotNodes(page, 'img');
		const requests = trackRequests(page);
		const probe = await installFlickerProbe(page);
		const scrollBefore = await page.evaluate(() => window.scrollY);
		const liked = waitForFavoriteWrite(page);
		await heart.click();
		expect((await liked).ok()).toBe(true);
		await expect(heart).toHaveAttribute('aria-pressed', String(!wasPressed));
		await page.waitForTimeout(1200);
		const report = await probe.report();
		await probe.stop();
		expect(report.removedImgs, 'no artwork img removed').toBe(0);
		expect(report.addedImgs, 'no artwork img added').toBe(0);
		expect(report.removedRows, 'no row removed').toBe(0);
		expect(report.addedRows, 'no row added').toBe(0);
		expect(report.skeletons, 'no skeleton shown').toBe(0);
		expect(report.busyFlips, 'no aria-busy flip').toBe(0);
		expect(report.scrollY, 'scroll position kept').toBe(scrollBefore);
		expect(report.cls, 'no layout shift').toBe(0);
		expect(await snapshotNodes(page, '.track-row')).toBe(rowsTotal);
		expect(await countSurvivingNodes(page, '.track-row')).toBe(rowsTotal);
		expect(await countSurvivingNodes(page, 'img')).toBe(imgsTotal);
		// The songs list itself must not be refetched for a like. (The
		// sidebar's one-item liked-count read is the intended background
		// refresh and does not touch this page.)
		expect(
			requests.list.filter(
				(line) => line.startsWith('GET /api/v1/tracks?') && !line.includes('limit=1&')
			),
			requests.list.join('\n')
		).toEqual([]);

		// Put the like back for later specs sharing this fixture account.
		const restored = waitForFavoriteWrite(page);
		await heart.click();
		expect((await restored).ok()).toBe(true);
		await expect(heart).toHaveAttribute('aria-pressed', String(wasPressed));
	});

	test('unliking on Liked Songs removes only that row', async ({ page }) => {
		test.skip(isComposed, 'Fixture-only mutation probe.');
		await signIn(page);
		await page.goto('/library/liked');
		await expect(page.getByRole('heading', { level: 1, name: 'Liked Songs' })).toBeVisible();
		const rows = page.locator('.track-row');
		const count = await rows.count();
		test.skip(count === 0, 'Seed account has no liked songs in this run.');
		const first = rows.first();
		const title = (await first.locator('.title-label').innerText()).trim();
		const rowsTotal = await snapshotNodes(page, '.track-row');
		const probe = await installFlickerProbe(page);
		const unliked = waitForFavoriteWrite(page);
		await first.locator('.heart').click();
		expect((await unliked).ok()).toBe(true);
		await expect(page.locator('.track-row', { hasText: title })).toHaveCount(0);
		await page.waitForTimeout(800);
		const report = await probe.report();
		await probe.stop();
		expect(report.removedRows, 'only the unliked row removed').toBe(1);
		expect(report.skeletons).toBe(0);
		expect(await countSurvivingNodes(page, '.track-row')).toBe(rowsTotal - 1);
		await expect(page.locator('.track-row')).toHaveCount(count - 1);

		// Put the like back for later specs sharing this fixture account.
		await page.goto('/library/songs');
		const liked = page.locator('.track-row', { hasText: title }).first().locator('.heart');
		if ((await liked.getAttribute('aria-pressed')) !== 'true') {
			const restored = waitForFavoriteWrite(page);
			await liked.click();
			expect((await restored).ok()).toBe(true);
			await expect(liked).toHaveAttribute('aria-pressed', 'true');
		}
	});

	test('liking from the player bar does not flash Home artwork', async ({ page }) => {
		test.skip(isComposed, 'Fixture-only mutation probe.');
		await signIn(page);
		await page.goto('/album/alb-1');
		await page.locator('.album-hero .button--primary', { hasText: 'Play' }).click();
		await page.waitForTimeout(800);
		await page.goto('/');
		await expect(page.getByRole('heading', { level: 2, name: 'Recently added' })).toBeVisible();
		await page.waitForTimeout(600);
		const barHeart = page.getByRole('region', { name: 'Player' }).locator('.heart').first();
		const wasPressed = (await barHeart.getAttribute('aria-pressed')) === 'true';
		const imgsTotal = await snapshotNodes(page, 'img');
		const requests = trackRequests(page);
		const probe = await installFlickerProbe(page);
		const liked = waitForFavoriteWrite(page);
		await barHeart.click();
		expect((await liked).ok()).toBe(true);
		await expect(barHeart).toHaveAttribute('aria-pressed', String(!wasPressed));
		await page.waitForTimeout(1200);
		const report = await probe.report();
		await probe.stop();
		expect(report.removedImgs, 'no Home artwork removed').toBe(0);
		expect(report.addedImgs, 'no Home artwork added').toBe(0);
		expect(report.removedCards, 'no shelf card removed').toBe(0);
		expect(report.cls, 'no layout shift').toBe(0);
		expect(await countSurvivingNodes(page, 'img')).toBe(imgsTotal);
		expect(
			requests.list.filter((line) => line.startsWith('GET /api/v1/home')),
			requests.list.join('\n')
		).toEqual([]);

		// Put the like back for later specs sharing this fixture account.
		const restored = waitForFavoriteWrite(page);
		await barHeart.click();
		expect((await restored).ok()).toBe(true);
		await expect(barHeart).toHaveAttribute('aria-pressed', String(wasPressed));
	});

	test('liking an album track and the album keeps every cover in place', async ({ page }) => {
		test.skip(isComposed, 'Fixture-only mutation probe.');
		await signIn(page);
		await page.goto('/album/alb-1');
		await expect(page.locator('.track-row')).toHaveCount(4);
		const row = page.locator('.track-row').nth(1);
		await centerRow(page, row);
		const heart = row.locator('.heart');
		const wasPressed = (await heart.getAttribute('aria-pressed')) === 'true';
		const probe = await installFlickerProbe(page);
		const liked = waitForFavoriteWrite(page);
		await heart.click();
		expect((await liked).ok()).toBe(true);
		await expect(heart).toHaveAttribute('aria-pressed', String(!wasPressed));
		await page.waitForTimeout(1000);
		let report = await probe.report();
		expect(report.removedImgs).toBe(0);
		expect(report.addedImgs).toBe(0);
		expect(report.removedRows).toBe(0);
		await probe.stop();

		const albumHeart = page.locator('.album-hero .heart');
		await probeCleanup(page);
		const probe2 = await installFlickerProbe(page);
		const albumLiked = waitForFavoriteWrite(page);
		await albumHeart.click();
		expect((await albumLiked).ok()).toBe(true);
		await page.waitForTimeout(1000);
		report = await probe2.report();
		await probe2.stop();
		expect(report.removedImgs).toBe(0);
		expect(report.removedRows).toBe(0);

		// Put both toggles back for later specs sharing this fixture account.
		let restored = waitForFavoriteWrite(page);
		await heart.click();
		expect((await restored).ok()).toBe(true);
		await expect(heart).toHaveAttribute('aria-pressed', String(wasPressed));
		restored = waitForFavoriteWrite(page);
		await albumHeart.click();
		expect((await restored).ok()).toBe(true);
	});

	test('a failed like rolls back quietly with feedback and no churn', async ({ page }) => {
		test.skip(isComposed, 'Fixture-only mutation probe.');
		await signIn(page);
		await page.goto('/album/alb-1');
		const row = page.locator('.track-row').first();
		const like = row.locator('button.heart');
		const previous = await like.getAttribute('aria-pressed');
		await page.route('**/api/v1/tracks/*/favorite', async (route) => {
			await route.fulfill({
				status: 502,
				json: { error: { code: 'unavailable', message: 'Try again.' } }
			});
		});
		const probe = await installFlickerProbe(page);
		await like.click();
		await expect(row.getByText('Like couldn’t be updated. Try again.')).toBeVisible();
		await expect(like).toHaveAttribute('aria-pressed', previous!);
		await page.waitForTimeout(600);
		const report = await probe.report();
		await probe.stop();
		expect(report.removedRows).toBe(0);
		expect(report.removedImgs).toBe(0);
		expect(report.skeletons).toBe(0);
	});

	test('Now Playing like stays consistent and does not churn artwork', async ({ page }) => {
		test.skip(isComposed, 'Fixture-only mutation probe.');
		await page.setViewportSize({ width: 390, height: 844 });
		await signIn(page);
		await page.goto('/album/alb-1');
		await page.locator('.album-hero .button--primary', { hasText: 'Play' }).click();
		await page.waitForTimeout(800);
		await page.goto('/now-playing');
		await expect(page.locator('.art img').first()).toBeVisible();
		const probe = await installFlickerProbe(page);
		const heart = page.locator('.transport .heart').first();
		const wasPressed = (await heart.getAttribute('aria-pressed')) === 'true';
		const liked = waitForFavoriteWrite(page);
		await heart.click();
		expect((await liked).ok()).toBe(true);
		await page.waitForTimeout(1000);
		const pressedStates = await page.evaluate(() =>
			[...document.querySelectorAll('.heart')]
				.filter((el) => el.getBoundingClientRect().width > 0)
				.map((el) => el.getAttribute('aria-pressed'))
		);
		const report = await probe.report();
		await probe.stop();
		expect(pressedStates.every((state) => state === String(!wasPressed))).toBe(true);
		expect(report.removedImgs).toBe(0);
		expect(report.addedImgs).toBe(0);
		expect(report.cls).toBe(0);

		// Put the like back for later specs sharing this fixture account.
		const restored = waitForFavoriteWrite(page);
		await heart.click();
		expect((await restored).ok()).toBe(true);
		await expect(heart).toHaveAttribute('aria-pressed', String(wasPressed));
	});

	test('adding to a playlist from a song does not refetch the song list', async ({ page }) => {
		test.skip(isComposed, 'Fixture-only mutation probe.');
		await signIn(page);
		const name = `Flicker Mix ${Date.now() % 100000}`;
		const created = await page.evaluate(async (playlistName) => {
			const state = await (await fetch('/api/v1/auth/state')).json();
			const response = await fetch('/api/v1/playlists', {
				method: 'POST',
				headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': state.csrfToken },
				body: JSON.stringify({ name: playlistName, trackIds: [] })
			});
			return response.status;
		}, name);
		expect(created).toBe(201);
		await page.goto('/library/songs');
		await expect(page.getByRole('heading', { level: 1, name: 'Songs' })).toBeVisible();
		const row = page.locator('.track-row').nth(3);
		await centerRow(page, row);
		await row.locator('summary').click();
		await page.getByRole('menuitem', { name: 'Add to playlist…' }).click();
		const picker = page.getByRole('dialog');
		await picker.getByPlaceholder('Search playlists').fill(name);
		const requests = trackRequests(page);
		const probe = await installFlickerProbe(page);
		await picker.getByRole('option', { name: new RegExp(name) }).click();
		await expect(page.locator('.toast')).toContainText(`Added to ${name}`);
		await page.waitForTimeout(1000);
		const report = await probe.report();
		await probe.stop();
		expect(report.removedImgs).toBe(0);
		expect(report.removedRows).toBe(0);
		expect(report.skeletons).toBe(0);
		expect(
			requests.list.filter((line) => line.startsWith('GET /api/v1/tracks?')),
			requests.list.join('\n')
		).toEqual([]);
	});
});

async function probeCleanup(page: Page): Promise<void> {
	await page.evaluate(() => {
		const probe = window.__flickerProbe;
		probe?.observer.disconnect();
		probe?.shiftObserver?.disconnect();
		delete window.__flickerProbe;
	});
}
