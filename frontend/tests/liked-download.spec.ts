import { expect, test, type Page } from '@playwright/test';
import { e2ePassword, e2eUsername } from './e2e-env.ts';

async function signIn(page: Page): Promise<void> {
	await page.goto('/setup');
	await page.getByLabel('Username').fill(e2eUsername);
	await page.getByLabel('Password').fill(e2ePassword);
	await page.getByRole('button', { name: 'Sign in' }).click();
	await page.waitForURL('/');
	await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
}

async function manifestTitles(page: Page): Promise<string[]> {
	return page.evaluate(async () => {
		const db = await new Promise<IDBDatabase>((resolve, reject) => {
			const request = indexedDB.open('music-cache');
			request.onsuccess = () => resolve(request.result);
			request.onerror = () => reject(request.error);
		});
		try {
			const rows = await new Promise<{ title?: string }[]>((resolve, reject) => {
				const request = db
					.transaction('downloadManifests', 'readonly')
					.objectStore('downloadManifests')
					.getAll();
				request.onsuccess = () => resolve(request.result as { title?: string }[]);
				request.onerror = () => reject(request.error);
			});
			return rows.map((row) => row.title ?? '');
		} finally {
			db.close();
		}
	});
}

test.describe('Download Liked Songs', () => {
	test('is offered only in the installed app', async ({ page }) => {
		await signIn(page);
		await page.goto('/settings');
		await expect(page.getByRole('heading', { level: 2, name: 'Downloads' })).toBeVisible();
		await expect(page.getByRole('switch', { name: 'Download Liked Songs automatically' })).toHaveCount(0);
	});

	test('downloads liked songs, old and new, and leaves the rest', async ({ page }) => {
		await page.addInitScript(() => {
			Object.defineProperty(navigator, 'standalone', { value: true, configurable: true });
		});
		await signIn(page);
		await page.goto('/album/alb-1');
		const rows = page.locator('.track-row');
		await expect(rows.first()).toBeVisible();
		const likedTitle = (await rows.first().locator('.title-label').innerText()).trim();
		const otherTitle = (await rows.nth(1).locator('.title-label').innerText()).trim();
		const heart = rows.first().locator('.heart');
		if ((await heart.getAttribute('aria-pressed')) !== 'true') await heart.click();
		await expect(heart).toHaveAttribute('aria-pressed', 'true');

		// Another spec may have left the next song liked: start it unliked.
		const next = rows.nth(1).locator('.heart');
		if ((await next.getAttribute('aria-pressed')) === 'true') {
			await next.click();
			await expect(next).toHaveAttribute('aria-pressed', 'false');
		}

		await page.goto('/settings');
		const toggle = page.getByRole('switch', { name: 'Download Liked Songs automatically' });
		await expect(toggle).toBeVisible();
		await expect(toggle).toHaveAttribute('aria-checked', 'false');
		await toggle.click();
		await expect(toggle).toHaveAttribute('aria-checked', 'true');
		await expect.poll(() => manifestTitles(page), { timeout: 60_000 }).toContain(likedTitle);
		expect(await manifestTitles(page)).not.toContain(otherTitle);

		// A like made afterwards downloads too, with no tap on Download.
		await page.goto('/album/alb-1');
		const second = page.locator('.track-row').nth(1).locator('.heart');
		await second.click();
		await expect(second).toHaveAttribute('aria-pressed', 'true');
		await expect.poll(() => manifestTitles(page), { timeout: 60_000 }).toContain(otherTitle);

		// The choice survives a reload.
		await page.goto('/settings');
		await expect(
			page.getByRole('switch', { name: 'Download Liked Songs automatically' })
		).toHaveAttribute('aria-checked', 'true');

		// Restore the shared fixture account: auto-download off, second song
		// back to its seed-unliked state.
		await page.getByRole('switch', { name: 'Download Liked Songs automatically' }).click();
		await expect(
			page.getByRole('switch', { name: 'Download Liked Songs automatically' })
		).toHaveAttribute('aria-checked', 'false');
		await page.goto('/album/alb-1');
		const secondAgain = page.locator('.track-row').nth(1).locator('.heart');
		const removed = page.waitForResponse(
			(response) =>
				response.url().endsWith('/api/v1/tracks/trk-102/favorite') &&
				response.request().method() === 'DELETE'
		);
		await secondAgain.click();
		expect((await removed).ok()).toBe(true);
		await expect(secondAgain).toHaveAttribute('aria-pressed', 'false');
	});
});
