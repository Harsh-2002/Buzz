import { expect, test, type Page } from '@playwright/test';
import { e2ePassword, e2eUsername } from './e2e-env.ts';

async function signIn(page: Page): Promise<void> {
	await page.goto('/setup');
	const button = page.getByRole('button', { name: 'Sign in' });
	await button.waitFor({ state: 'visible' });
	await page.getByLabel('Username').fill(e2eUsername);
	await page.getByLabel('Password').fill(e2ePassword);
	await button.click();
	await page.waitForURL('/');
	await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
}

test('Recently added "See all" opens the albums sorted by recently added', async ({ page }) => {
	await signIn(page);
	const shelf = page.locator('section', {
		has: page.getByRole('heading', { level: 2, name: 'Recently added' })
	});
	const link = shelf.getByRole('link', { name: 'See all' });
	await expect(link).toHaveAttribute('href', '/library/albums?sort=added&order=desc');
	await link.click();
	await expect(page).toHaveURL(/\/library\/albums\?sort=added&order=desc/);
	await expect(page.getByRole('heading', { level: 1, name: 'Albums' })).toBeVisible();
	await expect(page.getByLabel('Sort albums')).toHaveValue('added:desc');
});
