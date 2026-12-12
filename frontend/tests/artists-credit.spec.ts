import { expect, test, type Page } from '@playwright/test';
import { e2ePassword, e2eUsername } from './e2e-env.ts';

// Runs only under playwright.credit.config.ts, against a derived library with a
// credit-string artist that owns one track and no albums.
const CREDIT_NAME = 'Aster Vale feat. Brine Harbor';
// A ";"-joined collaboration with its own album: Jellyfin tags it as one artist.
const JOINED_NAME = 'Aster Vale; Brine Harbor';

async function signIn(page: Page): Promise<void> {
	await page.goto('/setup');
	const button = page.getByRole('button', { name: 'Sign in' });
	await button.waitFor({ state: 'visible' });
	await page.getByLabel('Username').fill(e2eUsername);
	await page.getByLabel('Password').fill(e2ePassword);
	await button.click();
	await page.waitForURL('/');
}

test('Artists lists album artists only; the credit artist stays reachable', async ({ page }) => {
	await signIn(page);

	const requests: string[] = [];
	page.on('request', (request) => {
		const url = new URL(request.url());
		if (url.pathname === '/api/v1/artists') requests.push(url.search);
	});

	for (const width of [390, 1024]) {
		await page.setViewportSize({ width, height: 900 });
		await page.goto('/library/artists');
		await expect(page.getByRole('heading', { name: 'Artists', exact: true })).toBeVisible();
		await expect(page.locator('.artist-card')).toHaveCount(6);
		await expect(page.getByText('6 artists')).toBeVisible();
		await expect(page.locator('.artist-card', { hasText: 'Aster Vale' })).toHaveCount(1);
		await expect(page.locator('.artist-card', { hasText: 'feat.' })).toHaveCount(0);
		await expect(page.getByText(CREDIT_NAME)).toHaveCount(0);
		// Both people are listed, so their joined credit is not listed beside them.
		await expect(page.locator('.artist-card', { hasText: 'Aster Vale;' })).toHaveCount(0);
		await expect(page.getByText(JOINED_NAME)).toHaveCount(0);
	}
	expect(requests.length).toBeGreaterThan(0);
	expect(requests.every((search) => new URLSearchParams(search).get('albumArtists') === 'true')).toBe(
		true
	);

	// Still reachable from the track's artist link.
	await page.goto('/album/alb-1');
	const link = page.locator('.track-row .artist-link', { hasText: CREDIT_NAME });
	await expect(link).toBeVisible();
	await link.click();
	await expect(page).toHaveURL(/\/artist\/art-7$/);
	await expect(page.getByRole('heading', { level: 1, name: CREDIT_NAME })).toBeVisible();

	// The joined credit keeps its album credit and its own artist page.
	await page.goto('/album/alb-7');
	const joinedLink = page.getByRole('link', { name: JOINED_NAME }).first();
	await expect(joinedLink).toBeVisible();
	await joinedLink.click();
	await expect(page).toHaveURL(/\/artist\/art-8$/);
	await expect(page.getByRole('heading', { level: 1, name: JOINED_NAME })).toBeVisible();

	// And from search, which does not send the album-artists filter.
	await page.goto('/search?q=feat.+brine&type=artists');
	await expect(
		page.getByRole('region', { name: 'Search results' }).getByText(CREDIT_NAME).first()
	).toBeVisible();
});
