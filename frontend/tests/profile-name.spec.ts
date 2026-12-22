import { expect, test, type Browser, type BrowserContext, type Page } from '@playwright/test';
import {
	e2ePassword,
	e2eSecondPassword,
	e2eSecondUsername,
	e2eUsername
} from './e2e-env.ts';

// 38 characters: the field allows 40.
// The fixture signs `e2eUsername` in as this Jellyfin name.
const SIGN_IN_NAME = 'Demo A';
const SIGN_IN_NAME_B = 'Demo B';
const LONG_NAME = 'Alexandria Montgomery-Featherstone III';
const EMAIL_NAME = 'someone.very.long.address@mail.example';

async function signIn(page: Page, username = e2eUsername, password = e2ePassword): Promise<void> {
	await page.goto('/setup');
	await page.getByLabel('Username').fill(username);
	await page.getByLabel('Password').fill(password);
	await page.getByRole('button', { name: 'Sign in', exact: true }).click();
	await page.waitForURL('/');
}

async function openSettings(page: Page): Promise<void> {
	await page.goto('/settings');
	await expect(page.getByLabel('Profile name')).toBeEnabled();
}

function field(page: Page) {
	return page.getByLabel('Profile name');
}

/** Desktop account row: visible text is the shown name; the link is named Settings. */
function accountRow(page: Page) {
	return page.locator('.sidebar-foot a.account');
}

async function expectAccountName(page: Page, name: string): Promise<void> {
	const account = accountRow(page);
	await expect(account).toBeVisible();
	await expect(account).toHaveAttribute('aria-label', 'Settings');
	await expect(account).toHaveAttribute('title', 'Settings');
	await expect(account.locator('.name')).toHaveText(name);
}

async function saveName(page: Page, text: string): Promise<void> {
	const saved = page.waitForResponse(
		(response) => response.url().endsWith('/preferences/profile') && response.request().method() === 'PUT'
	);
	await field(page).fill(text);
	await field(page).press('Enter');
	expect((await saved).ok()).toBe(true);
	await expect(page.locator('#profile-status')).toHaveText('Saved');
}

/** Clears the saved name through the API so one test cannot leak into the next. */
async function resetName(page: Page): Promise<void> {
	await page.evaluate(async () => {
		const state = await (await fetch('/api/v1/auth/state')).json();
		if (!state.csrfToken) return;
		await fetch('/api/v1/preferences/profile', {
			method: 'PUT',
			headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': state.csrfToken },
			body: JSON.stringify({ displayName: null })
		});
	});
}

async function newSession(
	browser: Browser,
	baseURL: string | undefined,
	viewport: { width: number; height: number },
	user?: { name: string; password: string }
): Promise<{ context: BrowserContext; page: Page }> {
	const context = await browser.newContext({ baseURL, ignoreHTTPSErrors: true, viewport });
	const page = await context.newPage();
	await signIn(page, user?.name, user?.password);
	return { context, page };
}

async function noHorizontalOverflow(page: Page): Promise<void> {
	const overflow = await page.evaluate(
		() => document.documentElement.scrollWidth - document.documentElement.clientWidth
	);
	expect(overflow).toBeLessThanOrEqual(0);
}

test.describe('profile name', () => {
	test.use({ viewport: { width: 1440, height: 900 } });
	test.afterEach(async ({ page }) => {
		if (page.url().startsWith('http')) await resetName(page).catch(() => undefined);
	});

	test('sets a name that replaces the sign-in name, and does not focus the field by itself', async ({ page }) => {
		await signIn(page);
		await openSettings(page);
		await expect(field(page)).not.toBeFocused();
		await expect(field(page)).toHaveAttribute('maxlength', '40');
		await expect(field(page)).toHaveAttribute('placeholder', SIGN_IN_NAME);
		await expect(page.getByText('Shown in Buzz instead of your sign-in name.')).toBeVisible();
		const account = accountRow(page);
		await expect(account).toHaveAttribute('aria-label', 'Settings');
		await expect(account).toHaveAttribute('title', 'Settings');
		await expect(account.locator('.name')).toHaveText(SIGN_IN_NAME);
		await expect(page.getByRole('button', { name: 'Use sign-in name' })).toBeDisabled();

		await saveName(page, '  Ásha   Rao ');
		await expect(field(page)).toHaveValue('Ásha Rao');
		await expect(account).toHaveAttribute('aria-label', 'Settings');
		await expect(account).toHaveAttribute('title', 'Settings');
		await expect(account.locator('.name')).toHaveText('Ásha Rao');
		await expect(account.locator('.avatar')).toHaveText('Á');
		await expect(page.getByText(`Signed in as ${SIGN_IN_NAME}`)).toBeVisible();
		// The sign-in name is secondary and only in Settings.
		await page.goto('/library/albums');
		await expect(page.getByText(`Signed in as ${SIGN_IN_NAME}`)).toHaveCount(0);
		await expectAccountName(page, 'Ásha Rao');
		await expect(accountRow(page).locator('.name')).not.toHaveText(SIGN_IN_NAME);
	});

	test('persists across reload and in a second browser context of the same account', async ({
		page,
		browser,
		baseURL
	}) => {
		await signIn(page);
		await openSettings(page);
		await saveName(page, 'Second Screen');
		await page.reload();
		await expect(field(page)).toHaveValue('Second Screen');

		const other = await newSession(browser, baseURL, { width: 1280, height: 800 });
		try {
			await other.page.goto('/library/albums');
			await expectAccountName(other.page, 'Second Screen');
			// A change on the first device reaches the second when it returns to the app.
			await saveName(page, 'Renamed');
			await other.page.goto('/settings');
			await expect(other.page.getByLabel('Profile name')).toHaveValue('Renamed');
		} finally {
			await other.context.close();
		}
	});

	test('clears with "Use sign-in name" and falls back to the sign-in name', async ({ page }) => {
		await signIn(page);
		await openSettings(page);
		await saveName(page, 'Temporary');
		const clear = page.getByRole('button', { name: 'Use sign-in name' });
		await expect(clear).toBeEnabled();
		const cleared = page.waitForResponse(
			(response) => response.url().endsWith('/preferences/profile') && response.request().method() === 'PUT'
		);
		await clear.click();
		const body = (await cleared).request().postDataJSON();
		expect(body.displayName).toBeNull();
		await expect(field(page)).toHaveValue('');
		await expectAccountName(page, SIGN_IN_NAME);
		await expect(page.getByText('Signed in as')).toHaveCount(0);
		await page.reload();
		await expect(field(page)).toHaveValue('');
		// Clearing by blanking the field is the same thing.
		await saveName(page, 'Again');
		await saveName(page, '   ');
		await expectAccountName(page, SIGN_IN_NAME);
	});

	test('saves on blur and reverts with Escape', async ({ page }) => {
		await signIn(page);
		await openSettings(page);
		await field(page).fill('Blurred');
		await field(page).press('Escape');
		await expect(field(page)).toHaveValue('');
		const saved = page.waitForResponse(
			(response) => response.url().endsWith('/preferences/profile') && response.request().method() === 'PUT'
		);
		await field(page).fill('Blurred');
		await page.getByRole('heading', { name: 'Appearance' }).click();
		expect((await saved).ok()).toBe(true);
		await expect(page.locator('#profile-status')).toHaveText('Saved');
		await expectAccountName(page, 'Blurred');
	});

	test('refuses hidden and control characters without sending them', async ({ page }) => {
		await signIn(page);
		await openSettings(page);
		let writes = 0;
		page.on('request', (request) => {
			if (request.url().endsWith('/preferences/profile') && request.method() === 'PUT') writes += 1;
		});
		await field(page).fill('Sam​X');
		await field(page).press('Enter');
		const status = page.locator('#profile-status');
		await expect(status).toContainText('without hidden or control characters');
		await expect(status).toHaveAttribute('role', 'alert');
		await expect(field(page)).toHaveAttribute('aria-invalid', 'true');
		await expect(field(page)).toHaveValue('Sam​X');
		await field(page).fill('Sam‮X');
		await field(page).press('Enter');
		await expect(status).toContainText('hidden or control');
		expect(writes).toBe(0);
		// Typing again clears the message; a good name saves.
		await field(page).fill('Sam');
		await expect(status).toHaveText('');
		await field(page).press('Enter');
		await expect(status).toHaveText('Saved');
		expect(writes).toBe(1);
		await expectAccountName(page, 'Sam');
	});

	test('rolls back and explains when the server refuses or fails the save', async ({ page }) => {
		await signIn(page);
		await openSettings(page);
		await saveName(page, 'Stable');
		await page.route('**/api/v1/preferences/profile', (route) =>
			route.request().method() === 'PUT'
				? route.fulfill({
						status: 400,
						json: { error: { code: 'invalid_name', message: 'Use 40 characters or fewer.', field: 'displayName' } }
					})
				: route.continue()
		);
		await field(page).fill('Refused by server');
		await field(page).press('Enter');
		await expect(page.locator('#profile-status')).toHaveText('Use 40 characters or fewer.');
		await expectAccountName(page, 'Stable');
		await page.unroute('**/api/v1/preferences/profile');
		await page.route('**/api/v1/preferences/profile', (route) =>
			route.request().method() === 'PUT'
				? route.fulfill({ status: 503, json: { error: { code: 'unavailable', message: 'Unavailable' } } })
				: route.continue()
		);
		await field(page).fill('Never saved');
		await field(page).press('Enter');
		await expect(page.locator('#profile-status')).toHaveText('Couldn’t save this name. Try again.');
		await expectAccountName(page, 'Stable');
		await expect(field(page)).toHaveValue('Stable');
	});

	test('shows a name saved on another device live, with no conflict', async ({ page }) => {
		await signIn(page);
		await openSettings(page);
		await saveName(page, 'First');
		// Not typing any more: a focused field keeps its text on purpose.
		await field(page).blur();
		// Another device saves; this page follows over the live account stream.
		await page.evaluate(async () => {
			const state = await (await fetch('/api/v1/auth/state')).json();
			await fetch('/api/v1/preferences/profile', {
				method: 'PUT',
				headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': state.csrfToken },
				body: JSON.stringify({ displayName: 'Elsewhere' })
			});
		});
		await expectAccountName(page, 'Elsewhere');
		await expect(field(page)).toHaveValue('Elsewhere');
		await expect(page.locator('#profile-status')).not.toContainText('changed on another device');
	});

	test('picks up a name saved on another device when a write conflicts', async ({ page }) => {
		// Without the live stream (offline, or a tab the stream has not reached
		// yet) a stale write still hits the revision check and recovers.
		await page.route('**/api/v1/devices/me/events*', (route) => route.abort());
		await signIn(page);
		await openSettings(page);
		await saveName(page, 'First');
		// Another device saves behind this page's back.
		await page.evaluate(async () => {
			const state = await (await fetch('/api/v1/auth/state')).json();
			await fetch('/api/v1/preferences/profile', {
				method: 'PUT',
				headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': state.csrfToken },
				body: JSON.stringify({ displayName: 'Elsewhere' })
			});
		});
		await field(page).fill('Mine');
		await field(page).press('Enter');
		await expect(page.locator('#profile-status')).toContainText('changed on another device');
		await expect(field(page)).toHaveValue('Elsewhere');
		await expectAccountName(page, 'Elsewhere');
	});

	test('another account is unaffected', async ({ page, browser, baseURL }) => {
		await signIn(page);
		await openSettings(page);
		await saveName(page, 'Only Mine');
		const other = await newSession(browser, baseURL, { width: 1440, height: 900 }, {
			name: e2eSecondUsername,
			password: e2eSecondPassword
		});
		try {
			await other.page.goto('/settings');
			await expect(other.page.getByLabel('Profile name')).toBeEnabled();
			await expect(other.page.getByLabel('Profile name')).toHaveValue('');
			await expectAccountName(other.page, SIGN_IN_NAME_B);
			await expect(other.page.getByText('Only Mine')).toHaveCount(0);
		} finally {
			await other.context.close();
		}
	});

	test('disables the field offline with a note', async ({ page, context }) => {
		await signIn(page);
		await openSettings(page);
		await saveName(page, 'Before Offline');
		await context.setOffline(true);
		await expect(field(page)).toBeDisabled();
		await expect(page.getByRole('button', { name: 'Use sign-in name' })).toBeDisabled();
		await expect(page.locator('#profile-status')).toHaveText('Connect to change your profile name.');
		await expect(field(page)).toHaveValue('Before Offline');
		await expectAccountName(page, 'Before Offline');
		await context.setOffline(false);
		await expect(field(page)).toBeEnabled();
	});
});

for (const [width, height] of [
	[1440, 900],
	[1024, 768],
	[390, 844],
	[320, 640]
] as const) {
	test.describe(`long names at ${width}px`, () => {
		test.use({ viewport: { width, height } });
		test.afterEach(async ({ page }) => {
			await resetName(page).catch(() => undefined);
		});

		test('stay on one line without overflow', async ({ page }) => {
			if (width >= 1024) {
				// The account name is shown in the expanded desktop sidebar.
				await page.addInitScript(() => localStorage.setItem('music.sidebar.collapsed', '0'));
			}
			await signIn(page);
			await openSettings(page);
			await saveName(page, LONG_NAME);
			await page.goto('/settings#account');
			await expect(field(page)).toHaveValue(LONG_NAME);

			const heading = page.locator('.row-copy .strong');
			await expect(heading).toHaveText(LONG_NAME);
			await expect(heading).toHaveAttribute('title', LONG_NAME);
			const oneLine = await heading.evaluate((node) => {
				const style = getComputedStyle(node);
				// `line-height: normal` is not a number: fall back to the font size.
				const parsed = parseFloat(style.lineHeight);
				const line = Number.isFinite(parsed) ? parsed : parseFloat(style.fontSize) * 1.3;
				return (
					style.whiteSpace === 'nowrap' &&
					style.textOverflow === 'ellipsis' &&
					node.getBoundingClientRect().height < line * 1.6
				);
			});
			expect(oneLine).toBe(true);
			await noHorizontalOverflow(page);

			if (width >= 1024) {
				const account = accountRow(page);
				const name = account.locator('.name');
				await expect(account).toHaveAttribute('aria-label', 'Settings');
				await expect(account).toHaveAttribute('title', 'Settings');
				const metrics = await name.evaluate((node) => {
					const style = getComputedStyle(node);
					const box = node.getBoundingClientRect();
					const row = node.parentElement?.getBoundingClientRect();
					return {
						truncated: node.scrollWidth > node.clientWidth,
						oneLine: box.height < parseFloat(style.lineHeight || '20') * 1.6,
						inside: Boolean(row) && box.right <= (row?.right ?? 0) + 0.5 && box.left >= (row?.left ?? 0) - 0.5
					};
				});
				expect(metrics).toEqual({ truncated: true, oneLine: true, inside: true });
			}
		});

		test('an email-style sign-in name stays on one line too', async ({ page }) => {
			await signIn(page);
			await openSettings(page);
			await saveName(page, EMAIL_NAME);
			await page.goto('/settings#account');
			await expect(page.locator('.row-copy .strong')).toHaveText(EMAIL_NAME);
			await expect(page.getByText(`Signed in as ${SIGN_IN_NAME}`)).toBeVisible();
			await noHorizontalOverflow(page);
		});
	});
}
