import { expect, test, type APIRequestContext, type Page } from '@playwright/test';
import { isComposed } from './e2e-env.ts';

test.skip(isComposed, 'Requires the local Party room and Quick Connect fixtures.');

async function createInvite(request: APIRequestContext, origin: string) {
	const login = await request.post('/api/v1/auth/password', {
		headers: { Origin: origin },
		data: { username: 'demo-b', password: 'fixture', deviceId: 'party-fixture-host' }
	});
	expect(login.ok()).toBe(true);
	const auth = await request.get('/api/v1/auth/state');
	const { csrfToken } = await auth.json();
	const created = await request.post('/api/v1/party/rooms', {
		headers: { Origin: origin, 'X-CSRF-Token': csrfToken }
	});
	expect(created.status()).toBe(201);
	const { room, invite } = (await created.json()) as { room: { id: string }; invite: string };
	return { roomPath: `/party?room=${room.id}`, invite };
}

async function signIn(page: Page, password = 'fixture'): Promise<void> {
	await page.getByLabel('Username').fill('demo-a');
	await page.getByLabel('Password').fill(password);
	await page.getByRole('button', { name: 'Sign in', exact: true }).click();
}

for (const method of ['password', 'Quick Connect']) {
	test(`resumes and joins a Party invite after ${method} sign-in`, async ({
		page,
		request,
		baseURL
	}) => {
		const { roomPath, invite } = await createInvite(request, new URL(baseURL!).origin);
		let leakedOutsideJoin = false;
		page.on('request', (request) => {
			if (request.url().includes(invite) || request.headers()['referer']?.includes(invite)) {
				leakedOutsideJoin = true;
			}
			if (!request.url().endsWith('/join') && request.postData()?.includes(invite)) {
				leakedOutsideJoin = true;
			}
		});
		await page.goto(`${roomPath}#${invite}`);
		await expect(page).toHaveURL(`${baseURL}/setup`);
		expect(
			await page.evaluate((token) => {
				return [...Object.values(localStorage), ...Object.values(sessionStorage)].some(
					(value) => value.includes(token)
				);
			}, invite)
		).toBe(false);

		if (method === 'password') {
			await signIn(page, 'wrong-password');
			await expect(page.getByRole('alert')).toHaveText('Check your username and password.');
			await signIn(page);
		} else {
			await page.getByRole('button', { name: 'Use Quick Connect', exact: true }).click();
		}

		await expect(page.getByText('Join this party as Demo A.')).toBeVisible();
		await page.getByRole('button', { name: 'Join this party' }).click();
		// An empty party lands on its hub, where the invite and people live.
		await expect(page.locator('.party-hub')).toBeVisible();
		await expect(page.getByRole('heading', { level: 2, name: 'Invite' })).toBeVisible();
		await expect(page).toHaveURL(`${baseURL}${roomPath}`);
		expect(leakedOutsideJoin).toBe(false);
	});
}

test('expires a pending invite before password sign-in finishes', async ({ page }) => {
	await page.goto('/party?room=fixture-room#fixture-invite');
	await expect(page).toHaveURL(/\/setup$/);
	await page.clock.setSystemTime(Date.now() + 11 * 60 * 1000);
	await signIn(page);
	await expect(page.getByRole('heading', { name: 'Home', exact: true })).toBeVisible();
});

test('ignores an off-origin destination supplied to Setup', async ({ page, baseURL }) => {
	await page.goto('/setup?next=https%3A%2F%2Fexample.invalid%2Fparty%3Froom%3Dother#fixture-invite');
	await signIn(page);
	await expect(page).toHaveURL(`${baseURL}/`);
});

test('an invalid invite is rejected and removed after sign-in', async ({ page, baseURL }) => {
	await page.goto('/party?room=fixture-room#fixture-invite');
	await expect(page).toHaveURL(/\/setup$/);
	await signIn(page);
	await page.getByRole('button', { name: 'Join this party' }).click();
	await expect(page.getByRole('alert')).toContainText('This invite is invalid or has expired.');
	await expect(page).toHaveURL(`${baseURL}/party?room=fixture-room`);
});

test('does not resume a pending invite when a different tab signs in', async ({ page, context }) => {
	await page.goto('/party?room=fixture-room#fixture-invite');
	await expect(page).toHaveURL(/\/setup$/);
	const otherTab = await context.newPage();
	await otherTab.goto('/setup');
	await signIn(otherTab);
	await expect(otherTab.getByRole('heading', { name: 'Home', exact: true })).toBeVisible();
	await expect(page.getByRole('heading', { name: 'Home', exact: true })).toBeVisible();
});

test('clears an unjoined invite when the authenticated account changes', async ({
	page,
	context,
	request,
	baseURL
}) => {
	const origin = new URL(baseURL!).origin;
	const { roomPath, invite } = await createInvite(request, origin);
	await page.goto(`${roomPath}#${invite}`);
	await signIn(page);
	await expect(page.getByText('Join this party as Demo A.')).toBeVisible();

	const auth = await context.request.get('/api/v1/auth/state');
	const { csrfToken } = await auth.json();
	const switched = await context.request.post('/api/v1/auth/password', {
		headers: { Origin: origin, 'X-CSRF-Token': csrfToken },
		data: { username: 'demo-b', password: 'fixture', deviceId: 'party-fixture-guest' }
	});
	expect(switched.ok()).toBe(true);
	// Signal the session change independently of window focus.
	await page.evaluate(() => {
		const channel = new BroadcastChannel('music-account');
		channel.postMessage({ type: 'login' });
		channel.close();
	});
	await expect(page).toHaveURL(`${baseURL}${roomPath}`);
	await expect(page.getByRole('button', { name: 'Join this party' })).toHaveCount(0);
});
