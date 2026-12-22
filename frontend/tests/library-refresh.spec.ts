import { expect, test, type Browser, type BrowserContext, type Page } from '@playwright/test';
import {
	e2ePassword,
	e2eSecondPassword,
	e2eSecondUsername,
	e2eUsername
} from './e2e-env.ts';

async function signIn(page: Page, username = e2eUsername, password = e2ePassword): Promise<void> {
	await page.goto('/setup');
	await page.getByLabel('Username').fill(username);
	await page.getByLabel('Password').fill(password);
	await page.getByRole('button', { name: 'Sign in', exact: true }).click();
	await page.waitForURL('/');
}

async function openSettings(page: Page): Promise<void> {
	await page.goto('/settings');
	await expect(page.getByTestId('last-refreshed').locator('time')).toBeVisible();
}

const minutes = (page: Page) => page.locator('#refresh-minutes');
const status = (page: Page) => page.locator('#refresh-status');
const isPut = (response: { url(): string; request(): { method(): string } }) =>
	response.url().endsWith('/preferences/library') && response.request().method() === 'PUT';

async function saveMinutes(page: Page, text: string): Promise<void> {
	const saved = page.waitForResponse(isPut);
	await minutes(page).fill(text);
	await minutes(page).press('Enter');
	expect((await saved).ok()).toBe(true);
	await expect(status(page)).toHaveText('Saved');
}

/** Puts the saved interval back to the default so one test cannot leak into the next. */
async function resetMinutes(page: Page): Promise<void> {
	await page.evaluate(async () => {
		const state = await (await fetch('/api/v1/auth/state')).json();
		if (!state.csrfToken) return;
		await fetch('/api/v1/preferences/library', {
			method: 'PUT',
			headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': state.csrfToken },
			body: JSON.stringify({ refreshMinutes: 15 })
		});
	});
}

async function newSession(
	browser: Browser,
	baseURL: string | undefined,
	user?: { name: string; password: string }
): Promise<{ context: BrowserContext; page: Page }> {
	const context = await browser.newContext({
		baseURL,
		ignoreHTTPSErrors: true,
		viewport: { width: 1280, height: 800 }
	});
	const page = await context.newPage();
	await signIn(page, user?.name, user?.password);
	return { context, page };
}

test.describe('library refresh interval', () => {
	test.use({ viewport: { width: 1440, height: 900 } });
	test.afterEach(async ({ page }) => {
		if (page.url().startsWith('http')) await resetMinutes(page).catch(() => undefined);
	});

	test('shows the default, the last refresh and the next one, without focusing anything', async ({ page }) => {
		await signIn(page);
		await openSettings(page);
		// Desktop (1440px here): reaching Settings via goto, the account row is
		// the current Settings entry and the upper menu has none.
		await expect(page.locator('nav.app-nav .nav-list a[href="/settings"]')).toBeHidden();
		await expect(page.locator('nav.app-nav .sidebar-foot a.account')).toHaveAttribute(
			'aria-current',
			'page'
		);
		await expect(page.getByRole('heading', { name: 'Library', exact: true })).toBeVisible();
		await expect(page.getByText('Refresh library from Jellyfin every')).toBeVisible();
		await expect(minutes(page)).toHaveValue('15');
		await expect(page.locator('#refresh-unit')).toHaveText('minutes');
		await expect(minutes(page)).not.toBeFocused();
		await expect(minutes(page)).toHaveAttribute('inputmode', 'numeric');
		await expect(minutes(page)).toHaveCSS('font-size', '16px');
		const last = await page.getByTestId('last-refreshed').locator('time').getAttribute('datetime');
		const next = await page.getByTestId('next-refresh').locator('time').getAttribute('datetime');
		expect(Date.parse(next!) - Date.parse(last!)).toBe(15 * 60_000);
		await expect(page.getByTestId('next-refresh')).toContainText('After');
		await expect(page.getByRole('button', { name: 'Refresh now' })).toBeEnabled();
		// Focus uses a quiet muted border and fill, without an outer ring or glow.
		const before = await minutes(page).evaluate((el) => {
			const s = getComputedStyle(el);
			return { border: s.borderColor, background: s.backgroundColor };
		});
		await minutes(page).focus();
		const after = await minutes(page).evaluate((el) => {
			const s = getComputedStyle(el);
			return {
				border: s.borderColor,
				background: s.backgroundColor,
				outline: s.outlineStyle,
				shadow: s.boxShadow
			};
		});
		expect(after.border).not.toBe(before.border);
		expect(after.background).not.toBe(before.background);
		expect(after.outline).toBe('none');
		expect(after.shadow).toBe('none');
	});

	test('saves on Enter and on blur, keeps the stored value across reload, and moves the next refresh', async ({ page }) => {
		await signIn(page);
		await openSettings(page);
		const last = await page.getByTestId('last-refreshed').locator('time').getAttribute('datetime');
		await saveMinutes(page, '45');
		await expect(minutes(page)).toHaveValue('45');
		const next = await page.getByTestId('next-refresh').locator('time').getAttribute('datetime');
		expect(Date.parse(next!) - Date.parse(last!)).toBe(45 * 60_000);
		await page.reload();
		await expect(minutes(page)).toHaveValue('45');

		const saved = page.waitForResponse(isPut);
		await minutes(page).fill('120');
		await page.getByRole('heading', { name: 'Library', exact: true }).click();
		expect((await saved).ok()).toBe(true);
		await expect(status(page)).toHaveText('Saved');
		await page.reload();
		await expect(minutes(page)).toHaveValue('120');
	});

	test('steps with the buttons, and the singular unit reads "minute"', async ({ page }) => {
		await signIn(page);
		await openSettings(page);
		await saveMinutes(page, '2');
		const down = page.waitForResponse(isPut);
		await page.getByRole('button', { name: 'One minute less' }).click();
		expect((await down).ok()).toBe(true);
		await expect(minutes(page)).toHaveValue('1');
		await expect(page.locator('#refresh-unit')).toHaveText('minute');
		await expect(page.getByRole('button', { name: 'One minute less' })).toBeDisabled();
		const up = page.waitForResponse(isPut);
		await page.getByRole('button', { name: 'One minute more' }).click();
		expect((await up).ok()).toBe(true);
		await expect(minutes(page)).toHaveValue('2');
		await expect(page.locator('#refresh-unit')).toHaveText('minutes');
		await saveMinutes(page, '1440');
		await expect(page.getByRole('button', { name: 'One minute more' })).toBeDisabled();
	});

	test('refuses values outside 1–1440 or not whole numbers without sending them', async ({ page }) => {
		await signIn(page);
		await openSettings(page);
		const puts: string[] = [];
		page.on('request', (request) => {
			if (request.method() === 'PUT' && request.url().endsWith('/preferences/library')) puts.push(request.url());
		});
		for (const bad of ['0', '1441', '9999', '2.5', 'abc', '-3', '']) {
			await minutes(page).fill(bad);
			await minutes(page).press('Enter');
			await expect(status(page)).toHaveText('Use a whole number from 1 to 1440.');
			await expect(minutes(page)).toHaveAttribute('aria-invalid', 'true');
			// The refused text stays so it can be fixed.
			await expect(minutes(page)).toHaveValue(bad);
		}
		expect(puts).toEqual([]);
		// Escape reverts to the saved value and clears the message.
		await minutes(page).fill('0');
		await minutes(page).press('Enter');
		await minutes(page).press('Escape');
		await expect(minutes(page)).toHaveValue('15');
		await expect(status(page)).toHaveText('');
	});

	test('rolls back with a message when the save fails', async ({ page }) => {
		await signIn(page);
		await openSettings(page);
		await page.route('**/api/v1/preferences/library', async (route) => {
			if (route.request().method() === 'PUT') {
				await route.fulfill({
					status: 500,
					contentType: 'application/json',
					body: JSON.stringify({ error: { code: 'internal', message: 'x', retryable: false } })
				});
			} else {
				await route.continue();
			}
		});
		await minutes(page).fill('30');
		await minutes(page).press('Enter');
		await expect(status(page)).toHaveText('Couldn’t save this setting. Try again.');
		await expect(minutes(page)).toHaveValue('15');
	});

	test('does not ask the server again while the page sits open', async ({ page }) => {
		await signIn(page);
		let reads = 0;
		page.on('request', (request) => {
			if (request.url().endsWith('/preferences/library') && request.method() === 'GET') reads += 1;
		});
		await openSettings(page);
		await page.waitForTimeout(3000);
		expect(reads).toBe(1);
	});

	test('Refresh now starts one refresh, follows it, and is rate limited', async ({ page }) => {
		await signIn(page);
		await openSettings(page);
		const before = await page.getByTestId('last-refreshed').locator('time').getAttribute('datetime');
		const started = page.waitForResponse(
			(response) => response.url().endsWith('/library/refresh') && response.request().method() === 'POST'
		);
		await page.getByRole('button', { name: 'Refresh now' }).click();
		expect((await started).status()).toBe(202);
		await expect(page.getByRole('button', { name: 'Refreshing…' })).toBeDisabled();
		await expect(page.getByTestId('next-refresh')).toHaveText('Refreshing…');
		// It finishes by itself and the new build time replaces the old one.
		await expect(page.getByRole('button', { name: 'Refresh now' })).toBeEnabled({ timeout: 15_000 });
		await expect.poll(async () => page.getByTestId('last-refreshed').locator('time').getAttribute('datetime'))
			.not.toBe(before);
		await expect(page.getByTestId('next-refresh')).toContainText('After');

		// A second request inside 30 s is refused, and the button waits.
		const refused = page.waitForResponse(
			(response) => response.url().endsWith('/library/refresh') && response.status() === 429
		);
		await page.getByRole('button', { name: 'Refresh now' }).click();
		await refused;
		await expect(page.getByText('Refreshed a moment ago. Try again shortly.')).toBeVisible();
		await expect(page.getByRole('button', { name: 'Refresh now' })).toBeDisabled();
	});

	test('is per account and shared across devices of one account', async ({ page, browser, baseURL }) => {
		await signIn(page);
		await openSettings(page);
		await saveMinutes(page, '90');

		const second = await newSession(browser, baseURL);
		const other = await newSession(browser, baseURL, { name: e2eSecondUsername, password: e2eSecondPassword });
		try {
			await openSettings(second.page);
			await expect(minutes(second.page)).toHaveValue('90');
			await openSettings(other.page);
			await expect(minutes(other.page)).toHaveValue('15');
		} finally {
			await second.context.close();
			await other.context.close();
		}
	});

	test('is disabled offline with a note', async ({ page, context }) => {
		await signIn(page);
		await openSettings(page);
		await context.setOffline(true);
		await expect(minutes(page)).toBeDisabled();
		await expect(page.getByRole('button', { name: 'Refresh now' })).toBeDisabled();
		await expect(page.getByRole('button', { name: 'One minute more' })).toBeDisabled();
		await expect(status(page)).toHaveText('Connect to change this setting.');
		await context.setOffline(false);
		await expect(minutes(page)).toBeEnabled();
	});
});
