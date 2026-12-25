import {
	expect,
	test,
	type Browser,
	type BrowserContext,
	type Locator,
	type Page
} from '@playwright/test';
import {
	isComposed,
	e2ePassword,
	e2eSecondPassword,
	e2eSecondUsername,
	e2eUsername
} from './e2e-env.ts';
import { installFlickerProbe } from './helpers/no-flicker.ts';

test.skip(!isComposed, 'Requires the composed Go binary (MUSIC_E2E_ORIGIN).');

const DESKTOP_UA =
	'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36';
const IPHONE_UA =
	'Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Mobile/15E148 Safari/604.1';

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
	isActivePlayer: boolean;
	mode: string;
	blocked?: boolean;
}

interface DevicesSnapshotLike {
	revision: number;
	epoch: number;
	devices: DeviceRowLike[];
	playback: {
		entryId: string | null;
		playing: boolean;
		blocked?: boolean;
		positionMs: number;
		queue: Array<{ entryId: string; trackId: string; title: string }>;
		currentIndex: number;
	} | null;
	activeDeviceId: string;
}

async function openDevice(
	browser: Browser,
	baseURL: string | undefined,
	opts: {
		viewport?: { width: number; height: number };
		userAgent?: string;
		mobile?: boolean;
		initScript?: string;
		username?: string;
		password?: string;
	}
): Promise<DeviceSession> {
	if (!baseURL) throw new Error('Fixture base URL is required.');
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
		data: {
			username: opts.username ?? e2eUsername,
			password: opts.password ?? e2ePassword,
			deviceId: `devices-spec-${Math.random().toString(36).slice(2, 10)}`
		}
	});
	expect(login.ok(), 'sign in').toBe(true);
	const state = (await (await ctx.request.get('/api/v1/auth/state')).json()) as {
		csrfToken: string;
	};
	if (opts.initScript) await ctx.addInitScript(opts.initScript);
	const page = await ctx.newPage();
	await page.goto('/');
	await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
	return { ctx, page, origin, csrf: state.csrfToken };
}

function playerBar(page: Page): Locator {
	return page.getByRole('region', { name: 'Player', exact: true });
}

async function audioState(page: Page): Promise<{ paused: boolean; currentTime: number }> {
	return page.evaluate(() => {
		const audio = document.querySelector('audio');
		return {
			paused: audio ? audio.paused : true,
			currentTime: audio ? audio.currentTime : 0
		};
	});
}

async function playAlbum(page: Page, albumId: string, firstTitle: string): Promise<void> {
	await page.goto(`/album/${albumId}`);
	await page.locator('.album-hero .button--primary', { hasText: 'Play' }).click();
	await expect(page.locator('.player .title')).toHaveText(firstTitle);
	await expect
		.poll(() => page.evaluate(() => !document.querySelector('audio')?.paused), {
			timeout: 10_000
		})
		.toBe(true);
}

async function snapshotOf(session: DeviceSession): Promise<DevicesSnapshotLike> {
	// A bare GET /devices has you:null and no thisDevice flags; the client's
	// tab id (sessionStorage) is what marks this device.
	const clientId = await session.page
		.evaluate(() => sessionStorage.getItem('music.clientId') ?? '')
		.catch(() => '');
	const path = clientId ? `/api/v1/devices?clientId=${encodeURIComponent(clientId)}` : '/api/v1/devices';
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

async function waitDevicesOnline(session: DeviceSession, count: number): Promise<void> {
	await expect
		.poll(async () => {
			const snap = await snapshotOf(session).catch(() => null);
			return snap ? snap.devices.filter((d) => d.online).length : 0;
		}, { timeout: 15_000 })
		.toBeGreaterThanOrEqual(count);
}

/** The visible Devices button for this surface (mini on phones, extras >=600). */
function devicesButton(page: Page, phone: boolean): Locator {
	return phone
		? page.locator('.player .mini-devices .devices-button')
		: page.locator('.player .extras .devices-button');
}

async function openPicker(page: Page, phone: boolean): Promise<void> {
	const button = devicesButton(page, phone);
	await expect(button).toBeVisible();
	await button.click();
	await expect(page.locator('.device-dialog')).toBeVisible();
	await expect(page.getByRole('heading', { name: 'Play on' })).toBeVisible();
}

function rowById(page: Page, id: string): Locator {
	return page.locator(`.device-row[data-device-id="${id}"]`);
}

test.describe('Devices (Play on)', () => {
	test('two contexts register with UA-derived labels and presence', async ({ browser, baseURL }) => {
		test.setTimeout(90_000);
		const desktop = await openDevice(browser, baseURL, { userAgent: DESKTOP_UA });
		const phone = await openDevice(browser, baseURL, {
			userAgent: IPHONE_UA,
			viewport: { width: 390, height: 844 },
			mobile: true
		});
		try {
			const desktopId = await myDeviceId(desktop);
			const phoneId = await myDeviceId(phone);
			await playAlbum(desktop.page, 'alb-1', 'Glass Meridian');
			await waitDevicesOnline(phone, 2);
			// Opening the phone app must not take over: desktop keeps playing.
			await expect.poll(() => audioState(phone.page).then((a) => a.paused)).toBe(true);
			await expect.poll(() => audioState(desktop.page).then((a) => !a.paused)).toBe(true);
			const snap = await snapshotOf(phone);
			expect(snap.devices.find((d) => d.id === phoneId)?.name).toContain('Safari on iPhone');
			expect(snap.devices.find((d) => d.id === desktopId)?.name).toContain('Chrome on Windows');

			await openPicker(phone.page, true);
			await expect(rowById(phone.page, phoneId)).toContainText('This device');
			const currentCard = phone.page.locator(`.device-row.current[data-device-id="${desktopId}"]`);
			await expect(currentCard).toBeVisible();
			await expect(currentCard).toContainText('Playing');
			await expect(currentCard).toContainText('Glass Meridian');
			await phone.page.keyboard.press('Escape');
			await expect(phone.page.locator('.device-dialog')).toBeHidden();

			await expect(playerBar(phone.page).locator('.device-line')).toContainText('Playing on');
			await expect(playerBar(phone.page).locator('.title')).toHaveText('Glass Meridian');
		} finally {
			await desktop.ctx.close();
			await phone.ctx.close();
		}
	});

	test('remote pause, play, next, seek and queue edit from a controller', async ({
		browser,
		baseURL
	}) => {
		test.setTimeout(120_000);
		const desktop = await openDevice(browser, baseURL, { userAgent: DESKTOP_UA });
		const phone = await openDevice(browser, baseURL, {
			userAgent: IPHONE_UA,
			viewport: { width: 390, height: 844 },
			mobile: true
		});
		try {
			await playAlbum(desktop.page, 'alb-1', 'Glass Meridian');
			await waitDevicesOnline(phone, 2);
			await expect(playerBar(phone.page).getByRole('button', { name: 'Pause', exact: true })).toBeVisible();

			await playerBar(phone.page).getByRole('button', { name: 'Pause', exact: true }).click();
			await expect
				.poll(() => audioState(desktop.page).then((a) => a.paused), { timeout: 10_000 })
				.toBe(true);

			// A remote play() needs recent user activation on the target in
			// autoplay-strict browsers; a click on the desktop bar gives it.
			await desktop.page.locator('.player .meta').click();
			await desktop.page.waitForURL('/now-playing');
			await playerBar(phone.page).getByRole('button', { name: 'Play', exact: true }).click();
			await expect
				.poll(() => audioState(desktop.page).then((a) => !a.paused), { timeout: 10_000 })
				.toBe(true);

			await phone.page.goto('/now-playing');
			// A fresh touch on the desktop re-arms its autoplay activation for
			// the remote next, exactly like walking over and tapping it.
			await desktop.page.locator('.player .meta').click();
			await phone.page.getByRole('button', { name: 'Next' }).click();
			await expect
				.poll(async () => {
					const snap = await snapshotOf(desktop);
					return snap.playback?.queue.find((q) => q.entryId === snap.playback?.entryId)?.title;
				}, { timeout: 10_000 })
				.toBe('Paper Orbit');
			await expect
				.poll(() => audioState(desktop.page).then((a) => !a.paused), { timeout: 10_000 })
				.toBe(true);

			await phone.page
				.locator('.now .seek input[type="range"][aria-label="Seek"]')
				.evaluate((el: HTMLInputElement) => {
					el.value = '4000';
					el.dispatchEvent(new Event('input', { bubbles: true }));
				});
			await expect
				.poll(() => audioState(desktop.page).then((a) => a.currentTime), { timeout: 10_000 })
				.toBeGreaterThanOrEqual(3);

			const before = (await snapshotOf(desktop)).playback?.queue.length ?? 0;
			await phone.page.goto('/queue');
			await expect(phone.page.locator('.remote-row').first()).toBeVisible();
			await phone.page.locator('.remote-row .row-remove').first().click();
			await expect
				.poll(async () => (await snapshotOf(phone)).playback?.queue.length ?? 0, { timeout: 10_000 })
				.toBe(before - 1);
		} finally {
			await desktop.ctx.close();
			await phone.ctx.close();
		}
	});

	test('transfer carries position with no double audio and no skip history', async ({
		browser,
		baseURL
	}) => {
		test.setTimeout(120_000);
		const desktop = await openDevice(browser, baseURL, { userAgent: DESKTOP_UA });
		const phone = await openDevice(browser, baseURL, {
			userAgent: IPHONE_UA,
			viewport: { width: 390, height: 844 },
			mobile: true
		});
		const historyBodies: string[] = [];
		for (const s of [desktop, phone]) {
			s.page.on('request', (r) => {
				if (r.url().includes('/history/events')) historyBodies.push(r.postData() ?? '');
			});
		}
		try {
			const phoneId = await myDeviceId(phone);
			await playAlbum(desktop.page, 'alb-1', 'Glass Meridian');
			await waitDevicesOnline(phone, 2);
			await expect
				.poll(() => audioState(desktop.page).then((a) => a.currentTime), { timeout: 10_000 })
				.toBeGreaterThanOrEqual(2);
			const desktopPos = (await audioState(desktop.page)).currentTime;

			await openPicker(phone.page, true);
			await rowById(phone.page, phoneId).click();

			await expect
				.poll(() => audioState(phone.page).then((a) => !a.paused), { timeout: 15_000 })
				.toBe(true);
			await expect
				.poll(() => audioState(desktop.page).then((a) => a.paused), { timeout: 15_000 })
				.toBe(true);
			await expect
				.poll(() => audioState(phone.page).then((a) => a.currentTime), { timeout: 10_000 })
				.toBeGreaterThanOrEqual(desktopPos - 1.5);
			const phonePos = (await audioState(phone.page)).currentTime;
			expect(phonePos).toBeLessThanOrEqual(desktopPos + 5);
			const both = await Promise.all([audioState(desktop.page), audioState(phone.page)]);
			expect(both.filter((a) => !a.paused)).toHaveLength(1);
			expect(historyBodies.join('\n')).not.toContain('"skip"');
		} finally {
			await desktop.ctx.close();
			await phone.ctx.close();
		}
	});

	test('explicit play on a controller takes over; opening the app does not', async ({
		browser,
		baseURL
	}) => {
		test.setTimeout(120_000);
		const desktop = await openDevice(browser, baseURL, { userAgent: DESKTOP_UA });
		const phone = await openDevice(browser, baseURL, {
			userAgent: IPHONE_UA,
			viewport: { width: 390, height: 844 },
			mobile: true
		});
		try {
			await playAlbum(desktop.page, 'alb-1', 'Glass Meridian');
			await waitDevicesOnline(phone, 2);
			await expect.poll(() => audioState(desktop.page).then((a) => !a.paused)).toBe(true);

			await playAlbum(phone.page, 'alb-2', 'Tidal Notions');
			await expect
				.poll(() => audioState(desktop.page).then((a) => a.paused), { timeout: 15_000 })
				.toBe(true);
			await expect
				.poll(() => audioState(phone.page).then((a) => !a.paused), { timeout: 15_000 })
				.toBe(true);
			await expect(playerBar(desktop.page).locator('.device-line')).toContainText('Playing on');
		} finally {
			await desktop.ctx.close();
			await phone.ctx.close();
		}
	});

	test('active device away stays put; Play on this device recovers control', async ({
		browser,
		baseURL
	}) => {
		test.setTimeout(300_000);
		const desktop = await openDevice(browser, baseURL, { userAgent: DESKTOP_UA });
		const phone = await openDevice(browser, baseURL, {
			userAgent: IPHONE_UA,
			viewport: { width: 390, height: 844 },
			mobile: true
		});
		try {
			const desktopId = await myDeviceId(desktop);
			const phoneId = await myDeviceId(phone);
			await playAlbum(desktop.page, 'alb-1', 'Glass Meridian');
			await waitDevicesOnline(phone, 2);
			// Pause first: a paused player's presence window is 45s, not 90s.
			await playerBar(desktop.page).getByRole('button', { name: 'Pause', exact: true }).click();
			await expect.poll(() => audioState(desktop.page).then((a) => a.paused)).toBe(true);
			// Let a post-pause heartbeat land (30s cadence) so the away
			// window is the paused 45s, not the audible 90s.
			await desktop.page.waitForTimeout(32_000);
			await desktop.ctx.close();

			await openPicker(phone.page, true);
			const awayRow = rowById(phone.page, desktopId);
			await expect
				.poll(async () => (await awayRow.innerText()).toLowerCase(), { timeout: 70_000 })
				.toContain('away');
			await expect(awayRow.locator('button')).toHaveCount(0);

			await rowById(phone.page, phoneId).click();
			// Paused transfer loads paused on the phone; a tap there plays it.
			await expect(playerBar(phone.page).locator('.title')).toHaveText('Glass Meridian');
			await playerBar(phone.page).getByRole('button', { name: 'Play', exact: true }).click();
			await expect
				.poll(() => audioState(phone.page).then((a) => !a.paused), { timeout: 15_000 })
				.toBe(true);
		} finally {
			await phone.ctx.close().catch(() => {});
		}
	});

	test('controller reconnect restores the snapshot without double audio', async ({
		browser,
		baseURL
	}) => {
		test.setTimeout(120_000);
		const desktop = await openDevice(browser, baseURL, { userAgent: DESKTOP_UA });
		const phone = await openDevice(browser, baseURL, {
			userAgent: IPHONE_UA,
			viewport: { width: 390, height: 844 },
			mobile: true
		});
		try {
			await playAlbum(desktop.page, 'alb-1', 'Glass Meridian');
			await waitDevicesOnline(phone, 2);
			await phone.page.reload();
			await expect(playerBar(phone.page).locator('.title')).toHaveText('Glass Meridian');
			await expect(playerBar(phone.page).locator('.device-line')).toContainText('Playing on');
			await expect.poll(() => audioState(phone.page).then((a) => a.paused)).toBe(true);
			await expect.poll(() => audioState(desktop.page).then((a) => !a.paused)).toBe(true);
		} finally {
			await desktop.ctx.close();
			await phone.ctx.close();
		}
	});

	test('autoplay-blocked transfer mirrors Tap Play there, then a tap completes it', async ({
		browser,
		baseURL
	}) => {
		test.setTimeout(120_000);
		const desktop = await openDevice(browser, baseURL, { userAgent: DESKTOP_UA });
		const phone = await openDevice(browser, baseURL, {
			userAgent: IPHONE_UA,
			viewport: { width: 390, height: 844 },
			mobile: true
		});
		try {
			const phoneId = await myDeviceId(phone);
			await playAlbum(desktop.page, 'alb-1', 'Glass Meridian');
			await waitDevicesOnline(phone, 2);
			await openPicker(phone.page, true);
			await rowById(phone.page, phoneId).click();

			// Chromium may or may not block gesture-less play() in this build.
			// Either the phone lands blocked (desktop keeps playing, the
			// controller shows Tap Play there) or it applied directly with
			// exactly one audible element. Assert the blocked mirror if it
			// appears; otherwise assert the applied single-player outcome.
			const outcome = await expect
				.poll(async () => {
					if (!(await audioState(phone.page)).paused) return 'playing';
					const snap = await snapshotOf(desktop).catch(() => null);
					return snap?.playback?.blocked ? 'blocked' : 'waiting';
				}, { timeout: 12_000 })
				.toMatch(/playing|blocked/)
				.catch(() => 'blocked');
			const phoneAudio = await audioState(phone.page);
			if (phoneAudio.paused && outcome !== 'playing') {
				await expect(playerBar(desktop.page).locator('.device-line')).toContainText('Tap Play on');
				await expect.poll(() => audioState(desktop.page).then((a) => !a.paused)).toBe(true);
				await playerBar(phone.page).getByRole('button', { name: 'Play', exact: true }).click();
			}
			await expect
				.poll(() => audioState(phone.page).then((a) => !a.paused), { timeout: 15_000 })
				.toBe(true);
			await expect
				.poll(() => audioState(desktop.page).then((a) => a.paused), { timeout: 15_000 })
				.toBe(true);
		} finally {
			await desktop.ctx.close();
			await phone.ctx.close();
		}
	});

	test('forget a device in Settings; names are derived, never renamed', async ({
		browser,
		baseURL
	}) => {
		test.setTimeout(120_000);
		const desktop = await openDevice(browser, baseURL, { userAgent: DESKTOP_UA });
		const phone = await openDevice(browser, baseURL, {
			userAgent: IPHONE_UA,
			viewport: { width: 390, height: 844 },
			mobile: true
		});
		try {
			const desktopId = await myDeviceId(desktop);
			await waitDevicesOnline(phone, 2);
			await phone.page.goto('/settings');
			const section = phone.page.locator('#devices');
			await expect(section).toBeVisible();
			const desktopRow = section.locator(`.device-row[data-device-id="${desktopId}"]`);
			// Detection is the naming: no Rename/Reset affordance exists.
			await expect(desktopRow.getByRole('button', { name: 'Rename' })).toHaveCount(0);
			await expect(desktopRow.getByRole('button', { name: 'Reset' })).toHaveCount(0);
			await expect
				.poll(async () => (await snapshotOf(phone)).devices.find((d) => d.id === desktopId)?.name)
				.toContain('Chrome on Windows');
			// And the API has no rename route either.
			const put = await phone.ctx.request.put(`/api/v1/devices/${desktopId}`, {
				headers: { Origin: phone.origin, 'X-CSRF-Token': phone.csrf },
				data: { name: 'Studio Mac' }
			});
			expect(put.status()).toBe(405);

			await desktopRow.getByRole('button', { name: 'Forget', exact: true }).click();
			await desktopRow.getByRole('button', { name: 'Forget', exact: true }).click();
			await expect
				.poll(async () => (await snapshotOf(phone)).devices.some((d) => d.id === desktopId), {
					timeout: 10_000
				})
				.toBe(false);
		} finally {
			await desktop.ctx.close();
			await phone.ctx.close();
		}
	});

	test('stale-epoch commands are rejected and Party rooms stay out of Play on', async ({
		browser,
		baseURL
	}) => {
		test.setTimeout(120_000);
		const desktop = await openDevice(browser, baseURL, { userAgent: DESKTOP_UA });
		const phone = await openDevice(browser, baseURL, {
			userAgent: IPHONE_UA,
			viewport: { width: 390, height: 844 },
			mobile: true
		});
		try {
			const desktopId = await myDeviceId(desktop);
			await playAlbum(desktop.page, 'alb-1', 'Glass Meridian');
			await waitDevicesOnline(phone, 2);
			const snap = await snapshotOf(phone);
			const stale = await phone.ctx.request.post('/api/v1/devices/commands', {
				headers: { Origin: phone.origin, 'X-CSRF-Token': phone.csrf },
				data: {
					commandId: `cmd_stale_${Math.random().toString(36).slice(2, 8)}`,
					kind: 'pause',
					targetDeviceId: snap.activeDeviceId,
					baseEpoch: Math.max(0, snap.epoch - 1),
					baseRevision: snap.revision,
					payload: {}
				}
			});
			expect(stale.status()).toBe(409);
			await expect.poll(() => audioState(desktop.page).then((a) => !a.paused)).toBe(true);

			const created = await desktop.ctx.request.post('/api/v1/party/rooms', {
				headers: { Origin: desktop.origin, 'X-CSRF-Token': desktop.csrf }
			});
			expect(created.ok()).toBe(true);
			const room = ((await created.json()) as { room: { id: string; revision: number } }).room;
			const added = await desktop.ctx.request.post(`/api/v1/party/rooms/${room.id}/queue`, {
				headers: { Origin: desktop.origin, 'X-CSRF-Token': desktop.csrf },
				data: { trackId: 'trk-101', revision: room.revision }
			});
			const roomSnap = (await added.json()) as { revision: number; entries: Array<{ id: string }> };
			await desktop.ctx.request.put(`/api/v1/party/rooms/${room.id}/playback`, {
				headers: { Origin: desktop.origin, 'X-CSRF-Token': desktop.csrf },
				data: {
					entryId: roomSnap.entries[0].id,
					playing: true,
					positionMs: 0,
					revision: roomSnap.revision
				}
			});
			await desktop.page.goto(`/party?room=${room.id}`);
			await expect(desktop.page.locator('.party-hub')).toBeVisible();
			await expect(desktop.page.locator('.player .title')).toHaveText('Glass Meridian');
			await desktop.page.locator('.player .play').click();

			await expect
				.poll(async () => (await snapshotOf(phone)).devices.find((d) => d.id === desktopId)?.mode, {
					timeout: 15_000
				})
				.toBe('party');
			// The unified sheet on the device that is in the room shows the
			// room card instead of the device list.
			await openPicker(desktop.page, false);
			await expect(desktop.page.locator('.room-card')).toBeVisible();
			await expect(desktop.page.locator('.room-card')).toContainText('listening');
			await expect(desktop.page.locator('.device-list')).toHaveCount(0);
			await expect(desktop.page.getByText('Playing in the Party')).toBeVisible();
			await expect(desktop.page.locator('.device-dialog').getByRole('button', { name: 'Invite', exact: true })).toBeVisible();
			await desktop.page.keyboard.press('Escape');
			await expect(desktop.page.locator('.device-dialog')).toBeHidden();

			// API level: a party-mode client refuses a personal claim, and
			// commands/transfers targeting the party device are refused.
			const desktopClientId = await desktop.page.evaluate(
				() => sessionStorage.getItem('music.clientId') ?? ''
			);
			const partyClaim = await desktop.ctx.request.post('/api/v1/devices/me/claim', {
				headers: { Origin: desktop.origin, 'X-CSRF-Token': desktop.csrf },
				data: { clientId: desktopClientId, mode: 'adopt', playing: true }
			});
			expect(partyClaim.status()).toBe(409);
			expect(((await partyClaim.json()) as { error: { code: string } }).error.code).toBe(
				'device_in_party'
			);
			const snap2 = await snapshotOf(phone);
			const partyCmd = await phone.ctx.request.post('/api/v1/devices/commands', {
				headers: { Origin: phone.origin, 'X-CSRF-Token': phone.csrf },
				data: {
					commandId: `cmd_party_${Math.random().toString(36).slice(2, 8)}`,
					kind: 'pause',
					targetDeviceId: desktopId,
					baseEpoch: snap2.epoch,
					baseRevision: snap2.revision,
					payload: {}
				}
			});
			expect(partyCmd.status()).toBe(409);
			expect(((await partyCmd.json()) as { error: { code: string } }).error.code).toBe(
				'device_in_party'
			);
			const partyTransfer = await phone.ctx.request.post('/api/v1/devices/transfer', {
				headers: { Origin: phone.origin, 'X-CSRF-Token': phone.csrf },
				data: {
					commandId: `cmd_partytr_${Math.random().toString(36).slice(2, 8)}`,
					targetDeviceId: desktopId,
					baseEpoch: snap2.epoch,
					baseRevision: snap2.revision,
					play: true
				}
			});
			expect(partyTransfer.status()).toBe(409);
			expect(
				((await partyTransfer.json()) as { error: { code: string } }).error.code
			).toBe('device_in_party');
		} finally {
			await desktop.ctx.close();
			await phone.ctx.close();
		}
	});

	test('command timeout surfaces a notice and picker geometry/a11y holds', async ({
		browser,
		baseURL
	}) => {
		test.setTimeout(120_000);
		const desktop = await openDevice(browser, baseURL, { userAgent: DESKTOP_UA });
		const phone = await openDevice(browser, baseURL, {
			userAgent: IPHONE_UA,
			viewport: { width: 320, height: 568 },
			mobile: true
		});
		try {
			const phoneId = await myDeviceId(phone);
			const desktopId = await myDeviceId(desktop);
			await playAlbum(desktop.page, 'alb-1', 'Glass Meridian');
			await waitDevicesOnline(phone, 2);

			await desktop.page.route('**/api/v1/devices/me/state', (r) => r.abort());
			const probe = await installFlickerProbe(phone.page);
			await playerBar(phone.page).getByRole('button', { name: 'Pause', exact: true }).click();
			await expect(playerBar(phone.page).locator('.device-line')).toContainText(
				"Couldn't pause",
				{ timeout: 12_000 }
			);
			const report = await probe.report();
			expect(report.removedRows).toBe(0);
			expect(report.skeletons).toBe(0);
			expect(report.cls).toBeLessThan(0.01);
			await probe.stop();
			await desktop.page.unroute('**/api/v1/devices/me/state');

			await openPicker(phone.page, true);
			const rowBox = await rowById(phone.page, phoneId).boundingBox();
			expect(rowBox?.height ?? 0).toBeGreaterThanOrEqual(44);
			const dialogBox = await phone.page.locator('.device-dialog').boundingBox();
			expect(dialogBox?.width ?? 999).toBeLessThanOrEqual(320);
			await phone.page.keyboard.press('ArrowDown');
			const firstFocus = await phone.page.evaluate(
				() => document.activeElement?.getAttribute('aria-label') ?? ''
			);
			expect(firstFocus).toBe('Close Play on');
			await phone.page.keyboard.press('ArrowDown');
			const focused = await phone.page.evaluate(
				() => (document.activeElement as HTMLElement | null)?.dataset.deviceId ?? ''
			);
			expect(focused).toBe(phoneId);
			await phone.page.keyboard.press('Escape');
			await expect(phone.page.locator('.device-dialog')).toBeHidden();
			await expect(devicesButton(phone.page, true)).toBeFocused();
		} finally {
			await desktop.ctx.close();
			await phone.ctx.close();
		}
	});

	test('sheet with no other devices and Start a party opens the existing flow', async ({
		browser,
		baseURL
	}) => {
		test.setTimeout(120_000);
		const phone = await openDevice(browser, baseURL, {
			userAgent: IPHONE_UA,
			viewport: { width: 390, height: 844 },
			mobile: true
		});
		try {
			await playAlbum(phone.page, 'alb-1', 'Glass Meridian');
			// Forget every other registered device for this account.
			const snap = await snapshotOf(phone);
			for (const d of snap.devices.filter((row) => !row.thisDevice)) {
				const res = await phone.ctx.request.delete(`/api/v1/devices/${d.id}`, {
					headers: { Origin: phone.origin, 'X-CSRF-Token': phone.csrf }
				});
				expect(res.status()).toBe(204);
			}
			await openPicker(phone.page, true);
			await expect(phone.page.getByText('No other devices')).toBeVisible();
			await expect(phone.page.locator('.device-row.current')).toContainText('Glass Meridian');
			await phone.page.getByRole('button', { name: 'Start a party' }).click();
			await phone.page.waitForURL(/\/party\?room=/);
			await expect(phone.page.getByRole('heading', { level: 1 }).first()).toBeVisible();
			// Clean up the room the sheet created.
			const roomId = new URL(phone.page.url()).searchParams.get('room');
			if (roomId) {
				await phone.ctx.request.delete(`/api/v1/party/rooms/${roomId}`, {
					headers: { Origin: phone.origin, 'X-CSRF-Token': phone.csrf }
				});
			}
		} finally {
			await phone.ctx.close();
		}
	});

	test('cross-account isolation, auth rejections, appearance mode, ordinal naming', async ({
		browser,
		baseURL
	}) => {
		test.setTimeout(120_000);
		const a = await openDevice(browser, baseURL, { userAgent: DESKTOP_UA });
		const b = await openDevice(browser, baseURL, {
			userAgent: IPHONE_UA,
			viewport: { width: 390, height: 844 },
			mobile: true,
			username: e2eSecondUsername,
			password: e2eSecondPassword
		});
		try {
			if (!baseURL) throw new Error('Composed base URL is required.');
			const snapA = await snapshotOf(a);
			await waitDevicesOnline(a, 1);
			const snapB = await snapshotOf(b);
			// No cross-account leak: B sees none of A's devices, and vice versa.
			const bIds = new Set(snapB.devices.map((d) => d.id));
			for (const d of snapA.devices) expect(bIds.has(d.id)).toBe(false);
			const aIds = new Set((await snapshotOf(a)).devices.map((d) => d.id));
			for (const d of snapB.devices) expect(aIds.has(d.id)).toBe(false);

			// A claims via the API; B cannot rename, forget or poll A's data.
			const aDeviceId = await myDeviceId(a);
			const aClientId = await a.page.evaluate(
				() => sessionStorage.getItem('music.clientId') ?? ''
			);
			const claim = await a.ctx.request.post('/api/v1/devices/me/claim', {
				headers: { Origin: a.origin, 'X-CSRF-Token': a.csrf },
				data: {
					clientId: aClientId,
					mode: 'replace',
					playing: false,
					queue: [{ entryId: 'ent_cross1', trackId: 'trk-101', title: 'Glass Meridian' }],
					currentEntryId: 'ent_cross1'
				}
			});
			expect(claim.ok()).toBe(true);
			const snapClaimed = await snapshotOf(a);
			const cmdId = `cmd_cross_${Math.random().toString(36).slice(2, 8)}`;
			const dispatched = await b.ctx.request.post('/api/v1/devices/commands', {
				// B dispatching against A's epoch must not reach A's command log
				// under B's account; the poll below is the isolation check.
				headers: { Origin: b.origin, 'X-CSRF-Token': b.csrf },
				data: {
					commandId: cmdId,
					kind: 'pause',
					targetDeviceId: aDeviceId,
					baseEpoch: snapClaimed.epoch,
					baseRevision: snapClaimed.revision,
					payload: {}
				}
			});
			// B's account has no such device: 404 regardless of epoch.
			expect(dispatched.status()).toBe(404);
			// A command A actually dispatched is invisible to B's account.
			const aCmdId = `cmd_crossa_${Math.random().toString(36).slice(2, 8)}`;
			const aDispatched = await a.ctx.request.post('/api/v1/devices/commands', {
				headers: { Origin: a.origin, 'X-CSRF-Token': a.csrf },
				data: {
					commandId: aCmdId,
					kind: 'pause',
					targetDeviceId: aDeviceId,
					baseEpoch: snapClaimed.epoch,
					baseRevision: snapClaimed.revision,
					payload: {}
				}
			});
			expect(aDispatched.status()).toBe(202);
			// The player client settles it from its own SSE stream; a poll by
			// the owner still succeeds, by the other account it does not.
			await expect
				.poll(async () => (await a.ctx.request.get(`/api/v1/devices/commands/${aCmdId}`)).status(), {
					timeout: 10_000
				})
				.toBe(200);
			const bPoll = await b.ctx.request.get(`/api/v1/devices/commands/${aCmdId}`);
			expect(bPoll.status()).toBe(404);
			const bRename = await b.ctx.request.put(`/api/v1/devices/${aDeviceId}`, {
				headers: { Origin: b.origin, 'X-CSRF-Token': b.csrf },
				data: { name: 'Hijacked' }
			});
			// No rename route exists for anyone: PUT is refused outright.
			expect(bRename.status()).toBe(405);
			const bForget = await b.ctx.request.delete(`/api/v1/devices/${aDeviceId}`, {
				headers: { Origin: b.origin, 'X-CSRF-Token': b.csrf }
			});
			expect(bForget.status()).toBe(404);

			// Unauthenticated, missing-CSRF and wrong-Origin rejections.
			const anon = await browser.newContext({ baseURL });
			try {
				const unauth = await anon.request.get('/api/v1/devices');
				expect(unauth.status()).toBe(401);
				expect(((await unauth.json()) as { error: { code: string } }).error.code).toBe(
					'unauthenticated'
				);
			} finally {
				await anon.close();
			}
			const noCsrf = await a.ctx.request.post('/api/v1/devices/register', {
				headers: { Origin: a.origin },
				data: { browserKey: 'cross-no-csrf-1', name: 'Probe Tablet', kind: 'tablet' }
			});
			expect(noCsrf.status()).toBe(403);
			const badOrigin = await a.ctx.request.post('/api/v1/devices/register', {
				headers: { Origin: 'http://evil.example', 'X-CSRF-Token': a.csrf },
				data: { browserKey: 'cross-bad-origin-1', name: 'Probe Tablet', kind: 'tablet' }
			});
			expect(badOrigin.status()).toBe(403);

			// Naming validation and the server ordinal rule (unique base label).
			const badKind = await a.ctx.request.post('/api/v1/devices/register', {
				headers: { Origin: a.origin, 'X-CSRF-Token': a.csrf },
				data: { browserKey: 'cross-bad-kind-1', name: 'Probe Tablet', kind: 'laptop' }
			});
			expect(badKind.status()).toBe(400);
			expect(((await badKind.json()) as { error: { code: string; field?: string } }).error).toMatchObject({
				code: 'invalid_request',
				field: 'kind'
			});
			// No rename route exists, whatever the name: PUT is refused (405).
			const badName = await a.ctx.request.put(`/api/v1/devices/${aDeviceId}`, {
				headers: { Origin: a.origin, 'X-CSRF-Token': a.csrf },
				data: { name: '   ' }
			});
			expect(badName.status()).toBe(405);
			const suffix = Math.random().toString(36).slice(2, 10);
			const baseLabel = `Probe Tablet ${suffix}`;
			const first = await a.ctx.request.post('/api/v1/devices/register', {
				headers: { Origin: a.origin, 'X-CSRF-Token': a.csrf },
				data: {
					browserKey: `cross-ord-a-${suffix}`,
					clientId: `cli_ord_a_${suffix}`,
					name: baseLabel,
					kind: 'tablet',
					standalone: false
				}
			});
			expect(first.ok()).toBe(true);
			expect(((await first.json()) as { name: string }).name).toBe(baseLabel);
			const second = await a.ctx.request.post('/api/v1/devices/register', {
				headers: { Origin: a.origin, 'X-CSRF-Token': a.csrf },
				data: {
					browserKey: `cross-ord-b-${suffix}`,
					clientId: `cli_ord_b_${suffix}`,
					name: baseLabel,
					kind: 'tablet',
					standalone: false
				}
			});
			expect(second.ok()).toBe(true);
			expect(((await second.json()) as { name: string }).name).toBe(`${baseLabel} (2)`);

			// Appearance mode round trip through the real API.
			const putMode = await a.ctx.request.put('/api/v1/preferences/appearance', {
				headers: { Origin: a.origin, 'X-CSRF-Token': a.csrf },
				data: { mode: 'dark' }
			});
			expect(putMode.ok()).toBe(true);
			expect(await putMode.json()).toMatchObject({ mode: 'dark', modeSet: true });
			const putPalette = await a.ctx.request.put('/api/v1/preferences/appearance', {
				headers: { Origin: a.origin, 'X-CSRF-Token': a.csrf },
				data: { day: 'ocean' }
			});
			expect(putPalette.ok()).toBe(true);
			// A palette alone does not change the saved mode.
			expect(await putPalette.json()).toMatchObject({ day: 'ocean', mode: 'dark', modeSet: true });
			const got = await a.ctx.request.get('/api/v1/preferences/appearance');
			expect(got.ok()).toBe(true);
			expect(await got.json()).toMatchObject({ day: 'ocean', mode: 'dark', modeSet: true });
			const putSystem = await a.ctx.request.put('/api/v1/preferences/appearance', {
				headers: { Origin: a.origin, 'X-CSRF-Token': a.csrf },
				data: { mode: 'system' }
			});
			expect(await putSystem.json()).toMatchObject({ mode: 'system', modeSet: true });
			const badMode = await a.ctx.request.put('/api/v1/preferences/appearance', {
				headers: { Origin: a.origin, 'X-CSRF-Token': a.csrf },
				data: { mode: 'midnight' }
			});
			expect(badMode.status()).toBe(400);
		} finally {
			await a.ctx.close();
			await b.ctx.close();
		}
	});

	test('offline hides Play on honestly', async ({ browser, baseURL }) => {
		test.setTimeout(60_000);
		const session = await openDevice(browser, baseURL, {
			userAgent: IPHONE_UA,
			viewport: { width: 390, height: 844 },
			mobile: true
		});
		try {
			await session.page.route('**/api/v1/devices/**', (r) => r.abort());
			await session.page.reload();
			await expect(session.page.locator('.devices-button')).toHaveCount(0);
		} finally {
			await session.ctx.close();
		}
	});
});

/** The controller's displayed timeline on Now Playing: seek value (ms) and its spoken text. */
async function controllerTimeline(page: Page): Promise<{ ms: number; text: string }> {
	return page.evaluate(() => {
		const input = document.querySelector<HTMLInputElement>('.now .seek input[type="range"]');
		return { ms: input ? Number(input.value) : Number.NaN, text: input?.getAttribute('aria-valuetext') ?? '' };
	});
}

test.describe('Devices timeline sync', () => {
	test('the controller timeline follows the audio on the playing device', async ({
		browser,
		baseURL
	}) => {
		test.setTimeout(120_000);
		const desktop = await openDevice(browser, baseURL, { userAgent: DESKTOP_UA });
		const phone = await openDevice(browser, baseURL, {
			userAgent: IPHONE_UA,
			viewport: { width: 390, height: 844 },
			mobile: true
		});
		try {
			await playAlbum(desktop.page, 'alb-1', 'Glass Meridian');
			await waitDevicesOnline(phone, 2);
			await phone.page.goto('/now-playing');
			// Never NaN / 0:00 while a track plays (a record without serverTime did this).
			await expect
				.poll(async () => (await controllerTimeline(phone.page)).ms, { timeout: 15_000 })
				.toBeGreaterThan(500);
			const samples: Array<{ phone: number; audio: number }> = [];
			for (let i = 0; i < 3; i += 1) {
				await phone.page.waitForTimeout(3_000);
				const [tl, audio] = await Promise.all([
					controllerTimeline(phone.page),
					audioState(desktop.page)
				]);
				expect(Number.isFinite(tl.ms), 'finite timeline').toBe(true);
				expect(tl.text).not.toMatch(/NaN/);
				samples.push({ phone: tl.ms, audio: audio.currentTime * 1000 });
			}
			for (const s of samples) expect(Math.abs(s.phone - s.audio)).toBeLessThanOrEqual(1_500);
			// Both clocks advance together.
			const dPhone = samples[2].phone - samples[0].phone;
			const dAudio = samples[2].audio - samples[0].audio;
			expect(dPhone).toBeGreaterThan(3_000);
			expect(Math.abs(dPhone - dAudio)).toBeLessThanOrEqual(1_200);
		} finally {
			await desktop.ctx.close();
			await phone.ctx.close();
		}
	});

	test('a jump in the playing audio is corrected on the controller', async ({
		browser,
		baseURL
	}) => {
		test.setTimeout(120_000);
		const desktop = await openDevice(browser, baseURL, { userAgent: DESKTOP_UA });
		const phone = await openDevice(browser, baseURL, {
			userAgent: IPHONE_UA,
			viewport: { width: 390, height: 844 },
			mobile: true
		});
		try {
			await playAlbum(desktop.page, 'alb-1', 'Glass Meridian');
			await waitDevicesOnline(phone, 2);
			await phone.page.goto('/now-playing');
			await expect
				.poll(() => audioState(desktop.page).then((a) => a.currentTime), { timeout: 15_000 })
				.toBeGreaterThanOrEqual(6);
			// A stall or buffering costs the playing device several seconds the
			// controller cannot know about; simulate it by moving the audio back.
			await desktop.page.evaluate(() => {
				const audio = document.querySelector('audio');
				if (audio) audio.currentTime = Math.max(0, audio.currentTime - 4);
			});
			// The playing device reports a correction; the controller re-anchors.
			await expect
				.poll(
					async () => {
						const [tl, audio] = await Promise.all([
							controllerTimeline(phone.page),
							audioState(desktop.page)
						]);
						return Math.abs(tl.ms - audio.currentTime * 1000);
					},
					{ timeout: 25_000, intervals: [500] }
				)
				.toBeLessThanOrEqual(1_500);
		} finally {
			await desktop.ctx.close();
			await phone.ctx.close();
		}
	});

	test('pause here, play there: the other device resumes from the same spot', async ({
		browser,
		baseURL
	}) => {
		test.setTimeout(120_000);
		const desktop = await openDevice(browser, baseURL, { userAgent: DESKTOP_UA });
		const phone = await openDevice(browser, baseURL, {
			userAgent: IPHONE_UA,
			viewport: { width: 390, height: 844 },
			mobile: true
		});
		try {
			const phoneId = await myDeviceId(phone);
			await playAlbum(desktop.page, 'alb-1', 'Glass Meridian');
			await waitDevicesOnline(phone, 2);
			await expect
				.poll(() => audioState(desktop.page).then((a) => a.currentTime), { timeout: 15_000 })
				.toBeGreaterThanOrEqual(4);
			// Pause on the playing device itself.
			await desktop.page.getByRole('button', { name: 'Pause', exact: true }).first().click();
			await expect
				.poll(() => audioState(desktop.page).then((a) => a.paused), { timeout: 10_000 })
				.toBe(true);
			const pausedAt = (await audioState(desktop.page)).currentTime;
			// The controller shows the paused spot, not 0:00.
			await phone.page.goto('/now-playing');
			await expect
				.poll(async () => Math.abs((await controllerTimeline(phone.page)).ms - pausedAt * 1000), {
					timeout: 15_000
				})
				.toBeLessThanOrEqual(1_500);
			// Switch the speaker to the phone (the mini player's button lives on Home).
			await phone.page.goto('/');
			await expect(phone.page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
			await openPicker(phone.page, true);
			await rowById(phone.page, phoneId).click();
			// The phone becomes the player, loaded at the paused spot (a transfer
			// from a paused device stays paused, like pressing play there next).
			await expect
				.poll(async () => (await snapshotOf(phone)).activeDeviceId, { timeout: 15_000 })
				.toBe(phoneId);
			await expect(playerBar(phone.page).locator('.device-line')).not.toContainText('Playing on');
			expect((await audioState(desktop.page)).paused).toBe(true);
			await playerBar(phone.page).getByRole('button', { name: 'Play', exact: true }).click();
			await expect
				.poll(() => audioState(phone.page).then((a) => !a.paused), { timeout: 15_000 })
				.toBe(true);
			const phoneStart = (await audioState(phone.page)).currentTime;
			// Resumes from where it stopped: not 0:00 and not far ahead.
			expect(phoneStart).toBeGreaterThanOrEqual(pausedAt - 1.5);
			expect(phoneStart).toBeLessThanOrEqual(pausedAt + 4);
			expect((await audioState(desktop.page)).paused).toBe(true);
		} finally {
			await desktop.ctx.close();
			await phone.ctx.close();
		}
	});
});

test.describe('Live account sync', () => {
	async function api(
		s: DeviceSession,
		method: 'PUT' | 'DELETE' | 'POST',
		path: string,
		data?: unknown
	): Promise<void> {
		const response = await s.ctx.request.fetch(path, {
			method,
			headers: { Origin: s.origin, 'X-CSRF-Token': s.csrf },
			data
		});
		expect(response.ok(), `${method} ${path}`).toBe(true);
	}

	test('likes, profile name, appearance and playlists change live on the other device', async ({
		browser,
		baseURL
	}) => {
		test.setTimeout(150_000);
		const desktop = await openDevice(browser, baseURL, { userAgent: DESKTOP_UA });
		const phone = await openDevice(browser, baseURL, {
			userAgent: IPHONE_UA,
			viewport: { width: 390, height: 844 },
			mobile: true
		});
		try {
			await playAlbum(desktop.page, 'alb-1', 'Glass Meridian');
			await waitDevicesOnline(phone, 2);
			const snap = await snapshotOf(desktop);
			const trackId =
				snap.playback?.queue.find((q) => q.entryId === snap.playback?.entryId)?.trackId ?? '';
			expect(trackId).not.toBe('');

			// Likes: the phone's heart for the playing track follows, no reload.
			await phone.page.goto('/now-playing');
			const heart = phone.page.locator('.now').getByRole('button', { name: /Liked Songs$/ }).first();
			// Start from whatever the fixture account has and flip it both ways.
			const startedLiked = (await heart.getAttribute('aria-pressed')) === 'true';
			const flip = async (liked: boolean): Promise<void> => {
				await api(desktop, liked ? 'PUT' : 'DELETE', `/api/v1/tracks/${trackId}/favorite`);
				await expect(heart).toHaveAttribute('aria-pressed', liked ? 'true' : 'false', {
					timeout: 8_000
				});
			};
			await flip(!startedLiked);
			await flip(startedLiked);

			// Profile name: Settings on the phone shows the new name live.
			// Events are not replayed: wait until the phone's stream is open.
			const settingsStream = phone.page.waitForResponse((r) =>
				r.url().includes('/api/v1/devices/me/events')
			);
			await phone.page.goto('/settings');
			await settingsStream;
			await expect(phone.page.getByRole('heading', { level: 1, name: 'Settings' })).toBeVisible();
			const stamp = `Live ${Date.now() % 100000}`;
			await api(desktop, 'PUT', '/api/v1/preferences/profile', { displayName: stamp });
			await expect(phone.page.locator('.strong.one-line').first()).toHaveText(stamp, {
				timeout: 8_000
			});
			await expect(phone.page.locator('input[name="profile-name"]')).toHaveValue(stamp, {
				timeout: 8_000
			});

			// Appearance mode: the phone switches theme without a reload.
			const before = await phone.page.evaluate(() => document.documentElement.dataset.theme ?? '');
			const next = before === 'light' ? 'dark' : 'light';
			await api(desktop, 'PUT', '/api/v1/preferences/appearance', { mode: next });
			await expect
				.poll(() => phone.page.evaluate(() => document.documentElement.dataset.theme ?? ''), {
					timeout: 8_000
				})
				.toBe(next);
			await api(desktop, 'PUT', '/api/v1/preferences/appearance', { mode: 'system' });

			// Playlists: a playlist created on the desktop appears in the phone's
			// Library > Playlists list without a reload.
			const listStream = phone.page.waitForResponse((r) =>
				r.url().includes('/api/v1/devices/me/events')
			);
			await phone.page.goto('/library/playlists');
			await listStream;
			const name = `Live list ${Date.now() % 100000}`;
			await api(desktop, 'POST', '/api/v1/playlists', { name });
			await expect(phone.page.getByRole('main').getByText(name).first()).toBeVisible({
				timeout: 10_000
			});
			// Restore.
			await api(desktop, 'PUT', '/api/v1/preferences/profile', { displayName: '' }).catch(() => {});
		} finally {
			await desktop.ctx.close();
			await phone.ctx.close();
		}
	});

	test('the device that made the change does not re-read it', async ({ browser, baseURL }) => {
		test.setTimeout(90_000);
		const desktop = await openDevice(browser, baseURL, { userAgent: DESKTOP_UA });
		try {
			await desktop.page.goto('/library/playlists');
			let reads = 0;
			desktop.page.on('request', (r) => {
				if (r.method() === 'GET' && /\/api\/v1\/playlists(\?|$)/.test(r.url())) reads += 1;
			});
			// The page settles its own first reads; count only what follows.
			await desktop.page.waitForTimeout(2_500);
			reads = 0;
			const clientId = await desktop.page.evaluate(() => sessionStorage.getItem('music.clientId'));
			expect(clientId).toBeTruthy();
			const response = await desktop.ctx.request.post('/api/v1/playlists', {
				headers: {
					Origin: desktop.origin,
					'X-CSRF-Token': desktop.csrf,
					'X-Music-Client': clientId ?? ''
				},
				data: { name: `Own list ${Date.now() % 100000}` }
			});
			expect(response.ok()).toBe(true);
			await desktop.page.waitForTimeout(1_500);
			// Its own event names it as the origin, so no echo refetch of the list.
			expect(reads).toBe(0);
		} finally {
			await desktop.ctx.close();
		}
	});
});
