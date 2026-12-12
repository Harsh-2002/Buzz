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

function projectionBuilding(retryAfter = '0'): {
	status: number;
	headers: Record<string, string>;
	body: string;
} {
	return {
		status: 503,
		headers: { 'Content-Type': 'application/json', 'Retry-After': retryAfter },
		body: JSON.stringify({
			error: {
				code: 'projection_building',
				message: 'Preparing your music…',
				retryable: true
			}
		})
	};
}

async function albumsReady(page: Page, timeout = 10_000): Promise<void> {
	await expect(page.getByRole('heading', { level: 1, name: 'Albums' })).toBeVisible({ timeout });
	await expect(page.locator('.album-grid .album-card')).toHaveCount(6);
}

test('first sign-in shows the preparing state until Home is ready', async ({ page }) => {
	test.setTimeout(45_000);
	await signIn(page);

	await page.goto('/settings');
	await page.getByRole('button', { name: 'Sign out' }).click();
	await page.waitForURL('/setup');

	let homeCalls = 0;
	await page.route('**/api/v1/home*', async (route) => {
		homeCalls += 1;
		if (homeCalls <= 4) {
			await route.fulfill(projectionBuilding());
			return;
		}
		await route.continue();
	});

	await page.getByLabel('Username').fill(e2eUsername);
	await page.getByLabel('Password').fill(e2ePassword);
	await page.getByRole('button', { name: 'Sign in' }).click();
	await expect(
		page.getByRole('heading', { level: 1, name: 'Preparing your music…' })
	).toBeVisible();
	await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible({
		timeout: 15_000
	});
	await expect(page.getByRole('heading', { name: 'Something went wrong' })).toHaveCount(0);
	expect(homeCalls).toBeGreaterThanOrEqual(5);
});

test('shows the calm preparing state while the projection is building', async ({ page }) => {
	let calls = 0;
	let release: () => void = () => {};
	const gate = new Promise<void>((resolve) => {
		release = resolve;
	});
	await page.route('**/api/v1/albums*', async (route) => {
		calls += 1;
		if (calls === 1) {
			await route.fulfill(projectionBuilding());
			return;
		}
		if (calls === 2) {
			await gate;
			await route.fulfill(projectionBuilding());
			return;
		}
		await route.continue();
	});

	await signIn(page);
	await page.goto('/library/albums');
	const boot = page.locator('#music-boot');
	await expect(boot).toContainText('Preparing your music…');
	await expect(page.getByRole('heading', { name: 'Something went wrong' })).toHaveCount(0);

	release();
	await albumsReady(page);
	expect(calls).toBeGreaterThanOrEqual(3);
});

test('keeps retrying on a time budget and succeeds on the sixth attempt', async ({ page }) => {
	test.setTimeout(45_000);
	let calls = 0;
	let firstCallAt = 0;
	await page.route('**/api/v1/albums*', async (route) => {
		calls += 1;
		if (!firstCallAt) firstCallAt = Date.now();
		if (calls <= 5) {
			await route.fulfill(projectionBuilding());
			return;
		}
		await route.continue();
	});

	await signIn(page);
	await page.goto('/library/albums');
	// Five building responses back off for about ten seconds in total, so the
	// default ten second wait left no margin under load.
	await albumsReady(page, 25_000);

	expect(calls).toBe(6);
	const elapsed = Date.now() - firstCallAt;
	expect(elapsed).toBeGreaterThan(4_000);
	expect(elapsed).toBeLessThan(20_000);
	await expect(page.getByRole('heading', { name: 'Something went wrong' })).toHaveCount(0);
});

test('shows the preparing error only after the retry budget', async ({ page }) => {
	test.setTimeout(70_000);
	let calls = 0;
	let firstCallAt = 0;
	await page.route('**/api/v1/albums*', async (route) => {
		calls += 1;
		if (!firstCallAt) firstCallAt = Date.now();
		await route.fulfill(projectionBuilding());
	});

	await signIn(page);
	await page.goto('/library/albums');

	// Well past the old fixed three retries (~3.5 s), the app is still calm.
	await page.waitForTimeout(8_000);
	await expect(page.locator('#music-boot')).toContainText('Preparing your music…');
	await expect(page.getByRole('heading', { name: 'Something went wrong' })).toHaveCount(0);

	await expect(page.getByRole('heading', { name: 'Something went wrong' })).toBeVisible({
		timeout: 40_000
	});
	await expect(
		page.getByText('Your music library is still being prepared. Try again in a moment.')
	).toBeVisible();
	await expect(page.getByRole('button', { name: 'Retry' })).toBeVisible();

	expect(Date.now() - firstCallAt).toBeGreaterThanOrEqual(28_000);
	expect(calls).toBeGreaterThanOrEqual(8);
});

test('a hover prefetch survives the click while the projection builds', async ({ page }) => {
	test.setTimeout(45_000);
	let calls = 0;
	await page.route('**/api/v1/albums*', async (route) => {
		calls += 1;
		if (calls <= 2) {
			await route.fulfill(projectionBuilding());
			return;
		}
		await route.continue();
	});

	await signIn(page);
	const library = page.getByRole('link', { name: 'Library', exact: true });
	await library.hover();
	await expect.poll(() => calls, { timeout: 10_000 }).toBeGreaterThanOrEqual(1);
	await library.click();

	await albumsReady(page);
	await expect(page.getByRole('heading', { name: 'Something went wrong' })).toHaveCount(0);
	expect(calls).toBeGreaterThanOrEqual(3);
});

test('stops retrying when the user navigates away', async ({ page }) => {
	test.setTimeout(45_000);
	let calls = 0;
	await page.route('**/api/v1/albums*', async (route) => {
		calls += 1;
		await route.fulfill(projectionBuilding());
	});

	await signIn(page);
	await page.getByRole('link', { name: 'Library', exact: true }).click();
	await expect.poll(() => calls, { timeout: 10_000 }).toBeGreaterThanOrEqual(2);
	await expect(page.locator('.preparing-status')).toContainText('Preparing your music…');

	// Default desktop viewport: Settings is the sidebar account row.
	await page.locator('nav.app-nav .sidebar-foot a.account').click();
	await expect(page.getByRole('heading', { level: 1, name: 'Settings' })).toBeVisible();
	await expect(page.locator('.preparing-status')).toHaveCount(0);
	const afterNavigation = calls;
	await page.waitForTimeout(3_000);

	expect(calls).toBe(afterNavigation);
	await expect(page.getByRole('heading', { name: 'Something went wrong' })).toHaveCount(0);
});

test('does not serve cached albums after an authoritative 404', async ({ page }) => {
	let deny = false;
	await page.route('**/api/v1/albums*', async (route) => {
		if (!deny) {
			await route.continue();
			return;
		}
		await route.fulfill({
			status: 404,
			headers: { 'Content-Type': 'application/json' },
			body: JSON.stringify({
				error: { code: 'not_found', message: 'Not found.', retryable: false }
			})
		});
	});

	await signIn(page);
	await page.goto('/library/albums');
	await expect(page.locator('.album-grid .album-card')).toHaveCount(6);

	deny = true;
	await page.reload();
	await expect(page.getByRole('heading', { name: 'Something went wrong' })).toBeVisible();
	await expect(page.locator('.album-card')).toHaveCount(0);
});
