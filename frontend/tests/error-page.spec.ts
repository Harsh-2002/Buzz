import { expect, test } from '@playwright/test';
import { e2ePassword, e2eUsername } from './e2e-env.ts';

test('an unknown page shows the in-app not-found page and keeps the navigation', async ({ page }) => {
	await page.setViewportSize({ width: 390, height: 844 });
	await page.goto('/setup');
	await page.getByLabel('Username').fill(e2eUsername);
	await page.getByLabel('Password').fill(e2ePassword);
	await page.getByRole('button', { name: 'Sign in' }).click();
	await page.waitForURL('/');
	await page.goto('/this-page-does-not-exist');
	await expect(page.getByRole('heading', { level: 1, name: 'Page not found' })).toBeVisible();
	await expect(page.locator('nav.app-nav')).toBeVisible();
	await expect(page.getByText('Internal Error')).toHaveCount(0);
	// The card is centred and nothing overflows a 320 px screen at large text.
	await page.setViewportSize({ width: 320, height: 640 });
	await page.addStyleTag({ content: 'html { font-size: 200% }' });
	const overflow = await page.evaluate(
		() => document.documentElement.scrollWidth - document.documentElement.clientWidth
	);
	expect(overflow).toBeLessThanOrEqual(0);
	await page.getByRole('link', { name: 'Go to Home' }).click();
	await page.waitForURL('/');
	await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
});
