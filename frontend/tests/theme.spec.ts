import { expect, test, type Page } from '@playwright/test';
import { e2ePassword, e2eSecondPassword, e2eSecondUsername, e2eUsername } from './e2e-env.ts';

declare global {
	interface Window {
		__themeSeen?: { value: string; bootColor: string } | null;
	}
}

async function signIn(page: Page, username = e2eUsername, password = e2ePassword): Promise<void> {
	await page.goto('/setup');
	await page.getByLabel('Username').fill(username);
	await page.getByLabel('Password').fill(password);
	await page.getByRole('button', { name: 'Sign in' }).click();
	await page.waitForURL('/');
	await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
}

/** Save a mode on the account through the API (the theme store is bypassed,
 * so also refresh the per-account cache the boot script reads). */
async function setAccountMode(page: Page, mode: string): Promise<void> {
	await page.evaluate(async (value) => {
		const state = await (await fetch('/api/v1/auth/state')).json();
		const response = await fetch('/api/v1/preferences/appearance', {
			method: 'PUT',
			headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': state.csrfToken },
			body: JSON.stringify({ mode: value })
		});
		if (!response.ok) throw new Error(`mode PUT ${response.status}`);
		const raw = localStorage.getItem('music.account.v1');
		const accountKey = raw ? (JSON.parse(raw).accountKey as string) : null;
		if (accountKey) {
			const cached = JSON.parse(localStorage.getItem('music.appearance.' + accountKey) ?? 'null');
			localStorage.setItem(
				'music.appearance.' + accountKey,
				JSON.stringify({
					palettes: cached?.palettes ?? { day: 'mono', night: 'mono' },
					mode: value,
					modeSet: true
				})
			);
		}
	}, mode);
}

async function accountAppearance(page: Page): Promise<{ mode: string; modeSet: boolean }> {
	return page.evaluate(async () => {
		const response = await fetch('/api/v1/preferences/appearance');
		return response.json();
	});
}

function waitForModePut(page: Page): Promise<import('@playwright/test').Response> {
	return page.waitForResponse(
		(response) =>
			response.url().endsWith('/preferences/appearance') && response.request().method() === 'PUT'
	);
}

test('signed out defaults to System+Mono, follows the colour scheme both ways, and ignores legacy/stale caches', async ({
	page
}) => {
	// A legacy local choice and a stale per-account cache are both present,
	// but with no authenticated cached account the sign-in page must ignore
	// them: System mode with the Mono pair.
	await page.addInitScript(() => {
		localStorage.setItem('music-theme', 'light');
		localStorage.setItem(
			'music.appearance.acct-stale',
			JSON.stringify({
				palettes: { day: 'ocean', night: 'lilac' },
				mode: 'light',
				modeSet: true
			})
		);
	});
	await page.emulateMedia({ colorScheme: 'dark' });
	await page.goto('/setup');
	await expect(page.getByRole('heading', { name: 'Sign in with Jellyfin' })).toBeVisible();
	await expect(page.locator('html')).toHaveAttribute('data-theme-mode', 'system');
	await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark');
	await expect(page.locator('html')).toHaveAttribute('data-palette', 'mono');
	await expect(page.locator('meta[name="theme-color"]')).toHaveAttribute('content', '#141414');
	await expect(page.locator('meta[name="color-scheme"]')).toHaveAttribute('content', 'dark');
	await expect(page.locator('meta[name="apple-mobile-web-app-status-bar-style"]')).toHaveAttribute(
		'content',
		'black-translucent'
	);
	expect(await page.evaluate(() => getComputedStyle(document.body).backgroundColor)).toBe(
		'rgb(20, 20, 20)'
	);

	await page.emulateMedia({ colorScheme: 'light' });
	await expect(page.locator('html')).toHaveAttribute('data-theme', 'light');
	await expect(page.locator('html')).toHaveAttribute('data-theme-mode', 'system');
	await expect(page.locator('meta[name="theme-color"]')).toHaveAttribute('content', '#f4f4f4');
	await expect(page.locator('meta[name="color-scheme"]')).toHaveAttribute('content', 'light');
	await expect(page.locator('meta[name="apple-mobile-web-app-status-bar-style"]')).toHaveAttribute(
		'content',
		'default'
	);
	// The flip animates for ~260ms; poll until the canvas settles.
	await expect
		.poll(() => page.evaluate(() => getComputedStyle(document.body).backgroundColor))
		.toBe('rgb(244, 244, 244)');

	await page.emulateMedia({ colorScheme: 'dark' });
	await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark');
	await expect(page.locator('meta[name="theme-color"]')).toHaveAttribute('content', '#141414');
	// The legacy key is untouched while signed out: it is only a seed for a
	// later signed-in load, never a live source of truth.
	expect(await page.evaluate(() => localStorage.getItem('music-theme'))).toBe('light');
});

test('a returning account boots from its per-account cache before hydration, then signed-out state overrides a stale account', async ({
	page
}) => {
	await page.addInitScript(() => {
		localStorage.setItem('music-theme', 'dark');
		localStorage.setItem(
			'music.account.v1',
			JSON.stringify({ authenticated: true, accountKey: 'acct-boot' })
		);
		localStorage.setItem(
			'music.appearance.acct-boot',
			JSON.stringify({
				palettes: { day: 'ocean', night: 'lilac' },
				mode: 'light',
				modeSet: true
			})
		);
		window.__themeSeen = null;
		const record = () => {
			const value = document.documentElement?.dataset.theme;
			const boot = document.getElementById('music-boot');
			if (!value || !boot || window.__themeSeen) return;
			window.__themeSeen = {
				value,
				bootColor: getComputedStyle(boot).backgroundColor
			};
		};
		record();
		new MutationObserver(record).observe(document, {
			subtree: true,
			childList: true,
			attributes: true,
			attributeFilter: ['data-theme']
		});
	});

	await page.goto('/setup');
	await expect(page.getByRole('heading', { name: 'Sign in with Jellyfin' })).toBeVisible();
	// First paint: the cached account mode/palette (Ocean day), not the
	// legacy key's Dark and not the Mono default.
	const seen = await page.evaluate(() => window.__themeSeen);
	expect(seen).not.toBeNull();
	expect(seen!.value).toBe('light');
	expect(seen!.bootColor).toBe('rgb(237, 244, 247)');
	// Once the app learns this browser is signed out, the sign-in page is
	// System+Mono again.
	await expect(page.locator('html')).toHaveAttribute('data-theme-mode', 'system');
	await expect(page.locator('html')).toHaveAttribute('data-palette', 'mono');
});

test('migration: no legacy local mode leaves a new account on System, unset on the server', async ({
	browser,
	baseURL
}) => {
	if (!baseURL) throw new Error('Fixture base URL is required.');
	const ctx = await browser.newContext({ baseURL });
	try {
		const page = await ctx.newPage();
		await signIn(page, e2eSecondUsername, e2eSecondPassword);
		await expect(page.locator('html')).toHaveAttribute('data-theme-mode', 'system');
		expect(await accountAppearance(page)).toMatchObject({ mode: 'system', modeSet: false });
		expect(await page.evaluate(() => localStorage.getItem('music-theme'))).toBeNull();
	} finally {
		await ctx.close();
	}
});

test('migration: a legacy local mode seeds an account with no saved mode exactly once', async ({
	page
}) => {
	await page.goto('/setup');
	await expect(page.getByRole('heading', { name: 'Sign in with Jellyfin' })).toBeVisible();
	// The pre-release browser choice, recorded before this sign-in.
	await page.evaluate(() => localStorage.setItem('music-theme', 'light'));
	await page.getByLabel('Username').fill(e2eSecondUsername);
	await page.getByLabel('Password').fill(e2eSecondPassword);
	await page.getByRole('button', { name: 'Sign in' }).click();
	await page.waitForURL('/');
	await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
	// Seeded from the local key, then the local key is gone for good.
	await expect(page.locator('html')).toHaveAttribute('data-theme-mode', 'light');
	await expect(page.locator('html')).toHaveAttribute('data-theme', 'light');
	expect(await page.evaluate(() => localStorage.getItem('music-theme'))).toBeNull();
	expect(await accountAppearance(page)).toMatchObject({ mode: 'light', modeSet: true });
	// Leave this fixture account on System mode for later tests.
	await setAccountMode(page, 'system');
});

test('switches themes, keeps fixed chrome stable, and uses inline storage feedback', async ({
	page
}) => {
	await page.setViewportSize({ width: 390, height: 844 });
	await signIn(page);
	await page.goto('/settings');
	await expect(page.getByRole('heading', { level: 1, name: 'Settings' })).toBeVisible();

	const player = page.locator('.player');
	const nav = page.locator('nav.app-nav');
	const playerBefore = await player.boundingBox();
	const navBefore = await nav.boundingBox();

	const themeGroup = page.getByRole('group', { name: 'Theme' });
	let saved = waitForModePut(page);
	await themeGroup.locator('label', { hasText: 'Light' }).click();
	expect((await saved).ok()).toBe(true);
	await expect(page.locator('html')).toHaveAttribute('data-theme', 'light');
	await expect(page.locator('html')).toHaveAttribute('data-theme-mode', 'light');
	// The mode lives on the account now; nothing writes the legacy key.
	expect(await page.evaluate(() => localStorage.getItem('music-theme'))).toBeNull();
	expect(await accountAppearance(page)).toMatchObject({ mode: 'light', modeSet: true });
	await expect(page.locator('meta[name="theme-color"]')).toHaveAttribute('content', '#f4f4f4');
	expect(await player.boundingBox()).toEqual(playerBefore);
	expect(await nav.boundingBox()).toEqual(navBefore);

	const lightRadio = page.getByRole('radio', { name: 'Light' });
	await lightRadio.focus();
	await expect(lightRadio).toBeFocused();
	saved = waitForModePut(page);
	await page.keyboard.press('ArrowRight');
	expect((await saved).ok()).toBe(true);
	await expect(page.getByRole('radio', { name: 'Dark' })).toBeChecked();
	await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark');
	await page.waitForTimeout(300);
	expect(await page.evaluate(() => getComputedStyle(document.body).backgroundColor)).toBe(
		'rgb(20, 20, 20)'
	);

	await page.emulateMedia({ colorScheme: 'light' });
	saved = waitForModePut(page);
	await themeGroup.locator('label', { hasText: 'System' }).click();
	expect((await saved).ok()).toBe(true);
	await expect(page.locator('html')).toHaveAttribute('data-theme', 'light');
	await expect(page.locator('html')).toHaveAttribute('data-theme-mode', 'system');
	await page.emulateMedia({ colorScheme: 'dark' });
	await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark');
	expect(await player.boundingBox()).toEqual(playerBefore);
	expect(await nav.boundingBox()).toEqual(navBefore);

	await page.getByRole('button', { name: 'Clear saved library' }).click();
	const feedback = page
		.getByRole('status')
		.filter({ hasText: 'Saved library and artwork cleared.' });
	await expect(feedback).toBeVisible();
	await expect(page.locator('.status-card')).toHaveCount(0);

	await page.evaluate(() => {
		Object.defineProperty(navigator.storage, 'persist', {
			configurable: true,
			value: undefined
		});
	});
	await page.getByRole('button', { name: 'Request storage' }).click();
	await expect(page.getByRole('alert')).toContainText(
		"Storage persistence isn't available in this browser."
	);
	await expect(page.locator('.status-card')).toHaveCount(0);

	await page.setViewportSize({ width: 1440, height: 900 });
	await page.getByRole('link', { name: 'Library', exact: true }).click();
	await expect(page.getByRole('heading', { level: 1, name: 'Albums' })).toBeVisible();
	const current = page.locator('nav.app-nav a[aria-current="page"]');
	await expect(current).toHaveCount(1);
	// The selected item is a quiet tint: no edge indicator bar.
	const activeMark = await current.evaluate((element) => ({
		before: getComputedStyle(element, '::before').content,
		after: getComputedStyle(element, '::after').content
	}));
	expect(activeMark).toEqual({ before: 'none', after: 'none' });
	expect(
		await current.evaluate((element) => getComputedStyle(element).backgroundColor)
	).not.toBe('rgba(0, 0, 0, 0)');

	// At desktop width Settings is the account row, not an upper-menu item:
	// on /settings it is the one current nav link, with the same quiet tint.
	await page.goto('/settings');
	await expect(page.getByRole('heading', { level: 1, name: 'Settings' })).toBeVisible();
	await expect(page.locator('nav.app-nav .nav-list a[href="/settings"]')).toBeHidden();
	await expect(page.locator('nav.app-nav .nav-list a[aria-current="page"]')).toHaveCount(0);
	const account = page.locator('nav.app-nav .sidebar-foot a.account');
	await expect(account).toHaveAttribute('aria-label', 'Settings');
	await expect(account).toHaveAttribute('aria-current', 'page');
	await expect(page.locator('nav.app-nav a[aria-current="page"]')).toHaveCount(1);
	expect(
		await account.evaluate((element) => getComputedStyle(element).backgroundColor)
	).not.toBe('rgba(0, 0, 0, 0)');
	expect(
		await account.evaluate((element) => ({
			before: getComputedStyle(element, '::before').content,
			after: getComputedStyle(element, '::after').content
		}))
	).toEqual({ before: 'none', after: 'none' });
});

test('sign-out returns to System+Mono at once; signing back in restores the account Light+Ocean from cache/server', async ({
	page
}) => {
	await page.emulateMedia({ colorScheme: 'dark' });
	await signIn(page);
	await page.goto('/settings');
	await expect(page.getByRole('group', { name: 'Day palette' })).toBeEnabled();

	let saved = waitForModePut(page);
	await page.getByRole('group', { name: 'Theme' }).locator('label', { hasText: 'Light' }).click();
	expect((await saved).ok()).toBe(true);
	const dayGroup = page.getByRole('group', { name: 'Day palette' });
	saved = waitForModePut(page);
	await dayGroup.getByRole('radio', { name: 'Ocean' }).check();
	expect((await saved).ok()).toBe(true);
	await expect(page.locator('html')).toHaveAttribute('data-theme-mode', 'light');
	await expect(page.locator('html')).toHaveAttribute('data-palette', 'ocean');
	await expect(page.locator('meta[name="theme-color"]')).toHaveAttribute('content', '#edf4f7');

	await page.getByRole('button', { name: 'Sign out' }).click();
	await page.waitForURL('/setup');
	await expect(page.getByRole('heading', { name: 'Sign in with Jellyfin' })).toBeVisible();
	// System follows the (dark) device, Mono replaces Ocean — immediately.
	await expect(page.locator('html')).toHaveAttribute('data-theme-mode', 'system');
	await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark');
	await expect(page.locator('html')).toHaveAttribute('data-palette', 'mono');
	await expect(page.locator('meta[name="theme-color"]')).toHaveAttribute('content', '#141414');
	// The account cache is kept for the next sign-in, just not shown signed out.
	const cached = await page.evaluate(() => {
		const account = JSON.parse(localStorage.getItem('music.account.v1') ?? 'null');
		const caches = Object.entries(localStorage)
			.filter(([key]) => key.startsWith('music.appearance.acct_'))
			.map(([, value]) => JSON.parse(value));
		return { account, caches };
	});
	expect(cached.account).toBeNull();
	expect(cached.caches).toContainEqual(expect.objectContaining({ mode: 'light', modeSet: true }));

	await page.getByLabel('Username').fill(e2eUsername);
	await page.getByLabel('Password').fill(e2ePassword);
	await page.getByRole('button', { name: 'Sign in' }).click();
	await page.waitForURL('/');
	await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
	await expect(page.locator('html')).toHaveAttribute('data-theme-mode', 'light');
	await expect(page.locator('html')).toHaveAttribute('data-palette', 'ocean');
	await expect(page.locator('meta[name="theme-color"]')).toHaveAttribute('content', '#edf4f7');

	// Leave the shared fixture account tidy: System mode, Mono palettes.
	await setAccountMode(page, 'system');
	await page.goto('/settings');
	const monoDay = page.getByRole('group', { name: 'Day palette' }).getByRole('radio', { name: 'Mono (default)' });
	if (!(await monoDay.isChecked())) {
		saved = waitForModePut(page);
		await monoDay.check();
		expect((await saved).ok()).toBe(true);
	}
});

test('Home, Search, and Library share the browser tint across themes and widths', async ({ page }) => {
	await signIn(page);
	for (const theme of [
		{ mode: 'dark', hex: '#141414', rgb: 'rgb(20, 20, 20)' },
		{ mode: 'light', hex: '#f4f4f4', rgb: 'rgb(244, 244, 244)' }
	]) {
		await setAccountMode(page, theme.mode);
		for (const route of [
			{ path: '/', title: 'Home', width: 390 },
			{ path: '/search', title: 'Search', width: 320 },
			{ path: '/library/albums', title: 'Albums', width: 1440 }
		]) {
			await page.setViewportSize({ width: route.width, height: 844 });
			await page.goto(route.path);
			await expect(page.getByRole('heading', { level: 1, name: route.title })).toBeVisible();
			await expect(page.locator('meta[name="theme-color"]')).toHaveAttribute('content', theme.hex);
			for (const surface of ['html', 'body', '.app-nav', '.player']) {
				await expect(page.locator(surface)).toHaveCSS('background-color', theme.rgb);
				await expect(page.locator(surface)).toHaveCSS('background-image', 'none');
			}
			if (route.path === '/search') {
				await expect(page.locator('.search-top')).toHaveCSS('background-color', theme.rgb);
			}
		}
	}
	await setAccountMode(page, 'system');
});
