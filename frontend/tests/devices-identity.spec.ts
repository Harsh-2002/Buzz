import {
	expect,
	test,
	type Browser,
	type BrowserContext,
	type Locator,
	type Page
} from '@playwright/test';
import { isComposed, e2eUsername, e2ePassword } from './e2e-env.ts';

// Fixture describe below is skipped under the composed binary, and the
// composed describe at the end is skipped without one (MUSIC_E2E_ORIGIN).

const DESKTOP_UA =
	'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36';

interface DeviceSession {
	ctx: BrowserContext;
	page: Page;
	origin: string;
	csrf: string;
}

interface DeviceRowLike {
	id: string;
	name: string;
	thisDevice: boolean;
	online: boolean;
}

interface DevicesSnapshotLike {
	devices: DeviceRowLike[];
}

async function openDevice(
	browser: Browser,
	baseURL: string | undefined,
	opts: {
		userAgent?: string;
		initScript?: string;
		beforeGoto?: (page: Page) => Promise<void>;
	}
): Promise<DeviceSession> {
	if (!baseURL) throw new Error('Fixture base URL is required.');
	const origin = new URL(baseURL).origin;
	const ctx = await browser.newContext({
		baseURL,
		viewport: { width: 1440, height: 900 },
		userAgent: opts.userAgent
	});
	const login = await ctx.request.post('/api/v1/auth/password', {
		headers: { Origin: origin },
		data: {
			username: e2eUsername,
			password: e2ePassword,
			deviceId: `devices-identity-${Math.random().toString(36).slice(2, 10)}`
		}
	});
	expect(login.ok(), 'sign in').toBe(true);
	const state = (await (await ctx.request.get('/api/v1/auth/state')).json()) as {
		csrfToken: string;
	};
	if (opts.initScript) await ctx.addInitScript(opts.initScript);
	const page = await ctx.newPage();
	if (opts.beforeGoto) await opts.beforeGoto(page);
	await page.goto('/');
	await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
	return { ctx, page, origin, csrf: state.csrfToken };
}

/** Snapshot as this tab's client sees it (sessionStorage clientId = "you"). */
async function snapshotOf(session: DeviceSession, clientId?: string): Promise<DevicesSnapshotLike> {
	const cid =
		clientId ??
		(await session.page.evaluate(() => sessionStorage.getItem('music.clientId') ?? '').catch(() => ''));
	const path = cid ? `/api/v1/devices?clientId=${encodeURIComponent(cid)}` : '/api/v1/devices';
	const response = await session.ctx.request.get(path);
	expect(response.ok()).toBe(true);
	return (await response.json()) as DevicesSnapshotLike;
}

async function myDeviceId(session: DeviceSession): Promise<string> {
	let id = '';
	await expect
		.poll(async () => {
			const snap = await snapshotOf(session).catch(() => null);
			id = snap?.devices.find((d) => d.thisDevice)?.id ?? '';
			return id;
		}, { timeout: 15_000 })
		.not.toBe('');
	return id;
}

function rowById(page: Page, id: string): Locator {
	return page.locator(`.device-row[data-device-id="${id}"]`);
}

/** Drop this tab's server-side client record (what a session rotation, a
 * prune after a freeze, or a server restart does to the in-memory hub). */
async function dropServerClient(session: DeviceSession): Promise<{ clientId: string; status: number }> {
	return session.page.evaluate(async () => {
		const state = await (await fetch('/api/v1/auth/state')).json();
		const cid = sessionStorage.getItem('music.clientId') ?? '';
		const res = await fetch('/api/v1/devices/me/unregister', {
			method: 'POST',
			headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': state.csrfToken },
			body: JSON.stringify({ clientId: cid })
		});
		return { clientId: cid, status: res.status };
	});
}

async function playAlbum(page: Page, albumId: string, firstTitle: string): Promise<void> {
	await page.goto(`/album/${albumId}`);
	await page.locator('.album-hero .button--primary', { hasText: 'Play' }).click();
	await expect(page.locator('.player .title')).toHaveText(firstTitle);
	await expect
		.poll(() => page.evaluate(() => !document.querySelector('audio')?.paused), { timeout: 10_000 })
		.toBe(true);
}

test.describe('Device identity self-healing', () => {
	test.skip(isComposed, 'Requires the fixture Devices server.');
	test('a tab whose server client record is gone re-registers as the same device', async ({
		browser,
		baseURL
	}) => {
		test.setTimeout(90_000);
		const desktop = await openDevice(browser, baseURL, { userAgent: DESKTOP_UA });
		try {
			const id = await myDeviceId(desktop);
			await desktop.page.goto('/settings');
			const row = rowById(desktop.page, id);
			await expect(row).toContainText('This device');
			await expect(row.getByRole('button', { name: 'Forget' })).toHaveCount(0);

			const dropped = await dropServerClient(desktop);
			expect(dropped.status).toBe(204);

			// Wake the (same, foreground) tab: the forced heartbeat meets the
			// 404 and the tab must heal itself without a reload or user action.
			await desktop.page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')));

			await expect
				.poll(
					async () => {
						const snap = await snapshotOf(desktop).catch(() => null);
						return snap ? snap.devices.filter((d) => d.id === id && d.thisDevice).length : 0;
					},
					{ timeout: 25_000, message: 'tab should re-register as the same device' }
				)
				.toBe(1);
			const snap = await snapshotOf(desktop);
			expect(snap.devices.filter((d) => d.id === id)).toHaveLength(1);
			await expect(row).toContainText('This device');
			await expect(row.getByRole('button', { name: 'Forget' })).toHaveCount(0);
		} finally {
			await desktop.ctx.close();
		}
	});

	test('a transient first-register failure retries instead of disabling Devices for the tab', async ({
		browser,
		baseURL
	}) => {
		test.setTimeout(90_000);
		let failed = false;
		const desktop = await openDevice(browser, baseURL, {
			userAgent: DESKTOP_UA,
			beforeGoto: async (page) => {
				await page.route('**/api/v1/devices/register', async (route) => {
					if (!failed) {
						failed = true;
						await route.fulfill({
							status: 500,
							contentType: 'application/json',
							body: JSON.stringify({ error: { code: 'internal', message: 'boom' } })
						});
						return;
					}
					await route.continue();
				});
			}
		});
		try {
			expect(failed).toBe(true);
			const button = desktop.page.locator('.player .extras .devices-button');
			await expect(button, 'Devices button should appear after the retry').toBeVisible({
				timeout: 25_000
			});
			const id = await myDeviceId(desktop);
			await desktop.page.goto('/settings');
			await expect(rowById(desktop.page, id)).toContainText('This device');
		} finally {
			await desktop.ctx.close();
		}
	});

	test('Brave label survives a mid-session storage clear without minting a second row', async ({
		browser,
		baseURL
	}) => {
		test.setTimeout(120_000);
		const desktop = await openDevice(browser, baseURL, {
			userAgent: DESKTOP_UA,
			initScript: `Object.defineProperty(navigator, 'brave', {
				value: { isBrave: async () => { await new Promise((r) => setTimeout(r, 200)); return true; } },
				configurable: true
			});`
		});
		try {
			const id = await myDeviceId(desktop);
			await expect
				.poll(async () => {
					const snap = await snapshotOf(desktop).catch(() => null);
					return snap?.devices.find((d) => d.id === id)?.name ?? '';
				}, { timeout: 15_000 })
				.toContain('Brave on Windows');
			const before = await snapshotOf(desktop);
			const idsBefore = before.devices.map((d) => d.id).sort();
			await desktop.page.goto('/settings');
			await expect(rowById(desktop.page, id)).toContainText('This device');

			const { clientId } = await dropServerClient(desktop);
			await desktop.page.evaluate(() => {
				localStorage.removeItem('music.deviceId');
				sessionStorage.removeItem('music.clientId');
				document.dispatchEvent(new Event('visibilitychange'));
			});

			await expect
				.poll(
					async () => {
						const snap = await snapshotOf(desktop, clientId).catch(() => null);
						return snap ? snap.devices.filter((d) => d.id === id && d.thisDevice).length : 0;
					},
					{ timeout: 25_000, message: 'same Brave device should heal after storage clear' }
				)
				.toBe(1);
			const after = await snapshotOf(desktop, clientId);
			expect(after.devices.map((d) => d.id).sort()).toEqual(idsBefore);
			// Asserted in place (no navigation): a reload after a storage
			// clear legitimately registers as a new device, but the live
			// tab must keep its identity without one.
			await expect(rowById(desktop.page, id)).toContainText('This device');
			await expect(rowById(desktop.page, id).getByRole('button', { name: 'Forget' })).toHaveCount(0);
		} finally {
			await desktop.ctx.close();
		}
	});

	test('forgetting this device is refused by the server and never offered', async ({
		browser,
		baseURL
	}) => {
		test.setTimeout(90_000);
		const desktop = await openDevice(browser, baseURL, { userAgent: DESKTOP_UA });
		try {
			const id = await myDeviceId(desktop);
			const status = await desktop.page.evaluate(async (deviceId) => {
				const state = await (await fetch('/api/v1/auth/state')).json();
				const res = await fetch(`/api/v1/devices/${deviceId}`, {
					method: 'DELETE',
					headers: { 'X-CSRF-Token': state.csrfToken }
				});
				return res.status;
			}, id);
			expect(status, 'DELETE own device').toBe(403);
			const snap = await snapshotOf(desktop);
			expect(snap.devices.some((d) => d.id === id)).toBe(true);
			await desktop.page.goto('/settings');
			await expect(rowById(desktop.page, id)).toContainText('This device');
			await expect(rowById(desktop.page, id).getByRole('button', { name: 'Forget' })).toHaveCount(0);
		} finally {
			await desktop.ctx.close();
		}
	});

	test('a freeze/resume cycle alone revives heartbeats', async ({ browser, baseURL }) => {
		test.setTimeout(90_000);
		let beats = 0;
		const desktop = await openDevice(browser, baseURL, {
			userAgent: DESKTOP_UA,
			beforeGoto: async (page) => {
				await page.route('**/api/v1/devices/me/heartbeat', async (route) => {
					beats += 1;
					await route.continue();
				});
			}
		});
		try {
			await expect.poll(() => beats, { timeout: 15_000 }).toBeGreaterThanOrEqual(1);
			const seen = beats;
			await desktop.page.evaluate(() => document.dispatchEvent(new Event('resume')));
			await expect
				.poll(() => beats, { timeout: 10_000, message: 'resume should force a heartbeat' })
				.toBeGreaterThan(seen);
		} finally {
			await desktop.ctx.close();
		}
	});

	test('double-tapping Play all does not double-dispatch the replacement queue', async ({
		browser,
		baseURL
	}) => {
		test.setTimeout(120_000);
		const desktop = await openDevice(browser, baseURL, { userAgent: DESKTOP_UA });
		try {
			await playAlbum(desktop.page, 'alb-1', 'Glass Meridian');
			await desktop.page.goto('/now-playing');
			await desktop.page.getByRole('tab', { name: 'Related' }).click();
			await expect(desktop.page.locator('.related-list li').first()).toBeVisible({
				timeout: 15_000
			});
			const playAll = desktop.page.getByRole('button', { name: 'Play all', exact: true });
			await expect(playAll).toBeVisible({ timeout: 15_000 });
			const related = await desktop.page.locator('.related-list li').count();
			expect(related).toBeGreaterThan(0);

			let queueAdds = 0;
			const commandLog: string[] = [];
			desktop.page.on('request', (req) => {
				if (!req.url().endsWith('/api/v1/devices/commands') || req.method() !== 'POST') return;
				try {
					const body = JSON.parse(req.postData() ?? '{}') as { kind?: string; baseRevision?: number };
					commandLog.push(`${body.kind}@rev${body.baseRevision}`);
					if (body.kind === 'queue_add') queueAdds += 1;
				} catch {
					// ignore non-JSON
				}
			});
			desktop.page.on('response', async (res) => {
				if (!res.url().endsWith('/api/v1/devices/commands') || res.request().method() !== 'POST') return;
				commandLog.push(`-> ${res.status()}`);
			});
			await desktop.page.evaluate(() => {
				const button = [...document.querySelectorAll('button')].find(
					(b) => b.textContent?.trim() === 'Play all'
				);
				button?.click();
				button?.click();
			});
			// Wait until the dispatch count settles.
			let last = -1;
			for (let i = 0; i < 24; i++) {
				await desktop.page.waitForTimeout(1000);
				if (queueAdds === last && queueAdds > 0) break;
				last = queueAdds;
			}
			expect(
				queueAdds,
				`one replacement queue, not two; commands: ${commandLog.join(' ')}`
			).toBeLessThanOrEqual(related + 1);
		} finally {
			await desktop.ctx.close();
		}
	});
});

test.describe('Device identity self-healing (composed Go binary)', () => {
	test.skip(!isComposed, 'Requires the composed Go binary (MUSIC_E2E_ORIGIN).');

	test('a tab whose server client record is gone re-registers as the same device', async ({
		browser,
		baseURL
	}) => {
		test.setTimeout(90_000);
		const desktop = await openDevice(browser, baseURL, { userAgent: DESKTOP_UA });
		try {
			const id = await myDeviceId(desktop);
			await desktop.page.goto('/settings');
			const row = rowById(desktop.page, id);
			await expect(row).toContainText('This device');
			await expect(row.getByRole('button', { name: 'Forget' })).toHaveCount(0);

			// The Go server refuses forget-own-device too.
			const delStatus = await desktop.page.evaluate(async (deviceId) => {
				const state = await (await fetch('/api/v1/auth/state')).json();
				const res = await fetch(`/api/v1/devices/${deviceId}`, {
					method: 'DELETE',
					headers: { 'X-CSRF-Token': state.csrfToken }
				});
				return res.status;
			}, id);
			expect(delStatus, 'DELETE own device (composed)').toBe(403);

			const dropped = await dropServerClient(desktop);
			expect(dropped.status).toBe(204);
			await desktop.page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')));

			await expect
				.poll(
					async () => {
						const snap = await snapshotOf(desktop).catch(() => null);
						return snap ? snap.devices.filter((d) => d.id === id && d.thisDevice).length : 0;
					},
					{ timeout: 25_000, message: 'tab should re-register as the same device (composed)' }
				)
				.toBe(1);
			const snap = await snapshotOf(desktop);
			expect(snap.devices.filter((d) => d.id === id)).toHaveLength(1);
			await expect(row).toContainText('This device');
			await expect(row.getByRole('button', { name: 'Forget' })).toHaveCount(0);
		} finally {
			await desktop.ctx.close();
		}
	});
});
