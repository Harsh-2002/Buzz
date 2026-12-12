import { expect, test, type Browser, type BrowserContext } from '@playwright/test';
import { e2ePassword, e2eUsername, isComposed } from './e2e-env.ts';
import { enforceShellCsp, watchCsp } from './csp-shell.ts';

// This filename contains party-guest.preview.spec.ts so it runs only through
// playwright.preview.config.ts: against the production build, where vite
// preview sends no headers (so the Go server's hash policy is applied here by
// csp-shell.ts) or, with MUSIC_E2E_ORIGIN, against the real Go service and its
// own headers.

async function signIn(context: BrowserContext, origin: string): Promise<string> {
	const login = await context.request.post('/api/v1/auth/password', {
		headers: { Origin: origin },
		data: {
			username: e2eUsername,
			password: e2ePassword,
			deviceId: `csp-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 6)}`
		}
	});
	expect(login.ok(), 'sign in').toBe(true);
	const { csrfToken } = (await (await context.request.get('/api/v1/auth/state')).json()) as {
		csrfToken: string;
	};
	return csrfToken;
}

async function makeGuestRoom(
	browser: Browser,
	baseURL: string
): Promise<{ guestUrl: string; roomId: string; cleanup: () => Promise<void> }> {
	const origin = new URL(baseURL).origin;
	const hostCtx = await browser.newContext({ baseURL });
	const csrf = await signIn(hostCtx, origin);
	const headers = { Origin: origin, 'X-CSRF-Token': csrf };
	const created = await (
		await hostCtx.request.post('/api/v1/party/rooms', {
			headers,
			data: { name: 'Policy room', visibility: 'public', guestAcknowledgement: true }
		})
	).json();
	return {
		guestUrl: created.guestUrl as string,
		roomId: created.room.id as string,
		cleanup: async () => {
			await hostCtx.request
				.delete(`/api/v1/party/rooms/${created.room.id}`, { headers })
				.catch(() => undefined);
			await hostCtx.close();
		}
	};
}

test('Home, the guest landing and Settings run under a hash-only script policy with no violations', async ({
	browser,
	baseURL
}) => {
	if (!baseURL) throw new Error('Preview base URL is required.');
	const origin = new URL(baseURL).origin;
	const room = await makeGuestRoom(browser, baseURL);
	// A service worker would answer navigations without the injected policy.
	const member = await browser.newContext({ baseURL, serviceWorkers: 'block' });
	const guestCtx = await browser.newContext({ baseURL, serviceWorkers: 'block' });
	try {
		if (!isComposed) {
			await enforceShellCsp(member);
			await enforceShellCsp(guestCtx);
		}

		await signIn(member, origin);
		const page = await member.newPage();
		const memberWatch = await watchCsp(page);
		await page.goto('/');
		await expect(page.locator('.app-nav')).toBeVisible();
		await expect(page.locator('#music-boot')).toHaveCount(0);
		await page.goto('/settings');
		await expect(page.getByRole('heading', { level: 1, name: 'Settings' })).toBeVisible();
		await expect(page.locator('#music-boot')).toHaveCount(0);

		const guest = await guestCtx.newPage();
		const guestWatch = await watchCsp(guest);
		await guest.goto(room.guestUrl);
		await expect(guest.getByRole('heading', { level: 1, name: 'Join this party' })).toBeVisible();
		await expect(guest.locator('#music-boot')).toHaveCount(0);
		// The inline strip script ran under the policy: the secret left the bar.
		expect(guest.url()).not.toContain('pg_');
		await guest.getByLabel('Your name').fill('Vic');
		await guest.getByRole('button', { name: 'Join this party' }).click();
		await expect(guest.getByRole('heading', { level: 1, name: 'Policy room' })).toBeVisible();
		await guest.waitForTimeout(500);

		for (const [label, watch] of [
			['member', memberWatch],
			['guest', guestWatch]
		] as const) {
			expect(watch.policies.length, `${label} documents carried a policy`).toBeGreaterThan(0);
			for (const policy of watch.policies) {
				const script = /(?:^|;\s*)script-src ([^;]*)/.exec(policy)?.[1] ?? '';
				expect(script, `${label} script-src`).toContain("'self'");
				expect(script, `${label} script-src`).not.toContain("'unsafe-inline'");
				expect(script, `${label} script-src`).toMatch(/'sha256-[A-Za-z0-9+/=]+'/);
			}
			expect(await watch.violations(), `${label} violations`).toEqual([]);
		}
	} finally {
		await member.close();
		await guestCtx.close();
		await room.cleanup();
	}
});

test('a stalled boot on a guest link reloads that guest address, never the member app', async ({
	browser,
	baseURL
}) => {
	if (!baseURL) throw new Error('Preview base URL is required.');
	const room = await makeGuestRoom(browser, baseURL);
	const ctx = await browser.newContext({ baseURL, serviceWorkers: 'block' });
	try {
		const page = await ctx.newPage();
		// The app never loads, so the boot screen's slow-start recovery appears.
		await page.route('**/_app/**', (route) => route.abort());
		await page.goto(room.guestUrl);
		await expect(page.locator('#music-boot-status')).toHaveText('Opening the party…');
		const recovery = page.locator('#music-boot-recovery');
		await expect(recovery).toBeVisible({ timeout: 20_000 });
		const link = recovery.getByRole('link', { name: 'Reload Buzz' });
		const href = await link.getAttribute('href');
		expect(href).toBe(`/party?room=${room.roomId}&guest=1`);
		expect(href).not.toContain('pg_');
		expect(page.url()).not.toContain('pg_');

		// The ordinary boot still reloads the app.
		const plain = await ctx.newPage();
		await plain.route('**/_app/**', (route) => route.abort());
		await plain.goto('/');
		await expect(plain.locator('#music-boot-recovery')).toBeVisible({ timeout: 20_000 });
		expect(await plain.locator('.music-boot__reload').getAttribute('href')).toBe('/');
	} finally {
		await ctx.close();
		await room.cleanup();
	}
});
