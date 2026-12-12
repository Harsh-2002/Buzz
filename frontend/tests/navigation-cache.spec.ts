import { expect, test, type Page } from '@playwright/test';
import { e2ePassword, e2eUsername } from './e2e-env.ts';

async function signIn(page: Page) {
	await page.goto('/setup');
	await page.getByLabel('Username').fill(e2eUsername);
	await page.getByLabel('Password').fill(e2ePassword);
	await page.getByRole('button', { name: 'Sign in', exact: true }).click();
	await expect(page).toHaveURL('/');
	await expect(page.getByRole('heading', { name: 'Home', exact: true })).toBeVisible();
}

test('a signed-in visit to setup goes straight to Home', async ({ page }) => {
	await signIn(page);
	await page.goto('/setup');
	await expect(page).toHaveURL('/');
	await expect(page.getByRole('heading', { name: 'Home', exact: true })).toBeVisible();
	await expect(page.getByRole('link', { name: 'Go to Home' })).toHaveCount(0);
});

test('reuses a recent album list during navigation and checks it again on reload', async ({ page }) => {
	let reads = 0;
	page.on('request', (request) => {
		if (request.method() === 'GET' && new URL(request.url()).pathname === '/api/v1/albums') {
			reads += 1;
		}
	});
	await signIn(page);
	const attach = () => page.getByRole('link', { name: 'Library', exact: true }).click();
	const albums = page.getByRole('heading', { level: 1, name: 'Albums' });
	await attach();
	await expect(albums).toBeVisible();
	const firstReads = reads;
	expect(firstReads).toBeGreaterThan(0);

	await page.getByRole('link', { name: 'Home', exact: true }).click();
	await expect(page.getByRole('heading', { name: 'Home', exact: true })).toBeVisible();
	await attach();
	await expect(albums).toBeVisible();
	expect(reads).toBe(firstReads);

	await page.reload();
	await expect(albums).toBeVisible();
	expect(reads).toBeGreaterThan(firstReads);
});

for (const status of [403, 404]) {
	test(`does not fall back to cached album metadata after a ${status}`, async ({ page }) => {
		await signIn(page);
		const url = '/album/alb-1';
		const title = page.getByRole('heading', { level: 1, name: 'Glass Meridian', exact: true });
		await page.goto(url);
		await expect(title).toBeVisible();

		let responseStatus = status;
		await page.route('**/api/v1/albums/alb-1', (route) => route.fulfill({
			status: responseStatus,
			json: { error: { code: 'unavailable', message: 'Album unavailable.' } }
		}));
		await page.reload();
		await expect(page.getByText('Album unavailable.', { exact: true })).toBeVisible();
		await expect(title).toHaveCount(0);

		responseStatus = 503;
		await page.reload();
		await expect(page.getByText('Album unavailable.', { exact: true })).toBeVisible();
		await expect(title).toHaveCount(0);
	});
}

test('reconnect refreshes the visible album even inside the navigation cache window', async ({ page }) => {
	await signIn(page);
	await page.goto('/album/alb-1');
	await expect(page.getByRole('heading', { name: 'Glass Meridian', exact: true })).toBeVisible();
	const refreshed = page.waitForResponse('**/api/v1/albums/alb-1');
	await page.evaluate(() => window.dispatchEvent(new Event('online')));
	expect((await refreshed).ok()).toBe(true);
	await expect(page.getByRole('heading', { name: 'Glass Meridian', exact: true })).toBeVisible();
});

test('a failed like restores the control and shows feedback on the affected row', async ({ page }) => {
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
	await like.click();
	await expect(row.getByText('Like couldn’t be updated. Try again.')).toBeVisible();
	await expect(like).toHaveAttribute('aria-pressed', previous!);
});

test('defers artwork requests for albums below the visible grid', async ({ page }) => {
	await page.setViewportSize({ width: 390, height: 600 });
	await page.route('**/api/v1/albums?*', async (route) => {
		const response = await route.fetch();
		const original = await response.json();
		const items = Array.from({ length: 24 }, (_, index) => ({
			...original.items[0],
			id: `lazy-album-${index}`,
			title: `Test album ${index}`,
			artUrl: `/api/v1/art/alb-1?w=320&v=lazy-${index}`
		}));
		await route.fulfill({ response, json: { ...original, items, total: items.length } });
	});
	let lastCoverRequested = false;
	page.on('request', (request) => {
		if (new URL(request.url()).searchParams.get('v') === 'lazy-23') lastCoverRequested = true;
	});

	await signIn(page);
	await page.getByRole('link', { name: 'Library', exact: true }).click();
	const first = page.locator('.album-grid .album-card').first();
	await expect(first.locator('img')).toBeVisible();
	expect(lastCoverRequested).toBe(false);

	await page.locator('.album-grid .album-card').last().scrollIntoViewIfNeeded();
	await expect.poll(() => lastCoverRequested).toBe(true);
});

test('keeps large mobile text on screen and makes the album row playable', async ({ page }) => {
	await page.setViewportSize({ width: 390, height: 844 });
	await signIn(page);
	await page.addStyleTag({ content: 'html { font-size: 200%; }' });
	expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);

	await page.goto('/album/alb-1');
	const row = page.locator('.track-row').first();
	await expect(row.locator('.index')).toBeVisible();
	await expect(row.locator('.duration')).toBeVisible();
	const title = row.locator('.title');
	await title.evaluate((element) => element.scrollIntoView({ block: 'center', behavior: 'instant' }));
	await expect.poll(() => title.evaluate((element) => {
		const rect = element.getBoundingClientRect();
		return document.elementFromPoint(rect.x + rect.width / 2, rect.y + rect.height / 2)
			?.closest('button')?.classList.contains('row-play');
	})).toBe(true);
	const box = await title.boundingBox();
	expect(box).not.toBeNull();
	await page.mouse.click(box!.x + box!.width / 2, box!.y + box!.height / 2);
	await expect(page.locator('.player .title')).toHaveText('Glass Meridian');
});
