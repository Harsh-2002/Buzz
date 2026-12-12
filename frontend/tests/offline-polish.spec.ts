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

test.describe('offline', () => {
	test('the offline line can be dismissed and returns with the next offline spell', async ({
		page,
		context
	}) => {
		await page.setViewportSize({ width: 390, height: 844 });
		await signIn(page);
		const line = page.locator('.offline-line');
		await context.setOffline(true);
		await expect(line).toBeVisible();
		const box = await line.boundingBox();
		expect(box!.height).toBeLessThan(64);
		await line.getByRole('button', { name: 'Dismiss' }).click();
		await expect(line).toHaveCount(0);
		// Stays closed while the spell lasts, across pages.
		await page.getByRole('link', { name: 'Library', exact: true }).click();
		await page.waitForURL('**/library/**');
		await expect(line).toHaveCount(0);
		await context.setOffline(false);
		await expect(line).toHaveCount(0);
		await context.setOffline(true);
		await expect(line).toBeVisible();
		await context.setOffline(false);
	});

	test('a like made offline shows at once and is sent when the connection returns', async ({
		page,
		context
	}) => {
		await signIn(page);
		await page.goto('/album/alb-1');
		const heart = page.locator('.album-hero .heart');
		await expect(heart).toBeEnabled();
		const before = (await heart.getAttribute('aria-pressed')) === 'true';
		await context.setOffline(true);
		await expect(heart).toBeEnabled();
		await heart.click();
		await expect(heart).toHaveAttribute('aria-pressed', before ? 'false' : 'true');
		const sent = page.waitForRequest(
			(request) =>
				request.url().includes('/api/v1/albums/alb-1/favorite') &&
				request.method() === (before ? 'DELETE' : 'PUT'),
			{ timeout: 20_000 }
		);
		await context.setOffline(false);
		await sent;
		await expect(heart).toHaveAttribute('aria-pressed', before ? 'false' : 'true');
		await page.waitForFunction(
			() => !Object.keys(localStorage).some((key) => key.startsWith('music.likes-outbox.'))
		);
	});

	test('the last offline choice for a song wins and is sent once', async ({ page, context }) => {
		await signIn(page);
		await page.goto('/album/alb-1');
		const heart = page.locator('.album-hero .heart');
		await expect(heart).toBeEnabled();
		const before = (await heart.getAttribute('aria-pressed')) === 'true';
		const sends: string[] = [];
		page.on('request', (request) => {
			if (request.url().includes('/api/v1/albums/alb-1/favorite') && request.method() !== 'GET') {
				sends.push(request.method());
			}
		});
		await context.setOffline(true);
		await heart.click();
		await heart.click();
		await heart.click();
		const final = !before;
		await expect(heart).toHaveAttribute('aria-pressed', final ? 'true' : 'false');
		await context.setOffline(false);
		await expect.poll(() => sends.length, { timeout: 20_000 }).toBe(1);
		await page.waitForTimeout(1500);
		expect(sends).toEqual([final ? 'PUT' : 'DELETE']);
		await expect(heart).toHaveAttribute('aria-pressed', final ? 'true' : 'false');
	});

	test('no install nags; About shows the version and the server', async ({ page }) => {
		await signIn(page);
		await page.goto('/settings');
		const about = page.locator('section[aria-labelledby="about-title"]');
		await expect(about.getByText(/^\d+\.\d+\.\d+$/)).toBeVisible();
		await expect(about.getByText(/Jellyfin \d/)).toBeVisible();
		await expect(page.getByText(/keep downloads/i)).toHaveCount(0);
		await expect(page.getByText(/Saved Home and library pages/)).toHaveCount(0);
		await page.goto('/library/downloads');
		await expect(page.getByRole('heading', { level: 1, name: 'Downloads' })).toBeVisible();
		await expect(page.getByText(/Home Screen|install/i)).toHaveCount(0);
	});
});
