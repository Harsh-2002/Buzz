import { expect, test } from '@playwright/test';
import { isComposed } from './e2e-env.ts';

test.skip(isComposed, 'Runs against the fixture preview build (npm run test:preview).');

/**
 * The production build, with its real service worker. A guest page must not
 * register one, must not be cached by one that already exists, and must not
 * move while the room updates.
 */
test('a built guest page is never cached or registered, and it does not shift', async ({
	browser,
	baseURL
}) => {
	if (!baseURL) throw new Error('Preview base URL is required.');
	const origin = new URL(baseURL).origin;
	const hostCtx = await browser.newContext({ baseURL });
	const login = await hostCtx.request.post('/api/v1/auth/password', {
		headers: { Origin: origin },
		data: { username: 'demo-a', password: 'fixture', deviceId: `guest-preview-${Date.now().toString(36)}` }
	});
	expect(login.ok()).toBe(true);
	const { csrfToken } = (await (await hostCtx.request.get('/api/v1/auth/state')).json()) as { csrfToken: string };
	const headers = { Origin: origin, 'X-CSRF-Token': csrfToken };
	const created = await (
		await hostCtx.request.post('/api/v1/party/rooms', {
			headers,
			data: { name: 'Preview room', visibility: 'public', guestAcknowledgement: true }
		})
	).json();
	const roomId = created.room.id as string;
	const guestUrl = created.guestUrl as string;

	try {
		// A browser that already runs the app's service worker (a member used it).
		const controlled = await browser.newContext({ baseURL });
		const member = await controlled.newPage();
		await member.goto('/');
		await member.evaluate(async () => {
			await navigator.serviceWorker.ready;
		});
		await member.reload();
		expect(await member.evaluate(() => Boolean(navigator.serviceWorker.controller))).toBe(true);

		await member.goto(guestUrl);
		await expect(member.getByRole('heading', { level: 1, name: 'Join this party' })).toBeVisible();
		await expect(member.locator('#music-boot')).toHaveCount(0);
		await expect(member.locator('.guest-shell')).toBeVisible();
		await member.getByLabel('Your name').fill('Wren');
		await member.getByRole('button', { name: 'Join this party' }).click();
		await expect(member.getByRole('heading', { level: 1, name: 'Preview room' })).toBeVisible();
		const cached = await member.evaluate(async () => {
			const urls: string[] = [];
			for (const key of await caches.keys()) {
				const cache = await caches.open(key);
				for (const request of await cache.keys()) urls.push(request.url);
			}
			return urls;
		});
		expect(cached.length).toBeGreaterThan(0);
		for (const url of cached) {
			expect(url).not.toMatch(/guest|\/api\/|\/party/);
			expect(url).not.toContain('pg_');
		}
		await controlled.close();

		// A browser with no worker: a guest page does not install one.
		const fresh = await browser.newContext({ baseURL, viewport: { width: 390, height: 844 } });
		const guest = await fresh.newPage();
		await guest.addInitScript(() => {
			(window as unknown as { __cls: number }).__cls = 0;
			new PerformanceObserver((list) => {
				for (const entry of list.getEntries() as unknown as Array<{ value: number; hadRecentInput: boolean }>) {
					if (!entry.hadRecentInput) (window as unknown as { __cls: number }).__cls += entry.value;
				}
			}).observe({ type: 'layout-shift', buffered: true });
		});
		await guest.goto(guestUrl);
		await expect(guest.getByRole('heading', { level: 1, name: 'Join this party' })).toBeVisible();
		await guest.getByLabel('Your name').fill('Quin');
		await guest.getByRole('button', { name: 'Join this party' }).click();
		await expect(guest.getByRole('heading', { level: 1, name: 'Preview room' })).toBeVisible();

		const room = await (await hostCtx.request.get(`/api/v1/party/rooms/${roomId}`)).json();
		const added = await (
			await hostCtx.request.post(`/api/v1/party/rooms/${roomId}/queue`, {
				headers,
				data: { trackId: 'trk-101', revision: room.revision }
			})
		).json();
		const entry = added.entries[0];
		await hostCtx.request.put(`/api/v1/party/rooms/${roomId}/playback`, {
			headers,
			data: { entryId: entry.id, playing: true, positionMs: 0, revision: added.revision }
		});
		await expect(guest.locator('[data-guest-title]')).toHaveText(entry.track.title);
		await guest.waitForTimeout(800);

		expect(await guest.evaluate(async () => (await navigator.serviceWorker.getRegistrations()).length)).toBe(0);
		expect(await guest.evaluate(async () => (await caches.keys()).length)).toBe(0);
		expect(await guest.evaluate(() => (window as unknown as { __cls: number }).__cls)).toBeLessThanOrEqual(0.02);
		await fresh.close();
	} finally {
		await hostCtx.request
			.delete(`/api/v1/party/rooms/${roomId}`, { headers })
			.catch(() => undefined);
		await hostCtx.close();
	}
});
