// Now Playing's blended background, cover and heart depend on reading the
// song and its cover. These cover the ways a device switch used to leave them
// missing until a different song was played: a cover read that failed once, a
// transferred queue whose entries carried no song or cover, and a paused
// transfer whose read failed.
import { expect, test, type Browser, type BrowserContext, type Page } from '@playwright/test';
import { e2eUsername, e2ePassword } from './e2e-env.ts';

const DESKTOP_UA =
	'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36';
const IPHONE_UA =
	'Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Mobile/15E148 Safari/604.1';

interface DevSession { ctx: BrowserContext; page: Page; origin: string; csrf: string }

async function openDevice(browser: Browser, baseURL: string | undefined, opts: { viewport?: {width:number;height:number}; userAgent?: string; mobile?: boolean }): Promise<DevSession> {
	if (!baseURL) throw new Error('baseURL required');
	const origin = new URL(baseURL).origin;
	const ctx = await browser.newContext({
		baseURL,
		viewport: opts.viewport ?? { width: 1440, height: 900 },
		userAgent: opts.userAgent,
		isMobile: opts.mobile ?? false,
		hasTouch: opts.mobile ?? false,
		deviceScaleFactor: opts.mobile ? 2 : 1
	});
	const login = await ctx.request.post('/api/v1/auth/password', {
		headers: { Origin: origin },
		data: { username: e2eUsername, password: e2ePassword, deviceId: `cover-switch-${Math.random().toString(36).slice(2, 10)}` }
	});
	expect(login.ok(), 'sign in').toBe(true);
	const state = (await (await ctx.request.get('/api/v1/auth/state')).json()) as { csrfToken: string };
	const page = await ctx.newPage();
	await page.emulateMedia({ colorScheme: 'dark' });
	await page.goto('/');
	await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
	return { ctx, page, origin, csrf: state.csrfToken };
}

async function playAlbum(page: Page, albumId: string, firstTitle: string): Promise<void> {
	await page.goto(`/album/${albumId}`);
	await page.locator('.album-hero .button--primary', { hasText: 'Play' }).click();
	await expect(page.locator('.player .title')).toHaveText(firstTitle);
	await expect.poll(() => page.evaluate(() => !document.querySelector('audio')?.paused), { timeout: 10_000 }).toBe(true);
}

async function snapshotOf(s: DevSession): Promise<any> {
	const clientId = await s.page.evaluate(() => sessionStorage.getItem('music.clientId') ?? '').catch(() => '');
	const path = clientId ? `/api/v1/devices?clientId=${encodeURIComponent(clientId)}` : '/api/v1/devices';
	return await (await s.ctx.request.get(path)).json();
}

async function myDeviceId(s: DevSession): Promise<string> {
	let id = '';
	await expect.poll(async () => {
		const snap = await snapshotOf(s).catch(() => null);
		id = snap?.devices.find((d: any) => d.thisDevice)?.id ?? '';
		return id;
	}, { timeout: 15_000 }).not.toBe('');
	return id;
}

async function waitDevicesOnline(s: DevSession, count: number): Promise<void> {
	await expect.poll(async () => {
		const snap = await snapshotOf(s).catch(() => null);
		return snap ? snap.devices.filter((d: any) => d.online).length : 0;
	}, { timeout: 15_000 }).toBeGreaterThanOrEqual(count);
}

async function npState(page: Page): Promise<any> {
	return page.evaluate(() => {
		const amb = document.querySelector('.art-ambient');
		const cs = amb ? getComputedStyle(amb) : null;
		const tone = cs?.getPropertyValue('--music-cover-tone')?.trim() ?? null;
		const hearts = [...document.querySelectorAll('.now .heart')].filter((el) => {
			const r = (el as HTMLElement).getBoundingClientRect();
			const st = getComputedStyle(el);
			return r.width > 0 && st.display !== 'none' && st.visibility !== 'hidden';
		}).length;
		const loadedImgs = document.querySelectorAll('.now .art .artwork img.loaded').length;
		return {
			tone,
			meta: document.querySelector('meta[name="theme-color"]')?.getAttribute('content') ?? null,
			htmlBg: getComputedStyle(document.documentElement).backgroundColor,
			heartsVisible: hearts,
			loadedImgs,
			title: document.querySelector('.now .title-frame h2')?.textContent ?? null,
			artPlaceholder: document.querySelectorAll('.now .art .artwork img').length
		};
	});
}

async function openPicker(page: Page, phone: boolean): Promise<void> {
	const btn = phone ? page.locator('.player .mini-devices .devices-button') : page.locator('.player .extras .devices-button');
	await expect(btn).toBeVisible();
	await btn.click();
	await expect(page.locator('.device-dialog')).toBeVisible();
}

test('a cover read that fails once still gives the background and cover when the network returns', async ({ browser, baseURL }) => {
	test.setTimeout(90_000);
	const phone = await openDevice(browser, baseURL, { userAgent: IPHONE_UA, viewport: { width: 390, height: 844 }, mobile: true });
	try {
		let artRequests = 0;
		await phone.page.route('**/api/v1/art/alb-1*', async (route) => { artRequests += 1; await route.abort(); });
		await playAlbum(phone.page, 'alb-1', 'Glass Meridian');
		await phone.page.goto('/now-playing');
		await expect(phone.page.locator('.now .art')).toBeVisible();
		await phone.page.waitForTimeout(1_500);
		const during = await npState(phone.page);
		// Network recovers: a fresh resolveArt would now succeed.
		await phone.page.unroute('**/api/v1/art/alb-1*');
		await phone.page.waitForTimeout(4_000);
		const after = await npState(phone.page);
		// Correct behavior: backdrop/hearts recover without a song change.
		expect(after.heartsVisible, 'heart present locally').toBeGreaterThan(0);
		expect(after.tone, 'tone recovered').not.toBe('rgb(20, 20, 20)');
		expect(after.loadedImgs, 'cover loaded').toBeGreaterThan(0);
	} finally { await phone.ctx.close(); }
});

test('after a transfer to this phone, the next song still gets its cover, background and heart', async ({ browser, baseURL }) => {
	test.setTimeout(120_000);
	const desktop = await openDevice(browser, baseURL, { userAgent: DESKTOP_UA });
	const phone = await openDevice(browser, baseURL, { userAgent: IPHONE_UA, viewport: { width: 390, height: 844 }, mobile: true });
	try {
		const phoneId = await myDeviceId(phone);
		await playAlbum(desktop.page, 'alb-1', 'Glass Meridian');
		await waitDevicesOnline(phone, 2);
		await phone.page.goto('/');
		await expect(phone.page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
		await openPicker(phone.page, true);
		await phone.page.locator(`.device-row[data-device-id="${phoneId}"]`).click();
		await expect.poll(async () => (await snapshotOf(phone)).activeDeviceId, { timeout: 15_000 }).toBe(phoneId);
		await expect.poll(() => phone.page.evaluate(() => !document.querySelector('audio')?.paused), { timeout: 15_000 }).toBe(true);
		await phone.page.goto('/now-playing');
		await phone.page.waitForTimeout(2_000);
		const first = await npState(phone.page);
		await phone.page.getByRole('button', { name: 'Next', exact: true }).click();
		await expect(phone.page.locator('.now .title-frame h2')).toHaveText('Paper Orbit', { timeout: 10_000 });
		await expect.poll(() => phone.page.evaluate(() => !document.querySelector('audio')?.paused), { timeout: 15_000 }).toBe(true);
		await phone.page.waitForTimeout(2_500);
		const nxt = await npState(phone.page);
		expect(nxt.heartsVisible, 'heart on next song').toBeGreaterThan(0);
		expect(nxt.loadedImgs, 'cover on next song').toBeGreaterThan(0);
		expect(nxt.tone, 'backdrop tone on next song').not.toBe('rgb(20, 20, 20)');
	} finally { await desktop.ctx.close(); await phone.ctx.close(); }
});

test('a paused transfer whose song read failed still gets its heart, cover and background', async ({ browser, baseURL }) => {
	test.setTimeout(120_000);
	const desktop = await openDevice(browser, baseURL, { userAgent: DESKTOP_UA });
	const phone = await openDevice(browser, baseURL, { userAgent: IPHONE_UA, viewport: { width: 390, height: 844 }, mobile: true });
	try {
		const phoneId = await myDeviceId(phone);
		await playAlbum(desktop.page, 'alb-1', 'Glass Meridian');
		await waitDevicesOnline(phone, 2);
		await desktop.page.getByRole('button', { name: 'Pause', exact: true }).first().click();
		await expect.poll(() => desktop.page.evaluate(() => document.querySelector('audio')?.paused), { timeout: 10_000 }).toBe(true);
		// The first read of the song on the transfer target fails; later ones work.
		let reads = 0;
		await phone.page.route('**/api/v1/tracks/trk-101', (route) => {
			if (route.request().method() !== 'GET') return route.continue();
			reads += 1;
			return reads === 1 ? route.abort() : route.continue();
		});
		await phone.page.goto('/');
		await expect(phone.page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
		await openPicker(phone.page, true);
		await phone.page.locator(`.device-row[data-device-id="${phoneId}"]`).click();
		await expect.poll(async () => (await snapshotOf(phone)).activeDeviceId, { timeout: 15_000 }).toBe(phoneId);
		await phone.page.goto('/now-playing');
		// It recovers by itself while paused: no Play press, no other song.
		await expect
			.poll(async () => (await npState(phone.page)).heartsVisible, { timeout: 15_000 })
			.toBeGreaterThan(0);
		const paused = await npState(phone.page);
		expect(paused.title).toContain('Glass Meridian');
		await expect
			.poll(async () => (await npState(phone.page)).loadedImgs, { timeout: 15_000 })
			.toBeGreaterThan(0);
		// Pressing Play on the same song keeps all three.
		await phone.page.getByRole('button', { name: 'Play', exact: true }).first().click();
		await expect.poll(() => phone.page.evaluate(() => !document.querySelector('audio')?.paused), { timeout: 15_000 }).toBe(true);
		await phone.page.waitForTimeout(2_000);
		const playing = await npState(phone.page);
		expect(playing.heartsVisible, 'heart after play').toBeGreaterThan(0);
		expect(playing.loadedImgs, 'cover after play same song').toBeGreaterThan(0);
		expect(playing.tone, 'tone after play same song').not.toBe('rgb(20, 20, 20)');
	} finally { await desktop.ctx.close(); await phone.ctx.close(); }
});
