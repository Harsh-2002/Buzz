import {
	expect,
	test,
	type Browser,
	type BrowserContext,
	type Page
} from '@playwright/test';
import { e2ePassword, e2eUsername } from './e2e-env.ts';

/**
 * Devices handoff timing + state-heal specs. Runs against BOTH the fixture
 * server and the composed Go binary (the base URL decides); upstream latency
 * is simulated with route delays on the transfer target page:
 * /playback/start (negotiation) +1500 ms, first stream bytes +4000 ms.
 * Timeline points come from performance marks the app emits
 * (`music-handoff:*`), read here from the recorder array the test installs
 * via addInitScript (`window.__musicHandoff`), falling back to raw
 * performance entries.
 */

const DESKTOP_UA =
	'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36';
const IPHONE_UA =
	'Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Mobile/15E148 Safari/604.1';

const RECORDER_INIT = `window.__musicHandoff = [];`;

interface DeviceSession {
	ctx: BrowserContext;
	page: Page;
	origin: string;
	csrf: string;
}

interface HandoffMarkRow {
	event: string;
	atMs: number;
}

async function openDevice(
	browser: Browser,
	baseURL: string | undefined,
	opts: {
		viewport?: { width: number; height: number };
		userAgent?: string;
		mobile?: boolean;
	}
): Promise<DeviceSession> {
	if (!baseURL) throw new Error('Base URL is required.');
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
			username: e2eUsername,
			password: e2ePassword,
			deviceId: `handoff-spec-${Math.random().toString(36).slice(2, 10)}`
		}
	});
	expect(login.ok(), 'sign in').toBe(true);
	const state = (await (await ctx.request.get('/api/v1/auth/state')).json()) as {
		csrfToken: string;
	};
	await ctx.addInitScript(RECORDER_INIT);
	const page = await ctx.newPage();
	await page.goto('/');
	await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
	return { ctx, page, origin, csrf: state.csrfToken };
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
			timeout: 15_000
		})
		.toBe(true);
}

interface SnapshotLike {
	revision: number;
	epoch: number;
	devices: Array<{ id: string; thisDevice: boolean; online: boolean }>;
	playback: { playing: boolean; entryId: string | null; positionMs: number } | null;
	activeDeviceId: string;
}

async function snapshotOf(session: DeviceSession): Promise<SnapshotLike> {
	const clientId = await session.page
		.evaluate(() => sessionStorage.getItem('music.clientId') ?? '')
		.catch(() => '');
	const path = clientId ? `/api/v1/devices?clientId=${encodeURIComponent(clientId)}` : '/api/v1/devices';
	const response = await session.ctx.request.get(path);
	expect(response.ok()).toBe(true);
	return (await response.json()) as SnapshotLike;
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

async function marksOf(page: Page): Promise<HandoffMarkRow[]> {
	return page.evaluate(() => {
		const w = window as unknown as { __musicHandoff?: Array<{ event: string; atMs: number }> };
		if (Array.isArray(w.__musicHandoff)) return w.__musicHandoff;
		return performance
			.getEntriesByType('mark')
			.filter((e) => e.name.startsWith('music-handoff:'))
			.map((e) => ({ event: e.name.slice('music-handoff:'.length), atMs: performance.timeOrigin + e.startTime }));
	});
}

function firstAt(marks: HandoffMarkRow[], event: string, fromAtMs = 0): number | null {
	const row = marks.find((m) => m.event === event && m.atMs >= fromAtMs);
	return row ? row.atMs : null;
}

/** Delay negotiation and first stream bytes on one page's requests. */
async function simulateSlowUpstream(page: Page): Promise<{ counts: { negotiate: number; stream: number } }> {
	const counts = { negotiate: 0, stream: 0 };
	await page.route('**/api/v1/playback/start', async (route) => {
		counts.negotiate += 1;
		await new Promise((r) => setTimeout(r, 1_500));
		await route.continue().catch(() => {});
	});
	await page.route(/\/api\/v1\/tracks\/[^/]+\/stream/, async (route) => {
		counts.stream += 1;
		await new Promise((r) => setTimeout(r, 4_000));
		await route.continue().catch(() => {});
	});
	return { counts };
}


async function openPickerRow(page: Page, deviceId: string): Promise<void> {
	await page.locator('.player .mini-devices .devices-button').click();
	await expect(page.locator('.device-dialog')).toBeVisible();
	await page.locator(`.device-row[data-device-id="${deviceId}"]`).click();
}

async function waitMark(page: Page, event: string, fromAtMs: number, timeout = 30_000): Promise<number> {
	let at: number | null = null;
	await expect
		.poll(
			async () => {
				const marks = await marksOf(page).catch(() => []);
				at = lastAt(marks, event, fromAtMs);
				return at !== null;
			},
			{ timeout }
		)
		.toBe(true);
	return at!;
}

function lastAt(marks: HandoffMarkRow[], event: string, fromAtMs = 0): number | null {
	let found: number | null = null;
	for (const m of marks) if (m.event === event && m.atMs >= fromAtMs) found = m.atMs;
	return found;
}

function delta(a: number | null, b: number | null): number {
	if (a === null || b === null) return Number.NaN;
	return a - b;
}

test.describe('Devices handoff timing (simulated slow upstream)', () => {
	test('playing transfer: tap to audible within negotiation+first byte+400ms, prompt fence', async ({
		browser,
		baseURL
	}) => {
		test.setTimeout(240_000);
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
				.toBeGreaterThanOrEqual(2);

			const slow = await simulateSlowUpstream(phone.page);
			const tapAt = Date.now();
			await openPickerRow(phone.page, phoneId);

			const playingAt = await waitMark(phone.page, 'audio.playing', tapAt - 5_000);
			await expect
				.poll(() => audioState(desktop.page).then((a) => a.paused), { timeout: 15_000 })
				.toBe(true);
			const phoneMarks = await marksOf(phone.page);
			const desktopMarks = await marksOf(desktop.page);
			const tap = firstAt(phoneMarks, 'transfer.tap', tapAt - 5_000);
			const negotiate = lastAt(phoneMarks, 'playback.negotiate', tapAt - 5_000);
			const negotiated = lastAt(phoneMarks, 'playback.negotiated', tapAt - 5_000);
			const playCall = lastAt(phoneMarks, 'playback.play', tapAt - 5_000);
			const canplay = lastAt(phoneMarks, 'audio.canplay', tapAt - 5_000);
			const fence = lastAt(desktopMarks, 'transfer.fence', tapAt - 5_000);
			const proofSent = lastAt(phoneMarks, 'transfer.proof-sent', tapAt - 5_000);
			const timeline = {
				tapToPlayingMs: delta(playingAt, tap),
				negotiateMs: delta(negotiated, negotiate),
				streamMs: delta(canplay, playCall),
				overheadMs:
					delta(playingAt, tap) - delta(negotiated, negotiate) - delta(canplay, playCall),
				proofToFenceMs: delta(fence, proofSent),
				playingToFenceMs: delta(fence, playingAt),
				slowCounts: slow.counts
			};
			console.log('HANDOFF_TIMELINE ' + JSON.stringify(timeline, null, 1));
			// Budget: tap -> audible = negotiation + first byte + <=400ms of
			// our own overhead (no serial snapshot/stop/track extras), and
			// the old device fences within 300ms of the proof.
			expect(timeline.overheadMs, 'handoff overhead over simulated upstream').toBeLessThanOrEqual(400);
			expect(timeline.negotiateMs).toBeGreaterThanOrEqual(1_400);
			expect(timeline.streamMs).toBeGreaterThanOrEqual(3_800);
			expect(timeline.proofToFenceMs, 'proof to fence').toBeLessThanOrEqual(300);
			expect(timeline.playingToFenceMs, 'audible to fence').toBeLessThanOrEqual(300);
			const both = await Promise.all([audioState(desktop.page), audioState(phone.page)]);
			expect(both.filter((a) => !a.paused)).toHaveLength(1);
		} finally {
			await desktop.ctx.close();
			await phone.ctx.close();
		}
	});

	test('paused transfer: pre-warmed first Play is immediate for a direct plan', async ({
		browser,
		baseURL
	}) => {
		test.setTimeout(240_000);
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
				.toBeGreaterThanOrEqual(3);
			await desktop.page.getByRole('button', { name: 'Pause', exact: true }).first().click();
			await expect.poll(() => audioState(desktop.page).then((a) => a.paused)).toBe(true);
			const pausedAtSec = (await audioState(desktop.page)).currentTime;
			await expect
				.poll(async () => (await snapshotOf(phone)).playback?.playing, { timeout: 15_000 })
				.toBe(false);

			const slow = await simulateSlowUpstream(phone.page);
			const tapAt = Date.now();
			await openPickerRow(phone.page, phoneId);
			await expect
				.poll(async () => (await snapshotOf(phone)).activeDeviceId, { timeout: 20_000 })
				.toBe(phoneId);
			await expect.poll(() => audioState(phone.page).then((a) => a.paused)).toBe(true);
			// The paused load pre-negotiates in the background (direct plan:
			// attached paused, buffered to canplay). Wait until ready.
			try {
				await waitMark(phone.page, 'prewarm.ready', tapAt - 5_000, 25_000);
			} catch (error) {
				console.log(
					'PREWARM_MARKS ' +
						JSON.stringify(await marksOf(phone.page).catch(() => []), null, 1)
				);
				throw error;
			}

			const pressAt = Date.now();
			await phone.page.getByRole('button', { name: 'Play', exact: true }).first().click();
			const playingAt = await waitMark(phone.page, 'audio.playing', pressAt - 5_000);
			const pressMark = lastAt(await marksOf(phone.page), 'resume.press', pressAt - 5_000);
			const phoneMarks = await marksOf(phone.page);
			const timeline = {
				pressToPlayingMs: delta(playingAt, pressMark),
				prewarmNegotiations: slow.counts.negotiate,
				streamRequests: slow.counts.stream,
				negotiateMarksAfterPress: phoneMarks.filter(
					(m) => m.event === 'playback.negotiate' && m.atMs >= pressAt - 5_000
				).length
			};
			console.log('PAUSED_TIMELINE ' + JSON.stringify(timeline, null, 1));
			// Direct plan pre-warmed: Play is audible within 400ms and pays
			// no second negotiation.
			expect(timeline.pressToPlayingMs, 'pre-warmed press to audible').toBeLessThanOrEqual(400);
			expect(timeline.negotiateMarksAfterPress).toBe(0);
			const startedAt = (await audioState(phone.page)).currentTime;
			expect(Math.abs(startedAt - pausedAtSec)).toBeLessThanOrEqual(2.5);
		} finally {
			await desktop.ctx.close();
			await phone.ctx.close();
		}
	});

	test('lead compensation: a learned transfer lands in step with the source', async ({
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
			await simulateSlowUpstream(phone.page);
			await simulateSlowUpstream(desktop.page);

			// 1) Delayed transfer to the phone: it learns its lead (~5.5s).
			let tapAt = Date.now();
			await openPickerRow(phone.page, phoneId);
			await waitMark(phone.page, 'audio.playing', tapAt - 5_000);
			await expect
				.poll(() => audioState(desktop.page).then((a) => a.paused), { timeout: 15_000 })
				.toBe(true);

			// 2) Delayed transfer back to the desktop: it learns its lead.
			tapAt = Date.now();
			await openPickerRow(phone.page, desktopId);
			await waitMark(desktop.page, 'audio.playing', tapAt - 5_000);
			await expect
				.poll(() => audioState(phone.page).then((a) => a.paused), { timeout: 15_000 })
				.toBe(true);

			// 3) Delayed transfer to the phone again, now lead-compensated:
			// at the audible instant the two positions agree within 1.5s
			// (the source freezes at the fence, a few ms after the proof).
			tapAt = Date.now();
			await openPickerRow(phone.page, phoneId);
			await waitMark(phone.page, 'audio.playing', tapAt - 5_000);
			await expect
				.poll(() => audioState(desktop.page).then((a) => a.paused), { timeout: 15_000 })
				.toBe(true);
			const [desktopPos, phonePos] = await Promise.all([
				audioState(desktop.page),
				audioState(phone.page)
			]);
			const errorMs = Math.abs(phonePos.currentTime - desktopPos.currentTime) * 1000;
			console.log(
				'LEAD_TIMELINE ' +
					JSON.stringify({ desktopPos: desktopPos.currentTime, phonePos: phonePos.currentTime, errorMs })
			);
			expect(errorMs, 'position at audibility vs source').toBeLessThanOrEqual(1_500);
			expect(phonePos.paused).toBe(false);
		} finally {
			await desktop.ctx.close();
			await phone.ctx.close();
		}
	});

	test('a lost pause report heals by retry, exactly once, with no storm', async ({
		browser,
		baseURL
	}) => {
		test.setTimeout(240_000);
		const desktop = await openDevice(browser, baseURL, { userAgent: DESKTOP_UA });
		const phone = await openDevice(browser, baseURL, {
			userAgent: IPHONE_UA,
			viewport: { width: 390, height: 844 },
			mobile: true
		});
		try {
			await playAlbum(desktop.page, 'alb-1', 'Glass Meridian');
			await waitDevicesOnline(phone, 2);
			let abortNext = false;
			let statePosts = 0;
			await desktop.page.route('**/api/v1/devices/me/state', async (route) => {
				if (route.request().method() !== 'POST') return route.continue().catch(() => {});
				statePosts += 1;
				if (abortNext) {
					abortNext = false;
					return route.abort('connectionreset').catch(() => {});
				}
				return route.continue().catch(() => {});
			});

			// Pause locally; the first state report is destroyed in flight.
			abortNext = true;
			const before = statePosts;
			await desktop.page.getByRole('button', { name: 'Pause', exact: true }).first().click();
			await expect.poll(() => audioState(desktop.page).then((a) => a.paused)).toBe(true);
			await expect
				.poll(async () => (await snapshotOf(phone)).playback?.playing, { timeout: 20_000 })
				.toBe(false);
			const healPosts = statePosts - before;
			// One aborted attempt + its retry (the pause persist is one
			// report; allow at most one extra for a racing drift/reconcile).
			expect(healPosts).toBeLessThanOrEqual(3);
			const settledAt = statePosts;
			await desktop.page.waitForTimeout(6_000);
			expect(
				statePosts - settledAt,
				'no report storm after the heal'
			).toBeLessThanOrEqual(1);

			// Same in the other direction: a lost play report heals to playing.
			abortNext = true;
			await desktop.page.getByRole('button', { name: 'Play', exact: true }).first().click();
			await expect
				.poll(() => audioState(desktop.page).then((a) => !a.paused), { timeout: 20_000 })
				.toBe(true);
			await expect
				.poll(async () => (await snapshotOf(phone)).playback?.playing, { timeout: 20_000 })
				.toBe(true);
		} finally {
			await desktop.ctx.close();
			await phone.ctx.close();
		}
	});

	test('a lost report outliving its retries heals by reconciliation', async ({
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
			await playAlbum(desktop.page, 'alb-1', 'Glass Meridian');
			await waitDevicesOnline(phone, 2);
			let allow = false;
			let postsAfterAllow = 0;
			await desktop.page.route('**/api/v1/devices/me/state', async (route) => {
				if (route.request().method() !== 'POST') return route.continue().catch(() => {});
				if (!allow) return route.abort('connectionreset').catch(() => {});
				postsAfterAllow += 1;
				return route.continue().catch(() => {});
			});
			await desktop.page.getByRole('button', { name: 'Pause', exact: true }).first().click();
			await expect.poll(() => audioState(desktop.page).then((a) => a.paused)).toBe(true);
			// Outlive the bounded retry backoff (0.5+1.5+4+10s after the first
			// attempt at ~0.4s): the server record is still stale-playing.
			await desktop.page.waitForTimeout(19_000);
			expect((await snapshotOf(phone)).playback?.playing).toBe(true);
			// Let reports through: reconciliation (heartbeat/drift/timer)
			// sends one full report and the server converges to paused.
			allow = true;
			await expect
				.poll(async () => (await snapshotOf(phone)).playback?.playing, { timeout: 35_000 })
				.toBe(false);
			const healedPosts = postsAfterAllow;
			await desktop.page.waitForTimeout(6_000);
			expect(postsAfterAllow - healedPosts, 'no storm after reconcile heal').toBeLessThanOrEqual(1);
			expect(postsAfterAllow).toBeLessThanOrEqual(4);
		} finally {
			await desktop.ctx.close();
			await phone.ctx.close();
		}
	});
});
