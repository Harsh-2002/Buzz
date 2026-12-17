import { expect, test, type Page, type Route } from '@playwright/test';
import { e2ePassword, e2eUsername } from './e2e-env.ts';

const provider = 'Pocket ID';

const baseSettings = {
	enabled: true,
	providerName: provider,
	issuerUrl: 'https://auth.example.test',
	clientId: 'buzz',
	clientSecretSet: true,
	scopes: 'openid profile email groups',
	allowedEmails: ['owner@example.test'],
	allowedGroups: ['infrastructure-admins'],
	redirectUrl: 'https://music.example.test/api/v1/auth/oidc/callback',
	quickConnectEnabled: true
};

async function patchAuthState(page: Page, patch: Record<string, unknown>): Promise<void> {
	await page.route('**/api/v1/auth/state*', async (route) => {
		const response = await route.fetch();
		const body = (await response.json()) as Record<string, unknown>;
		await route.fulfill({
			status: response.status(),
			contentType: 'application/json',
			body: JSON.stringify({ ...body, ...patch })
		});
	});
}

async function signIn(page: Page): Promise<void> {
	await page.goto('/setup');
	await page.getByLabel('Username').fill(e2eUsername);
	await page.getByLabel('Password').fill(e2ePassword);
	await page.getByRole('button', { name: 'Sign in', exact: true }).click();
	await page.waitForURL('/');
}

type MockLinkState = { linked: boolean; email: string };

async function mockLinkApi(
	page: Page,
	state: MockLinkState,
	options: {
		linkStatus?: number;
		linkErrorCode?: string;
		linkErrorText?: string;
		linkStartError?: { status: number; code: string; message: string } | null;
		linkStartUrl?: string;
		deleteError?: { status: number; message: string } | null;
	} = {}
): Promise<{ posts: number; deletes: number; csrf: string[] }> {
	const counts = { posts: 0, deletes: 0, csrf: [] as string[] };
	await page.route('**/api/v1/auth/oidc/**', async (route) => {
		const url = new URL(route.request().url());
		const path = url.pathname;
		const method = route.request().method();
		if (path === '/api/v1/auth/oidc/link' && method === 'GET') {
			if (options.linkStatus) {
				await route.fulfill({
					status: options.linkStatus,
					contentType: 'application/json',
					body: JSON.stringify({
						error: {
							code: options.linkErrorCode ?? 'oidc_failed',
							message: options.linkErrorText ?? 'Link status failed.'
						}
					})
				});
				return;
			}
			await route.fulfill({
				status: 200,
				contentType: 'application/json',
				body: JSON.stringify({
					enabled: true,
					providerName: provider,
					linked: state.linked,
					email: state.linked ? state.email : '',
					linkedAt: state.linked ? '2026-12-17T10:00:00Z' : null
				})
			});
			return;
		}
		if (path === '/api/v1/auth/oidc/link/start' && method === 'POST') {
			counts.posts += 1;
			counts.csrf.push(route.request().headers()['x-csrf-token'] ?? '');
			if (options.linkStartError) {
				await route.fulfill({
					status: options.linkStartError.status,
					contentType: 'application/json',
					body: JSON.stringify({
						error: {
							code: options.linkStartError.code,
							message: options.linkStartError.message
						}
					})
				});
				return;
			}
			await route.fulfill({
				status: 200,
				contentType: 'application/json',
				body: JSON.stringify({
					url: options.linkStartUrl ?? 'https://idp.example.test/authorize?state=abc'
				})
			});
			return;
		}
		if (path === '/api/v1/auth/oidc/link' && method === 'DELETE') {
			counts.deletes += 1;
			counts.csrf.push(route.request().headers()['x-csrf-token'] ?? '');
			if (options.deleteError) {
				await route.fulfill({
					status: options.deleteError.status,
					contentType: 'application/json',
					body: JSON.stringify({
						error: { code: 'error', message: options.deleteError.message }
					})
				});
				return;
			}
			state.linked = false;
			state.email = '';
			await route.fulfill({ status: 204, body: '' });
			return;
		}
		await route.continue();
	});
	return counts;
}

async function fulfillJson(route: Route, status: number, body: unknown): Promise<void> {
	await route.fulfill({
		status,
		contentType: 'application/json',
		body: JSON.stringify(body)
	});
}

test.describe('OIDC sign-in page', () => {
	test('offers the configured provider first and keeps local sign-in', async ({ page }) => {
		await patchAuthState(page, { oidc: { enabled: true, providerName: provider } });
		let captured = '';
		await page.route('**/api/v1/auth/oidc/start*', async (route) => {
			captured = route.request().url();
			await route.fulfill({
				status: 200,
				contentType: 'text/html',
				body: '<!doctype html><h1>Provider</h1>'
			});
		});
		await page.setViewportSize({ width: 390, height: 844 });
		await page.goto('/setup');
		const providerButton = page.getByRole('button', { name: `Sign in with ${provider}` });
		await expect(providerButton).toBeVisible();
		const box = await providerButton.boundingBox();
		expect(box).not.toBeNull();
		expect(box!.height).toBeGreaterThanOrEqual(44);
		// Full width of the sign-in column, above the divider and password form.
		const setup = await page.locator('.setup').boundingBox();
		expect(Math.abs(box!.width - setup!.width)).toBeLessThanOrEqual(1);
		const divider = page.locator('.oidc .divider');
		await expect(divider).toBeVisible();
		expect((await divider.boundingBox())!.y).toBeGreaterThan(box!.y);
		const passwordHeading = await page
			.getByLabel('Password', { exact: true })
			.boundingBox();
		expect((await divider.boundingBox())!.y).toBeLessThan(passwordHeading!.y);
		await expect(page.getByRole('button', { name: 'Use Quick Connect' })).toBeVisible();

		await providerButton.click();
		await expect.poll(() => captured).not.toBe('');
		expect(new URL(captured).pathname).toBe('/api/v1/auth/oidc/start');
		expect(new URL(captured).searchParams.get('redirect')).toBe('/');
	});

	test('passes the radio destination and maps callback errors', async ({ page }) => {
		await patchAuthState(page, { oidc: { enabled: true, providerName: provider } });
		let captured = '';
		await page.route('**/api/v1/auth/oidc/start*', async (route) => {
			captured = route.request().url();
			await route.fulfill({ status: 200, contentType: 'text/html', body: 'Provider' });
		});
		await page.goto('/setup?from=radio');
		await page.getByRole('button', { name: `Sign in with ${provider}` }).click();
		await expect.poll(() => captured).not.toBe('');
		expect(new URL(captured).searchParams.get('redirect')).toBe('/radio');

		await page.goto('/setup?oidc_error=oidc_not_linked');
		const alert = page.getByRole('alert');
		await expect(alert).toContainText(/not linked|link it/i);
		await expect(page.locator('.alert-slot')).toBeFocused();

		await page.goto('/setup?oidc_error=oidc_quick_connect_disabled');
		await expect(page.getByRole('alert')).toContainText(/Quick Connect is off/i);

		await page.goto('/setup?oidc_error=oidc_cancelled');
		await expect(page.getByRole('alert')).toHaveText('Single sign-on was cancelled.');
	});

	test('fits 320 px at 200% text with the provider button', async ({ page }) => {
		await patchAuthState(page, { oidc: { enabled: true, providerName: provider } });
		await page.setViewportSize({ width: 320, height: 700 });
		await page.goto('/setup');
		await page.evaluate(() => {
			document.documentElement.style.fontSize = '32px';
		});
		await page.waitForTimeout(200);
		expect(
			await page.evaluate(
				() => document.documentElement.scrollWidth - window.innerWidth
			)
		).toBeLessThanOrEqual(0);
		const providerButton = page.getByRole('button', { name: `Sign in with ${provider}` });
		expect((await providerButton.boundingBox())!.height).toBeGreaterThanOrEqual(44);
	});
});

test.describe('OIDC account linking', () => {
	test('links, reports Quick Connect off, and unlinks with status', async ({ page }) => {
		await patchAuthState(page, {
			oidc: { enabled: true, providerName: provider }
		});
		const state: MockLinkState = { linked: false, email: '' };
		let startError: { status: number; code: string; message: string } | null = {
			status: 409,
			code: 'quick_connect_disabled',
			message: 'Quick Connect is disabled.'
		};
		const counts = await mockLinkApi(page, state, {
			get linkStartError() {
				return startError;
			}
		});
		await page.route('https://idp.example.test/**', async (route) => {
			await route.fulfill({
				status: 200,
				contentType: 'text/html',
				body: '<!doctype html><title>Provider</title>'
			});
		});
		await signIn(page);
		await page.goto('/settings');
		const account = page.locator('#account');
		await expect(account.getByRole('heading', { name: 'Single sign-on' })).toBeVisible();
		await expect(account.getByText('Not linked')).toBeVisible();
		await expect(account.getByText(/Quick Connect must be enabled/i)).toBeVisible();
		const linkButton = account.getByRole('button', { name: `Link ${provider}` });
		await expect(linkButton).toBeVisible();

		// Quick Connect off surfaces a clear alert and does not navigate.
		await linkButton.click();
		await expect(account.getByRole('alert')).toContainText(/Quick Connect is off/i);
		expect(counts.posts).toBe(1);
		expect(counts.csrf[0]).not.toBe('');

		startError = null;
		await linkButton.click();
		await expect.poll(() => page.url()).toContain('https://idp.example.test/authorize');
		expect(counts.posts).toBe(2);

		// Linked display, unlink confirmation, delete and success status.
		await page.goto('/settings');
		state.linked = true;
		state.email = 'owner@example.test';
		await page.goto('/settings');
		await expect(account.getByText(`Linked to ${provider}`)).toBeVisible();
		await expect(account.getByText('owner@example.test')).toBeVisible();
		await expect(account.getByRole('button', { name: 'Reconnect' })).toBeVisible();
		const unlink = account.getByRole('button', { name: 'Unlink', exact: true });
		await unlink.click();
		const confirm = account.getByRole('group', { name: `Confirm unlinking ${provider}` });
		await expect(confirm).toBeVisible();
		await expect(confirm.getByRole('button', { name: 'Unlink' })).toBeFocused();
		await confirm.getByRole('button', { name: 'Unlink' }).click();
		await expect(page.locator('#account-sign-in').getByRole('status')).toHaveText('Single sign-on unlinked.');
		await expect(account.getByText('Not linked')).toBeVisible();
		await expect(account.getByRole('button', { name: `Link ${provider}` })).toBeVisible();
		expect(counts.deletes).toBe(1);
		expect(counts.csrf.at(-1)).not.toBe('');
	});

	test('handles callback status and error queries and cleans them from the URL', async ({
		page
	}) => {
		await patchAuthState(page, {
			oidc: { enabled: true, providerName: provider }
		});
		const state: MockLinkState = { linked: true, email: 'owner@example.test' };
		await mockLinkApi(page, state);
		await signIn(page);
		await page.goto('/settings?oidc=linked#sign-in');
		const account = page.locator('#account');
		await expect(page.locator('#account-sign-in').getByRole('status')).toHaveText(`${provider} linked.`);
		expect(page.url()).not.toContain('oidc=linked');
		expect(page.url()).toContain('#sign-in');

		await page.goto('/settings?oidc_error=oidc_link_conflict#sign-in');
		await expect(account.getByRole('alert')).toContainText(/already linked to another/i);
		expect(page.url()).not.toContain('oidc_error');
	});

	test('hides the link setting when OIDC is off and reports load failure', async ({ page }) => {
		await signIn(page);
		await page.goto('/settings');
		await expect(page.locator('#account')).toBeVisible();
		await expect(page.locator('#account-sign-in')).toHaveCount(0);

		await patchAuthState(page, {
			oidc: { enabled: true, providerName: provider }
		});
		const state: MockLinkState = { linked: false, email: '' };
		await mockLinkApi(page, state, {
			linkStatus: 500,
			linkErrorText: 'Server is starting.'
		});
		await page.goto('/settings');
		const account = page.locator('#account');
		await expect(account.getByRole('alert')).toHaveText('Server is starting.');
		await expect(account.getByRole('button', { name: 'Retry' })).toBeVisible();
	});
});

test.describe('OIDC admin settings', () => {
	test('hides the Sign-in section for non-admins', async ({ page }) => {
		let calls = 0;
		await page.route('**/api/v1/auth/oidc/settings', async (route) => {
			calls += 1;
			await fulfillJson(route, 403, {
				error: { code: 'forbidden', message: 'Administrator access is required.' }
			});
		});
		await signIn(page);
		await page.goto('/settings');
		await expect(page.getByRole('heading', { name: 'Account' })).toBeVisible();
		await expect.poll(() => calls).toBe(1);
		await expect(page.locator('#sign-in')).toHaveCount(0);
		await expect(page.getByRole('heading', { name: 'Sign-in' })).toHaveCount(0);
	});

	test('retries after a load error', async ({ page }) => {
		let calls = 0;
		await page.route('**/api/v1/auth/oidc/settings', async (route) => {
			calls += 1;
			if (route.request().method() === 'GET' && calls === 1) {
				await fulfillJson(route, 503, {
					error: { code: 'server_starting', message: 'Sign-in settings are starting.' }
				});
				return;
			}
			await fulfillJson(route, 200, baseSettings);
		});
		await signIn(page);
		await page.goto('/settings');
		const section = page.locator('#sign-in');
		await expect(section.getByRole('alert')).toHaveText(
			'Sign-in settings are starting.'
		);
		await section.getByRole('button', { name: 'Retry' }).click();
		await expect(section.getByLabel('Provider name')).toHaveValue(provider);
		expect(calls).toBe(2);
		const card = await section.evaluate((el) => {
			const cs = getComputedStyle(el);
			return {
				border: cs.borderTopWidth,
				radius: parseFloat(cs.borderTopLeftRadius),
				pad: parseFloat(cs.paddingLeft)
			};
		});
		expect(card.border).toBe('1px');
		expect(card.radius).toBeGreaterThan(0);
		expect(card.pad).toBeGreaterThanOrEqual(16);
		await page.setViewportSize({ width: 320, height: 640 });
		await page.addStyleTag({
			content: 'html { font-size: 200%; --safe-left: 12px; --safe-right: 12px; }'
		});
		await page.waitForTimeout(200);
		expect(
			await page.evaluate(
				() => document.documentElement.scrollWidth - document.documentElement.clientWidth
			)
		).toBeLessThanOrEqual(0);
	});

	test('validates, saves, handles secrets without showing them, and surfaces API errors', async ({
		page
	}) => {
		const initial = {
			...baseSettings,
			quickConnectEnabled: false,
			// A server must never send this; if a mock does, the UI still must not render it.
			clientSecret: 'do-not-display-this-secret'
		};
		let server = { ...initial };
		let putCount = 0;
		let lastBody: Record<string, unknown> | null = null;
		let failNext: { status: number; message: string } | null = null;
		await page.route('**/api/v1/auth/oidc/settings', async (route) => {
			if (route.request().method() === 'GET') {
				await fulfillJson(route, 200, server);
				return;
			}
			putCount += 1;
			lastBody = JSON.parse(route.request().postData() ?? '{}') as Record<string, unknown>;
			if (failNext) {
				const failure = failNext;
				failNext = null;
				await fulfillJson(route, 400, {
					error: { code: 'invalid_request', message: failure.message, field: 'scopes' }
				});
				return;
			}
			const body = lastBody;
			server = {
				...server,
				enabled: Boolean(body.enabled),
				providerName: String(body.providerName ?? ''),
				issuerUrl: String(body.issuerUrl ?? ''),
				clientId: String(body.clientId ?? ''),
				scopes: String(body.scopes ?? ''),
				allowedEmails: body.allowedEmails as string[],
				allowedGroups: body.allowedGroups as string[],
				clientSecretSet:
					typeof body.clientSecret === 'string' && body.clientSecret !== ''
						? true
						: body.clearClientSecret
							? false
							: server.clientSecretSet
			};
			await fulfillJson(route, 200, server);
		});
		await signIn(page);
		await page.goto('/settings');
		const section = page.locator('#sign-in');
		await expect(section.getByRole('heading', { name: 'Sign-in' })).toBeVisible();
		await expect(section.getByRole('switch', { name: 'Enable single sign-on' })).toHaveAttribute(
			'aria-checked',
			'true'
		);
		await expect(section.getByLabel('Provider name')).toHaveValue(provider);
		await expect(section.getByLabel('Issuer URL')).toHaveValue('https://auth.example.test');
		await expect(section.getByLabel('Client ID')).toHaveValue('buzz');
		await expect(section.getByLabel('Scopes')).toHaveValue('openid profile email groups');
		await expect(section.getByLabel('Allowed emails')).toHaveValue('owner@example.test');
		await expect(section.getByLabel('Allowed groups')).toHaveValue('infrastructure-admins');
		await expect(section.getByLabel('Callback URL')).toHaveValue(baseSettings.redirectUrl);
		await expect(section.getByLabel('Callback URL')).toHaveAttribute('readonly', '');
		await section.getByRole('button', { name: 'Copy' }).click();
		await expect(section.getByText('Copied.')).toBeVisible();
		await expect(section.getByText('Secret set', { exact: true })).toBeVisible();
		await expect(section.getByLabel('Client secret')).toHaveValue('');
		await expect(section.getByLabel('Client secret')).toHaveAttribute('type', 'password');
		expect(await section.textContent()).not.toContain('do-not-display-this-secret');
		await expect(section.getByText(/Quick Connect is off/i)).toBeVisible();

		// Invalid when enabling without openid or without any allowlist entry.
		const save = section.getByRole('button', { name: 'Save' });
		await section.getByLabel('Allowed emails').fill('');
		await section.getByLabel('Allowed groups').fill('');
		await expect(section.getByText(/Add at least one allowed email or group/i)).toBeVisible();
		await expect(save).toBeDisabled();
		await section.getByLabel('Allowed emails').fill('owner@example.test');
		await section.getByLabel('Allowed groups').fill('infrastructure-admins');
		await section.getByLabel('Scopes').fill('profile email');
		await expect(section.getByText('Scopes must include openid.')).toBeVisible();
		await expect(save).toBeDisabled();
		await section.getByLabel('Scopes').fill('openid profile email groups');

		// Allowlist accepts commas/newlines and is sent as an array; secret stays omitted.
		await section.getByLabel('Allowed emails').fill('owner@example.test, second@example.test');
		await section.getByLabel('Provider name').fill('Pocket ID SSO');
		await save.click();
		await expect(section.getByRole('status')).toHaveText('Sign-in settings saved.');
		await expect.poll(() => putCount).toBe(1);
		expect(lastBody).toMatchObject({
			enabled: true,
			providerName: 'Pocket ID SSO',
			issuerUrl: 'https://auth.example.test',
			clientId: 'buzz',
			scopes: 'openid profile email groups',
			allowedEmails: ['owner@example.test', 'second@example.test'],
			allowedGroups: ['infrastructure-admins'],
			clearClientSecret: false
		});
		expect(lastBody!.clientSecret).toBeUndefined();

		// A new secret is write-only and cleared from the field after saving.
		await section.getByLabel('Client secret').fill('new-top-secret');
		await save.click();
		await expect.poll(() => putCount).toBe(2);
		expect(lastBody!.clientSecret).toBe('new-top-secret');
		expect(lastBody!.clearClientSecret).toBe(false);
		await expect(section.getByLabel('Client secret')).toHaveValue('');
		await expect(section.getByText('Secret set', { exact: true })).toBeVisible();

		// Explicit clear removes the stored secret without sending a new value.
		await section.getByRole('checkbox', { name: /clear/i }).check();
		await save.click();
		await expect.poll(() => putCount).toBe(3);
		expect(lastBody!.clearClientSecret).toBe(true);
		expect(lastBody!.clientSecret).toBeUndefined();
		await expect(section.getByText('No secret stored', { exact: true })).toBeVisible();
		await expect(section.getByRole('checkbox', { name: /clear/i })).toHaveCount(0);

		// API error message is shown in an alert.
		failNext = { status: 400, message: 'Issuer discovery failed for that URL.' };
		await save.click();
		const alert = section.getByRole('alert');
		await expect(alert).toHaveText('Issuer discovery failed for that URL.');
		expect(await section.getByLabel('Provider name').inputValue()).toBe('Pocket ID SSO');
	});
});
