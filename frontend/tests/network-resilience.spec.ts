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

test.describe('weak network resilience', () => {
	test('a hanging auth request fails open to the cached, interactive shell', async ({ page }) => {
		await page.setViewportSize({ width: 390, height: 844 });
		await signIn(page);
		// Warm the offline catalog/art cache so the shell has data to reuse.
		await expect(page.getByRole('heading', { level: 2, name: 'Recently added' })).toBeVisible();

		await page.route('**/api/v1/auth/state', () => new Promise(() => {}));
		const started = Date.now();
		await page.reload({ waitUntil: 'domcontentloaded' });

		await expect(page.locator('#music-boot')).toHaveCount(0, { timeout: 8_000 });
		await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
		await expect(page.locator('#svelte-root')).not.toHaveAttribute('inert', '');
		expect(Date.now() - started).toBeLessThan(8_000);

		// The page is interactive while the auth request is still hung: the
		// offline status line can be dismissed without waiting for the network.
		const offline = page.locator('.offline-line');
		await expect(offline).toBeVisible();
		await offline.getByRole('button', { name: 'Dismiss' }).click();
		await expect(offline).toHaveCount(0);
		await expect(page.getByRole('navigation', { name: 'Main' })).toBeVisible();
	});

	test('a playlist dialog closes immediately while its save request is hanging', async ({
		page
	}) => {
		await page.setViewportSize({ width: 1280, height: 900 });
		await signIn(page);
		await page.route('**/api/v1/playlists', (route) =>
			route.request().method() === 'POST' ? new Promise(() => {}) : route.continue()
		);
		await page.goto('/library/playlists');
		const newPlaylist = page.getByRole('button', { name: 'New playlist' }).first();
		await newPlaylist.click();
		const dialog = page.getByRole('dialog', { name: 'New playlist' });
		await expect(dialog).toBeVisible();
		await dialog.getByPlaceholder('Playlist name').fill('Stalled save');
		await dialog.getByRole('button', { name: 'Create', exact: true }).click();
		await expect(dialog.locator('form')).toHaveAttribute('aria-busy', 'true');

		// Escape/Close/Cancel are never locked behind the network write.
		await expect(dialog.getByRole('button', { name: 'Close dialog' })).toBeEnabled();
		await dialog.getByRole('button', { name: 'Close dialog' }).click();
		await expect(page.locator('dialog[open]')).toHaveCount(0);

		// The page stays usable: another dialog opens at once.
		await newPlaylist.click();
		await expect(page.getByRole('dialog', { name: 'New playlist' })).toBeVisible();
		await page.keyboard.press('Escape');
		await expect(page.locator('dialog[open]')).toHaveCount(0);
	});
});
