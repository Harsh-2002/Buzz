import { expect, test, type Page } from '@playwright/test';
import { e2ePassword, e2eUsername } from './e2e-env.ts';

test.use({ hasTouch: true, isMobile: true });

async function openAppearance(page: Page): Promise<void> {
	await page.goto('/setup');
	await page.getByLabel('Username').fill(e2eUsername);
	await page.getByLabel('Password').fill(e2ePassword);
	await page.getByRole('button', { name: 'Sign in', exact: true }).click();
	await page.waitForURL('/');
	await page.goto('/settings');
	await expect(page.getByRole('group', { name: 'Day palette' })).toBeEnabled();
}

async function chooseMode(page: Page, label: 'System' | 'Light' | 'Dark'): Promise<void> {
	const saved = page.waitForResponse((response) =>
		response.url().endsWith('/preferences/appearance') && response.request().method() === 'PUT'
	);
	await page.getByRole('group', { name: 'Theme' }).locator('label', { hasText: label }).click();
	expect((await saved).ok()).toBe(true);
}

async function choose(page: Page, slot: 'Day' | 'Night', name: string): Promise<void> {
	const group = page.getByRole('group', { name: `${slot} palette` });
	const saved = page.waitForResponse((response) =>
		response.url().endsWith('/preferences/appearance') && response.request().method() === 'PUT'
	);
	await group.getByRole('radio', { name }).check();
	expect((await saved).ok()).toBe(true);
	await expect(page.getByRole('status').filter({ hasText: 'Palettes sync' })).toBeVisible();
}

test('applies a cross-tab palette before the server responds', async ({ page }) => {
	await openAppearance(page);
	await page.emulateMedia({ colorScheme: 'dark' });
	const second = await page.context().newPage();
	await second.emulateMedia({ colorScheme: 'dark' });
	await second.goto('/settings');
	await expect(second.getByRole('group', { name: 'Day palette' })).toBeEnabled();
	// The server is unavailable for the receiving tab; only the cached value
	// from the storage event can update it.
	await second.route('**/api/v1/preferences/appearance', (route) =>
		route.request().method() === 'GET'
			? route.fulfill({
					status: 503,
					json: { error: { code: 'unavailable', message: 'Unavailable' } }
				})
			: route.continue()
	);
	await choose(page, 'Night', 'Lilac');
	await expect(second.locator('html')).toHaveAttribute('data-palette', 'lilac');
	await choose(page, 'Night', 'Classic');
	await expect(second.locator('html')).toHaveAttribute('data-palette', 'classic');
	await second.close();
});

test('syncs day and night palettes and the theme mode between devices', async ({
	page,
	browser,
	baseURL
}) => {
	await page.setViewportSize({ width: 390, height: 844 });
	const laptop = await browser.newContext({
		baseURL,
		ignoreHTTPSErrors: true,
		viewport: { width: 1280, height: 900 },
		colorScheme: 'light'
	});
	try {
		const second = await laptop.newPage();
		await openAppearance(page);
		await openAppearance(second);
		// Both start on the account's System mode: the phone follows its
		// (dark) device, the laptop its (light) one.
		await page.emulateMedia({ colorScheme: 'dark' });
		await expect(page.locator('html')).toHaveAttribute('data-theme-mode', 'system');
		await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark');
		await expect(second.locator('html')).toHaveAttribute('data-theme-mode', 'system');
		await expect(second.locator('html')).toHaveAttribute('data-theme', 'light');

		// The mode is account state: a change on one device reaches the
		// other on its next focus refresh, in both directions.
		await chooseMode(page, 'Light');
		await expect(page.locator('html')).toHaveAttribute('data-theme-mode', 'light');
		await second.evaluate(() => window.dispatchEvent(new Event('focus')));
		await expect(second.locator('html')).toHaveAttribute('data-theme-mode', 'light');
		await expect(second.getByRole('radio', { name: 'Light' })).toBeChecked();

		await chooseMode(second, 'Dark');
		await expect(second.locator('html')).toHaveAttribute('data-theme-mode', 'dark');
		await page.evaluate(() => window.dispatchEvent(new Event('focus')));
		await expect(page.locator('html')).toHaveAttribute('data-theme-mode', 'dark');
		await expect(page.getByRole('radio', { name: 'Dark' })).toBeChecked();

		// Back to System on one device syncs too; System then follows each
		// device's own colour scheme again.
		await chooseMode(second, 'System');
		await page.evaluate(() => window.dispatchEvent(new Event('focus')));
		await expect(page.locator('html')).toHaveAttribute('data-theme-mode', 'system');
		await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark');
		await expect(second.locator('html')).toHaveAttribute('data-theme', 'light');

		await choose(page, 'Night', 'Lilac');
		await expect(page.locator('html')).toHaveAttribute('data-palette', 'lilac');
		await expect(page.locator('meta[name="theme-color"]')).toHaveAttribute('content', '#1b1623');
		await second.evaluate(() => window.dispatchEvent(new Event('focus')));
		await expect(second.getByRole('group', { name: 'Night palette' })
			.getByRole('radio', { name: 'Lilac' })).toBeChecked();
		await expect(second.locator('html')).toHaveAttribute('data-theme', 'light');

		await choose(second, 'Day', 'Ocean');
		await expect(second.locator('meta[name="theme-color"]')).toHaveAttribute('content', '#edf4f7');
		await page.evaluate(() => window.dispatchEvent(new Event('focus')));
		await expect(page.getByRole('group', { name: 'Day palette' })
			.getByRole('radio', { name: 'Ocean' })).toBeChecked();
		await expect(page.locator('html')).toHaveAttribute('data-palette', 'lilac');

		await second.emulateMedia({ colorScheme: 'dark' });
		await expect(second.locator('html')).toHaveAttribute('data-palette', 'lilac');
		await second.reload();
		await expect(second.locator('html')).toHaveAttribute('data-palette', 'lilac');
		await expect(second.locator('html')).toHaveAttribute('data-theme-mode', 'system');

		await page.goto('/album/alb-1');
		await page.getByRole('group', { name: 'Album actions' })
			.getByRole('button', { name: 'Play', exact: true }).click();
		await expect(page.locator('.player .title')).toHaveText('Glass Meridian');
		await page.locator('.player .meta').click();
		await expect(page.locator('meta[name="theme-color"]')).not.toHaveAttribute('content', '#1b1623');
		await page.locator('.now .top').getByRole('link', { name: 'Queue' }).click();
		await expect(page.locator('meta[name="theme-color"]')).toHaveAttribute('content', '#1b1623');
		// This page is phone-sized (390px above): Settings is the upper-nav item.
		await page.locator('nav.app-nav .nav-list')
			.getByRole('link', { name: 'Settings', exact: true }).click();

		await page.setViewportSize({ width: 320, height: 568 });
		await page.addStyleTag({ content: 'html { font-size: 200%; --safe-left: 12px; --safe-right: 12px; }' });
		expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(320);

		const routePattern = '**/api/v1/preferences/appearance';
		await page.route(routePattern, (route) => route.request().method() === 'PUT'
			? route.fulfill({ status: 503, json: { error: { code: 'internal', message: 'Unavailable' } } })
			: route.continue());
		const night = page.getByRole('group', { name: 'Night palette' });
		await night.getByRole('radio', { name: 'Mono (default)' }).click();
		await expect(page.getByRole('status').filter({ hasText: 'Couldn’t save' })).toBeVisible();
		await expect(night.getByRole('radio', { name: 'Lilac' })).toBeChecked();
		await expect(page.locator('html')).toHaveAttribute('data-palette', 'lilac');
		await page.unroute(routePattern);

		await choose(page, 'Day', 'Mono (default)');
		await choose(page, 'Night', 'Mono (default)');
		// Leave the shared account on System mode for later spec files.
		await page.evaluate(() => window.dispatchEvent(new Event('focus')));
		await expect(page.getByRole('radio', { name: 'System' })).toBeChecked();
	} finally {
		await laptop.close();
	}
});

test('a failed theme-mode save reverts optimistically with the quiet notice', async ({ page }) => {
	await openAppearance(page);
	const before = await page.evaluate(() => document.documentElement.dataset.themeMode);
	const target = before === 'light' ? 'System' : 'Light';
	await expect(page.getByRole('radio', { name: target })).not.toBeChecked();
	const routePattern = '**/api/v1/preferences/appearance';
	await page.route(routePattern, (route) => route.request().method() === 'PUT'
		? route.fulfill({ status: 503, json: { error: { code: 'internal', message: 'Unavailable' } } })
		: route.continue());
	await page.getByRole('group', { name: 'Theme' }).locator('label', { hasText: target }).click();
	await expect(page.getByRole('status').filter({ hasText: 'Couldn’t save this theme.' })).toBeVisible();
	await expect(page.locator('html')).toHaveAttribute('data-theme-mode', before ?? 'system');
	await page.unroute(routePattern);
});

test('iOS standalone shows the versioned re-add banner once; a browser tab never does', async ({
	browser,
	baseURL
}) => {
	if (!baseURL) throw new Error('Fixture base URL is required.');
	const bannerText =
		'Remove and re-add the app to your Home Screen to drop its old launch screen.';
	const userAgent =
		'Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Mobile/15E148 Safari/604.1';
	const installed = await browser.newContext({
		baseURL,
		viewport: { width: 390, height: 844 },
		isMobile: true,
		hasTouch: true,
		userAgent
	});
	try {
		const page = await installed.newPage();
		await page.addInitScript(() => {
			Object.defineProperty(navigator, 'standalone', { value: true, configurable: true });
		});
		await openAppearance(page);
		const banner = page.getByText(bannerText);
		await expect(banner).toBeVisible();
		await page.getByRole('button', { name: 'Dismiss' }).click();
		await expect(banner).toHaveCount(0);
		await page.reload();
		await expect(page.getByRole('group', { name: 'Day palette' })).toBeEnabled();
		await expect(page.getByText(bannerText)).toHaveCount(0);
	} finally {
		await installed.close();
	}

	const tab = await browser.newContext({
		baseURL,
		viewport: { width: 390, height: 844 },
		isMobile: true,
		hasTouch: true,
		userAgent
	});
	try {
		const page = await tab.newPage();
		await openAppearance(page);
		await expect(page.getByText(bannerText)).toHaveCount(0);
	} finally {
		await tab.close();
	}
});
