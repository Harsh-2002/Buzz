import { expect, test, type Page } from '@playwright/test';
import { e2ePassword, e2eUsername } from './e2e-env.ts';

async function startPlaying(page: Page): Promise<void> {
	await page.goto('/setup');
	await page.getByLabel('Username').fill(e2eUsername);
	await page.getByLabel('Password').fill(e2ePassword);
	await page.getByRole('button', { name: 'Sign in' }).click();
	await page.waitForURL('/');
	await page.goto('/album/alb-1');
	await page.locator('.album-hero .button--primary', { hasText: 'Play' }).click();
	await expect(page.locator('.player .title')).not.toHaveText('');
	await page.evaluate(() => {
		(window as unknown as { __vt: string[] }).__vt = [];
		new MutationObserver(() => {
			const value = document.documentElement.dataset.vt;
			const log = (window as unknown as { __vt: string[] }).__vt;
			if (value && log[log.length - 1] !== value) log.push(value);
		}).observe(document.documentElement, { attributes: true, attributeFilter: ['data-vt'] });
	});
}

const seen = (page: Page) => page.evaluate(() => (window as unknown as { __vt: string[] }).__vt);

test.describe('Now Playing opens and closes with a soft transition', () => {
	test('phone: open grows the cover, close shrinks it back, and the flag clears', async ({ page }) => {
		await page.setViewportSize({ width: 390, height: 844 });
		await startPlaying(page);
		await page.locator('.player .meta').click();
		await page.waitForURL('**/now-playing');
		await expect.poll(() => seen(page)).toContain('open');
		await expect(page.locator('html')).not.toHaveAttribute('data-vt', /./);
		await page.getByRole('button', { name: /Back|Close|Collapse/i }).first().click();
		await expect(page).not.toHaveURL(/now-playing/);
		await expect.poll(() => seen(page)).toContain('close');
		await expect(page.locator('html')).not.toHaveAttribute('data-vt', /./);
		await expect(page.locator('.player .title')).not.toHaveText('');
	});

	test('reduced motion: no transition is started', async ({ page }) => {
		await page.emulateMedia({ reducedMotion: 'reduce' });
		await page.setViewportSize({ width: 390, height: 844 });
		await startPlaying(page);
		await page.locator('.player .meta').click();
		await page.waitForURL('**/now-playing');
		expect(await seen(page)).toEqual([]);
	});
});
