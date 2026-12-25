import { expect, test, type Page } from '@playwright/test';
import { isComposed } from './e2e-env.ts';

test.skip(isComposed, 'Requires the fixture API.');

async function signIn(page: Page): Promise<void> {
	await page.goto('/setup');
	await page.getByLabel('Username').fill('demo-a');
	await page.getByLabel('Password').fill('fixture');
	await page.getByRole('button', { name: 'Sign in', exact: true }).click();
	await page.waitForURL('/');
	await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
	await expect(page.locator('#music-boot')).toHaveCount(0);
}

test('slow route navigation shows the destination skeleton and then the page', async ({ page }) => {
	await page.setViewportSize({ width: 320, height: 700 });
	await signIn(page);
	await page.goto('/library/albums');
	await expect(page.getByRole('heading', { level: 1, name: 'Albums' })).toBeVisible();

	let release!: () => void;
	const gate = new Promise<void>((resolve) => (release = resolve));
	let requested!: () => void;
	const requestSeen = new Promise<void>((resolve) => (requested = resolve));
	await page.route('**/api/v1/albums/alb-2', async (route) => {
		requested();
		await gate;
		await route.continue();
	});
	try {
		await page.locator('a.album-card[href="/album/alb-2"]').click();
		await requestSeen;
		const skeleton = page.locator('.route-skeleton[data-skeleton-kind="album"]');
		await expect(skeleton).toBeVisible();
		await expect(skeleton).toHaveAttribute('aria-busy', 'true');
		await expect(skeleton.getByText('Loading…')).toBeAttached();
		await expect(page.locator('.route-skeleton .skeleton').first()).toBeVisible();
		// The skeleton must not cause sideways overflow at narrow phone width.
		const width = page.viewportSize()?.width ?? 1280;
		expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(width);
		release();
		await expect(page.getByRole('heading', { level: 1, name: /Tidal Notions/i })).toBeVisible();
		await expect(page.locator('.route-skeleton')).toHaveCount(0);
	} finally {
		release();
	}
});

test('slow Radio connect shows a station skeleton, and reduced motion stops the sheen', async ({ page }) => {
	await page.emulateMedia({ reducedMotion: 'reduce' });
	let release!: () => void;
	const gate = new Promise<void>((resolve) => (release = resolve));
	await page.route('**/api/v1/radio/availability', (route) =>
		route.fulfill({ json: { enabled: true, public: true } })
	);
	await page.route('**/api/v1/radio/state', async (route) => {
		await gate;
		await route.fulfill({
			status: 503,
			json: { error: { code: 'unavailable', message: 'Starting up.' } }
		});
	});
	try {
		await page.goto('/radio');
		await expect(page.getByRole('heading', { level: 1, name: 'Radio' })).toBeVisible();
		const skeleton = page.locator('.route-skeleton[data-skeleton-kind="radio"]');
		await expect(skeleton).toBeVisible();
		expect(
			await page.locator('.route-skeleton .skeleton').first().evaluate((node) => {
				return getComputedStyle(node).animationName;
			})
		).not.toBe('skeleton-sheen');
		await expect(skeleton).toHaveAttribute('aria-busy', 'true');
	} finally {
		release();
	}
});
