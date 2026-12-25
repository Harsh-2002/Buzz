import { expect, test, type APIRequestContext, type BrowserContext, type Page } from '@playwright/test';
import { isComposed } from './e2e-env.ts';
test.skip(isComposed, 'Requires the fixture Party room and playback APIs.');
interface RoomSnapshot {
	id: string;
	name: string;
	revision: number;
	host: boolean;
	entries: { id: string; track: { id: string; title: string } | null }[];
	playback: { entryId: string | null; playing: boolean; positionMs: number };
}
interface RoomSeed {
	room: RoomSnapshot;
	invite: string;
}
function uniqueDevice(label: string): string {
	return `party-audio-${label}-${Math.random().toString(36).slice(2, 10)}`;
}
async function signIn(context: APIRequestContext, origin: string, username: string): Promise<void> {
	const response = await context.post('/api/v1/auth/password', {
		headers: { Origin: origin },
		data: { username, password: 'fixture', deviceId: uniqueDevice(username) }
	});
	expect(response.ok()).toBe(true);
}
async function csrfToken(context: APIRequestContext): Promise<string> {
	const response = await context.get('/api/v1/auth/state');
	expect(response.ok()).toBe(true);
	const state = (await response.json()) as { csrfToken: string };
	return state.csrfToken;
}
function writeHeaders(origin: string, token: string): Record<string, string> {
	return { Origin: origin, 'X-CSRF-Token': token };
}
async function createRoom(context: APIRequestContext, origin: string): Promise<RoomSeed> {
	const created = await context.post('/api/v1/party/rooms', {
		headers: writeHeaders(origin, await csrfToken(context))
	});
	expect(created.status()).toBe(201);
	return (await created.json()) as RoomSeed;
}
async function addTrack(
	context: APIRequestContext,
	origin: string,
	token: string,
	roomId: string,
	revision: number,
	trackId: string
): Promise<RoomSnapshot> {
	const response = await context.post(`/api/v1/party/rooms/${roomId}/queue`, {
		headers: writeHeaders(origin, token),
		data: { trackId, revision }
	});
	expect(response.ok()).toBe(true);
	return (await response.json()) as RoomSnapshot;
}
async function writePlayback(
	context: APIRequestContext,
	origin: string,
	token: string,
	roomId: string,
	revision: number,
	entryId: string,
	playing: boolean,
	positionMs = 0,
	audioFormats?: string[]
): Promise<RoomSnapshot> {
	const response = await context.put(`/api/v1/party/rooms/${roomId}/playback`, {
		headers: writeHeaders(origin, token),
		data: { entryId, playing, positionMs, revision, audioFormats }
	});
	expect(response.ok()).toBe(true);
	return (await response.json()) as RoomSnapshot;
}
async function getRoom(context: APIRequestContext, roomId: string): Promise<RoomSnapshot> {
	const response = await context.get(`/api/v1/party/rooms/${roomId}`);
	expect(response.ok()).toBe(true);
	return (await response.json()) as RoomSnapshot;
}
async function waitForHome(page: Page): Promise<void> {
	await page.goto('/');
	await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
}
/** Move the leased party element into its final second so ended fires. */
async function runPartyTrackToEnd(page: Page): Promise<void> {
	await page.locator('audio').evaluate((element) => {
		const audio = element as HTMLAudioElement;
		if (!Number.isFinite(audio.duration) || audio.duration <= 0) {
			throw new Error('party audio metadata is unavailable');
		}
		audio.currentTime = Math.max(0, audio.duration - 0.4);
	});
}
async function audioState(page: Page): Promise<{
	src: string | null;
	paused: boolean;
	currentTime: number;
}> {
	return page.evaluate(() => {
		const audio = document.querySelector('audio');
		if (!audio) throw new Error('audio element missing');
		return {
			src: audio.getAttribute('src'),
			paused: audio.paused,
			currentTime: audio.currentTime
		};
	});
}
async function blockFormats(context: BrowserContext, pattern: RegExp): Promise<void> {
	await context.addInitScript((source: string) => {
		const blocked = new RegExp(source, 'i');
		const original = HTMLMediaElement.prototype.canPlayType;
		HTMLMediaElement.prototype.canPlayType = function (type: string) {
			if (blocked.test(type)) return '';
			return original.call(this, type);
		};
	}, pattern.source);
}
function partyTitle(page: Page) {
	return page.locator('.player .title');
}
async function openHub(page: Page, roomId: string): Promise<void> {
	await page.goto(`/party?room=${roomId}`);
	await expect(page.locator('.party-hub')).toBeVisible();
	await expect(page.locator('.hub-head .page-header__meta')).toContainText('You’re in');
	await expect(partyTitle(page)).not.toHaveText('Nothing playing');
}
async function listenFromBar(page: Page, roomId: string): Promise<void> {
	await page.locator('.player .play').click();
	await expect.poll(async () => (await audioState(page)).paused).toBe(false);
	expect((await audioState(page)).src).toContain(`/api/v1/party/rooms/${roomId}/`);
}
async function joinInvite(page: Page, roomId: string, invite: string): Promise<void> {
	await page.goto(`/party?room=${roomId}#${invite}`);
	await expect(page.getByRole('button', { name: 'Join this party', exact: true })).toBeVisible();
	await page.getByRole('button', { name: 'Join this party', exact: true }).click();
	// A room with a current song lands in the shared Now Playing view and
	// starts listening from the join gesture.
	await page.waitForURL('**/now-playing');
	await expect.poll(async () => (await audioState(page)).src ?? '').toContain(
		`/api/v1/party/rooms/${roomId}/`
	);
}
test('Opus rooms play directly for a capable member and convert for a forced-compat member', async ({
	browser,
	baseURL
}) => {
	const origin = new URL(baseURL!).origin;
	const host = await browser.newContext({ baseURL });
	const compat = await browser.newContext({ baseURL });
	await blockFormats(compat, /ogg|opus|webm|flac/);
	const hostPage = await host.newPage();
	const compatPage = await compat.newPage();
	const compatAudioRequests: string[] = [];
	const compatStreamRequests: string[] = [];
	const personalRequests: string[] = [];
	compatPage.on('request', (request) => {
		const url = new URL(request.url());
		if (url.pathname.endsWith('/audio')) compatAudioRequests.push(request.url());
		if (url.pathname.endsWith('/stream')) compatStreamRequests.push(request.url());
		if (url.pathname.startsWith('/api/v1/playback/') || url.pathname.startsWith('/api/v1/history/')) {
			personalRequests.push(url.pathname);
		}
	});
	try {
		await signIn(host.request, origin, 'demo-a');
		const seed = await createRoom(host.request, origin);
		const token = await csrfToken(host.request);
		let room = await addTrack(
			host.request,
			origin,
			token,
			seed.room.id,
			seed.room.revision,
			'trk-party-opus'
		);
		const entryId = room.entries[0].id;
		room = await writePlayback(
			host.request, origin, token, seed.room.id, room.revision, entryId, true, 0, ['opus-ogg']
		);
		await signIn(compat.request, origin, 'demo-b');
		await waitForHome(hostPage);
		await openHub(hostPage, seed.room.id);
		const directPlan = hostPage.waitForResponse(
			(response) => new URL(response.url()).pathname.endsWith('/audio')
		);
		const directStream = hostPage.waitForResponse(
			(response) => new URL(response.url()).pathname.endsWith('/stream')
		);
		await listenFromBar(hostPage, seed.room.id);
		const direct = (await (await directPlan).json()) as { mode: string };
		expect(direct.mode).toBe('direct');
		const directHeaders = (await directStream).headers();
		expect(directHeaders['x-party-playback-mode']).toBe('direct');
		expect(directHeaders['accept-ranges']).toBe('bytes');
		await expect.poll(async () => (await audioState(hostPage)).paused).toBe(false);
		await waitForHome(compatPage);
		const compatPlan = compatPage.waitForResponse(
			(response) => new URL(response.url()).pathname.endsWith('/audio')
		);
		const compatStream = compatPage.waitForResponse(
			(response) => new URL(response.url()).pathname.endsWith('/stream')
		);
		await joinInvite(compatPage, seed.room.id, seed.invite);
		const converted = (await (await compatPlan).json()) as { mode: string; basePositionMs: number };
		expect(converted.mode).toBe('progressive');
		const convertedHeaders = (await compatStream).headers();
		expect(convertedHeaders['x-party-playback-mode']).toBe('progressive');
		expect(convertedHeaders['accept-ranges']).toBe('none');
		await expect.poll(async () => (await audioState(compatPage)).paused).toBe(false);
		// A queue-only revision refreshes the room but never restarts audio.
		const beforeQueue = compatAudioRequests.length;
		room = await getRoom(host.request, seed.room.id);
		room = await addTrack(host.request, origin, token, seed.room.id, room.revision, 'trk-101');
		await compatPage.waitForTimeout(700);
		expect(compatAudioRequests.length).toBe(beforeQueue);
		// A host seek reprojects and reloads the progressive stream.
		room = await getRoom(host.request, seed.room.id);
		await writePlayback(
			host.request, origin, token, seed.room.id, room.revision, entryId, true, 30000, ['opus-ogg']
		);
		await expect
			.poll(() =>
				compatStreamRequests.some((url) => {
					const position = Number(new URL(url).searchParams.get('positionMs'));
					return Number.isFinite(position) && position >= 30000;
				})
			)
			.toBe(true);
		// A track this device cannot decode or convert gets the 415 copy only.
		room = await getRoom(host.request, seed.room.id);
		room = await addTrack(host.request, origin, token, seed.room.id, room.revision, 'trk-party-flac');
		const locked = room.entries.at(-1)!;
		room = await writePlayback(
			host.request, origin, token, seed.room.id, room.revision, locked.id, true, 0, ['flac']
		);
		await expect(compatPage.locator('.player .device-line')).toHaveText(
			'This song can’t play on this device.'
		);
		await expect.poll(async () => (await audioState(compatPage)).src).toBeNull();
		expect(personalRequests).toEqual([]);
	} finally {
		await host.close();
		await compat.close();
	}
});
test('joining listens in the shared player and follows host pause, seek, next, and previous', async ({
	browser,
	baseURL
}) => {
	const origin = new URL(baseURL!).origin;
	const host = await browser.newContext({ baseURL });
	const member = await browser.newContext({ baseURL, viewport: { width: 320, height: 568 } });
	const hostPage = await host.newPage();
	const memberPage = await member.newPage();
	const personalRequests: string[] = [];
	memberPage.on('request', (request) => {
		const path = new URL(request.url()).pathname;
		if (path.startsWith('/api/v1/playback/') || path.startsWith('/api/v1/history/')) {
			personalRequests.push(path);
		}
	});
	try {
		await signIn(host.request, origin, 'demo-a');
		const seed = await createRoom(host.request, origin);
		const token = await csrfToken(host.request);
		let snapshot = await addTrack(host.request, origin, token, seed.room.id, seed.room.revision, 'trk-101');
		snapshot = await addTrack(host.request, origin, token, seed.room.id, snapshot.revision, 'trk-102');
		await writePlayback(host.request, origin, token, seed.room.id, snapshot.revision, snapshot.entries[0].id, true);
		await signIn(member.request, origin, 'demo-b');
		await waitForHome(hostPage);
		await openHub(hostPage, seed.room.id);
		await listenFromBar(hostPage, seed.room.id);
		await waitForHome(memberPage);
		await joinInvite(memberPage, seed.room.id, seed.invite);
		await expect(memberPage.locator('.title-frame h2')).toHaveText('Glass Meridian');
		expect(await memberPage.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(320);
		await expect.poll(async () => (await audioState(memberPage)).paused).toBe(false);
		await expect.poll(async () => (await audioState(memberPage)).currentTime).toBeGreaterThan(0);
		const partySource = (await audioState(memberPage)).src;
		expect(partySource).toContain(`/api/v1/party/rooms/${seed.room.id}/entries/`);
		// Host pauses and resumes the shared room from the real player bar.
		await hostPage.locator('.player .play').click();
		await expect.poll(async () => (await audioState(memberPage)).paused).toBe(true);
		await expect.poll(async () => (await getRoom(host.request, seed.room.id)).playback.playing).toBe(false);
		await hostPage.locator('.player .play').click();
		await expect.poll(async () => (await audioState(memberPage)).paused).toBe(false);
		// Host seeks from the real seek slider.
		const seek = hostPage.locator('.player input[aria-label="Seek"]');
		await seek.evaluate((element) => {
			const input = element as HTMLInputElement;
			input.value = '30000';
			input.dispatchEvent(new Event('input', { bubbles: true }));
		});
		await expect.poll(async () => (await audioState(memberPage)).currentTime).toBeGreaterThan(28);
		// Next and previous travel through the shared anchor.
		const playerBar = hostPage.getByRole('region', { name: 'Player', exact: true });
		await playerBar.getByRole('button', { name: 'Next', exact: true }).click();
		await expect(memberPage.locator('.title-frame h2')).toHaveText('Paper Orbit');
		await expect.poll(async () => (await audioState(memberPage)).src).not.toBe(partySource);
		await expect.poll(async () => (await audioState(memberPage)).paused).toBe(false);
		await playerBar.getByRole('button', { name: 'Previous', exact: true }).click();
		await expect(memberPage.locator('.title-frame h2')).toHaveText('Glass Meridian');
		await expect.poll(async () => (await audioState(memberPage)).paused).toBe(false);
		await expect.poll(async () => (await audioState(memberPage)).currentTime).toBeLessThan(10);
		// Room playback never creates personal reports, stops, or history.
		expect(personalRequests).toEqual([]);
	} finally {
		await host.close();
		await member.close();
	}
});
test('the host’s ending song advances the shared anchor once', async ({ browser, baseURL }) => {
	const origin = new URL(baseURL!).origin;
	const host = await browser.newContext({ baseURL });
	const member = await browser.newContext({ baseURL });
	const hostPage = await host.newPage();
	const memberPage = await member.newPage();
	try {
		await signIn(host.request, origin, 'demo-a');
		const seed = await createRoom(host.request, origin);
		const token = await csrfToken(host.request);
		let snapshot = await addTrack(host.request, origin, token, seed.room.id, seed.room.revision, 'trk-101');
		snapshot = await addTrack(host.request, origin, token, seed.room.id, snapshot.revision, 'trk-102');
		await writePlayback(host.request, origin, token, seed.room.id, snapshot.revision, snapshot.entries[0].id, true);
		await signIn(member.request, origin, 'demo-b');
		await waitForHome(hostPage);
		await openHub(hostPage, seed.room.id);
		await listenFromBar(hostPage, seed.room.id);
		await expect.poll(async () => (await audioState(hostPage)).currentTime).toBeGreaterThan(0);
		await waitForHome(memberPage);
		await joinInvite(memberPage, seed.room.id, seed.invite);
		await expect(memberPage.locator('.title-frame h2')).toHaveText('Glass Meridian');
		await runPartyTrackToEnd(hostPage);
		await expect(partyTitle(memberPage)).toHaveText('Paper Orbit', { timeout: 20_000 });
		await expect(partyTitle(hostPage)).toHaveText('Paper Orbit');
	} finally {
		await host.close();
		await member.close();
	}
});
test('the host’s end report survives a transient failure and advances once', async ({
	browser,
	baseURL
}) => {
	const origin = new URL(baseURL!).origin;
	const host = await browser.newContext({ baseURL });
	const member = await browser.newContext({ baseURL });
	const hostPage = await host.newPage();
	const memberPage = await member.newPage();
	let writes = 0;
	try {
		await signIn(host.request, origin, 'demo-a');
		const seed = await createRoom(host.request, origin);
		const token = await csrfToken(host.request);
		let snapshot = await addTrack(host.request, origin, token, seed.room.id, seed.room.revision, 'trk-101');
		snapshot = await addTrack(host.request, origin, token, seed.room.id, snapshot.revision, 'trk-102');
		await writePlayback(host.request, origin, token, seed.room.id, snapshot.revision, snapshot.entries[0].id, true);
		await signIn(member.request, origin, 'demo-b');
		await waitForHome(hostPage);
		await openHub(hostPage, seed.room.id);
		await listenFromBar(hostPage, seed.room.id);
		await waitForHome(memberPage);
		await joinInvite(memberPage, seed.room.id, seed.invite);
		await expect(memberPage.locator('.title-frame h2')).toHaveText('Glass Meridian');
		let failNext = true;
		await hostPage.route('**/api/v1/party/rooms/*/playback', async (route) => {
			if (route.request().method() !== 'PUT') {
				await route.continue();
				return;
			}
			writes += 1;
			if (failNext) {
				failNext = false;
				await route.fulfill({
					status: 503,
					contentType: 'application/json',
					body: JSON.stringify({ error: { code: 'unavailable', message: 'Try again.' } })
				});
				return;
			}
			await route.continue();
		});
		await runPartyTrackToEnd(hostPage);
		await expect(partyTitle(memberPage)).toHaveText('Paper Orbit', { timeout: 20_000 });
		await expect(partyTitle(hostPage)).toHaveText('Paper Orbit');
		await hostPage.waitForTimeout(1_500);
		expect(writes).toBe(2);
		await expect(partyTitle(memberPage)).toHaveText('Paper Orbit');
	} finally {
		await host.close();
		await member.close();
	}
});
test('the host’s end report refreshes after a conflict and never advances twice', async ({
	browser,
	baseURL
}) => {
	const origin = new URL(baseURL!).origin;
	const host = await browser.newContext({ baseURL });
	const member = await browser.newContext({ baseURL });
	const hostPage = await host.newPage();
	const memberPage = await member.newPage();
	let writes = 0;
	try {
		await signIn(host.request, origin, 'demo-a');
		const seed = await createRoom(host.request, origin);
		const token = await csrfToken(host.request);
		let snapshot = await addTrack(host.request, origin, token, seed.room.id, seed.room.revision, 'trk-101');
		snapshot = await addTrack(host.request, origin, token, seed.room.id, snapshot.revision, 'trk-102');
		await writePlayback(host.request, origin, token, seed.room.id, snapshot.revision, snapshot.entries[0].id, true);
		await signIn(member.request, origin, 'demo-b');
		await waitForHome(hostPage);
		await openHub(hostPage, seed.room.id);
		await listenFromBar(hostPage, seed.room.id);
		await waitForHome(memberPage);
		await joinInvite(memberPage, seed.room.id, seed.invite);
		await expect(memberPage.locator('.title-frame h2')).toHaveText('Glass Meridian');
		let failNext = true;
		await hostPage.route('**/api/v1/party/rooms/*/playback', async (route) => {
			if (route.request().method() !== 'PUT') {
				await route.continue();
				return;
			}
			writes += 1;
			if (failNext) {
				failNext = false;
				await route.fulfill({
					status: 409,
					contentType: 'application/json',
					body: JSON.stringify({ error: { code: 'conflict', message: 'The party changed.' } })
				});
				return;
			}
			await route.continue();
		});
		await runPartyTrackToEnd(hostPage);
		await expect(partyTitle(memberPage)).toHaveText('Paper Orbit', { timeout: 20_000 });
		await expect(partyTitle(hostPage)).toHaveText('Paper Orbit');
		await hostPage.waitForTimeout(1_500);
		expect(writes).toBe(2);
	} finally {
		await host.close();
		await member.close();
	}
});
test('a busy host still advances when the write finishes, not while it is held', async ({
	browser,
	baseURL
}) => {
	const origin = new URL(baseURL!).origin;
	const host = await browser.newContext({ baseURL });
	const member = await browser.newContext({ baseURL });
	const hostPage = await host.newPage();
	const memberPage = await member.newPage();
	let releaseRename: (() => void) | null = null;
	let holdRename = true;
	try {
		await signIn(host.request, origin, 'demo-a');
		const seed = await createRoom(host.request, origin);
		const token = await csrfToken(host.request);
		let snapshot = await addTrack(host.request, origin, token, seed.room.id, seed.room.revision, 'trk-101');
		snapshot = await addTrack(host.request, origin, token, seed.room.id, snapshot.revision, 'trk-102');
		await writePlayback(host.request, origin, token, seed.room.id, snapshot.revision, snapshot.entries[0].id, true);
		await signIn(member.request, origin, 'demo-b');
		await waitForHome(hostPage);
		await openHub(hostPage, seed.room.id);
		await listenFromBar(hostPage, seed.room.id);
		await waitForHome(memberPage);
		await joinInvite(memberPage, seed.room.id, seed.invite);
		await expect(memberPage.locator('.title-frame h2')).toHaveText('Glass Meridian');
		await hostPage.route('**/api/v1/party/rooms/*/settings', async (route) => {
			if (!holdRename || route.request().method() !== 'PUT') {
				await route.continue();
				return;
			}
			holdRename = false;
			await new Promise<void>((resolve) => {
				releaseRename = resolve;
			});
			await route.continue();
		});
		await hostPage.getByRole('button', { name: 'Rename', exact: true }).click();
		await expect(hostPage.getByLabel('Party name')).toBeFocused();
		await hostPage.getByLabel('Party name').fill('Sunday session');
		await hostPage.getByRole('button', { name: 'Save name', exact: true }).click();
		await expect.poll(() => releaseRename !== null).toBe(true);
		await runPartyTrackToEnd(hostPage);
		await hostPage.waitForTimeout(1_200);
		await expect(memberPage.locator('.title-frame h2')).toHaveText('Glass Meridian');
		await expect(partyTitle(hostPage)).toHaveText('Glass Meridian');
		releaseRename!();
		await expect(partyTitle(memberPage)).toHaveText('Paper Orbit', { timeout: 20_000 });
		await expect(partyTitle(hostPage)).toHaveText('Paper Orbit');
	} finally {
		await host.close();
		await member.close();
	}
});
test('a pending end survives offline and online before it advances once', async ({
	browser,
	baseURL
}) => {
	const origin = new URL(baseURL!).origin;
	const host = await browser.newContext({ baseURL });
	const member = await browser.newContext({ baseURL });
	const hostPage = await host.newPage();
	const memberPage = await member.newPage();
	try {
		await signIn(host.request, origin, 'demo-a');
		const seed = await createRoom(host.request, origin);
		const token = await csrfToken(host.request);
		let snapshot = await addTrack(host.request, origin, token, seed.room.id, seed.room.revision, 'trk-101');
		snapshot = await addTrack(host.request, origin, token, seed.room.id, snapshot.revision, 'trk-102');
		await writePlayback(host.request, origin, token, seed.room.id, snapshot.revision, snapshot.entries[0].id, true);
		await signIn(member.request, origin, 'demo-b');
		await waitForHome(hostPage);
		await openHub(hostPage, seed.room.id);
		await listenFromBar(hostPage, seed.room.id);
		await waitForHome(memberPage);
		await joinInvite(memberPage, seed.room.id, seed.invite);
		await expect(memberPage.locator('.title-frame h2')).toHaveText('Glass Meridian');
		let failNext = true;
		let attempts = 0;
		await hostPage.route('**/api/v1/party/rooms/*/playback', async (route) => {
			if (route.request().method() !== 'PUT') {
				await route.continue();
				return;
			}
			attempts += 1;
			if (failNext) {
				failNext = false;
				await route.abort('failed');
				return;
			}
			await route.continue();
		});
		await runPartyTrackToEnd(hostPage);
		await expect.poll(() => attempts).toBe(1);
		await host.setOffline(true);
		await expect(hostPage.locator('.hub-head .page-header__meta')).toContainText('Offline');
		await hostPage.waitForTimeout(1_200);
		await expect(partyTitle(memberPage)).toHaveText('Glass Meridian');
		await host.setOffline(false);
		await expect(partyTitle(memberPage)).toHaveText('Paper Orbit', { timeout: 20_000 });
		await expect(partyTitle(hostPage)).toHaveText('Paper Orbit');
	} finally {
		await host.close();
		await member.close();
	}
});
test('the room advances on the server even when nobody is listening', async ({
	browser,
	baseURL
}) => {
	const origin = new URL(baseURL!).origin;
	const host = await browser.newContext({ baseURL });
	const member = await browser.newContext({ baseURL });
	const hostPage = await host.newPage();
	const memberPage = await member.newPage();
	try {
		await signIn(host.request, origin, 'demo-a');
		const seed = await createRoom(host.request, origin);
		const token = await csrfToken(host.request);
		const first = await addTrack(host.request, origin, token, seed.room.id, seed.room.revision, 'trk-101');
		const room = await addTrack(host.request, origin, token, seed.room.id, first.revision, 'trk-102');
		const entry = room.entries[0];
		const nextEntry = room.entries[1];
		// Ten seconds from the end of the first song: enough to open the
		// hub and see it still on Glass Meridian, then watch it move on.
		await writePlayback(host.request, origin, token, seed.room.id, room.revision, entry.id, true, 204_000);
		await signIn(member.request, origin, 'demo-b');
		await waitForHome(hostPage);
		await openHub(hostPage, seed.room.id);
		await expect(partyTitle(hostPage)).toHaveText('Glass Meridian');
		// The host is not listening on this device: the server moves the
		// room on by itself.
		expect((await audioState(hostPage)).src).toBeNull();
		await expect(partyTitle(hostPage)).toHaveText('Paper Orbit', { timeout: 20_000 });
		expect((await audioState(hostPage)).src).toBeNull();
		await waitForHome(memberPage);
		await joinInvite(memberPage, seed.room.id, seed.invite);
		await expect(memberPage.locator('.title-frame h2')).toHaveText('Paper Orbit');
		await expect.poll(async () => (await audioState(memberPage)).src ?? '').toContain(
			`/entries/${nextEntry.id}/stream`
		);
		await expect.poll(async () => (await audioState(memberPage)).paused).toBe(false);
	} finally {
		await host.close();
		await member.close();
	}
});
test('personal playback stops when entering a party and resumes its own queue after leaving', async ({
	page,
	baseURL
}) => {
	const origin = new URL(baseURL!).origin;
	await signIn(page.request, origin, 'demo-a');
	const seed = await createRoom(page.request, origin);
	const token = await csrfToken(page.request);
	const queued = await addTrack(
		page.request,
		origin,
		token,
		seed.room.id,
		seed.room.revision,
		'trk-101'
	);
	await writePlayback(
		page.request,
		origin,
		token,
		seed.room.id,
		queued.revision,
		queued.entries[0].id,
		true
	);
	await waitForHome(page);
	await page.goto('/album/alb-3');
	await page.locator('.album-hero .button--primary', { hasText: 'Play' }).click();
	await expect.poll(async () => (await audioState(page)).paused).toBe(false);
	await expect(page.locator('.player .title')).toHaveText('Lantern Hours');
	// Enter the party without a reload: public player surfaces the room and
	// the hidden personal stream stops.
	await page.evaluate((href) => {
		const link = document.createElement('a');
		link.id = 'party-test-link';
		link.href = href;
		document.body.append(link);
	}, `/party?room=${seed.room.id}`);
	await page.evaluate(() => {
		const link = document.getElementById('party-test-link');
		if (!(link instanceof HTMLAnchorElement)) throw new Error('party link missing');
		link.click();
	});
	await expect(page.locator('.party-hub')).toBeVisible();
	await expect(page.locator('.player .title')).toHaveText('Glass Meridian');
	await expect.poll(async () => (await audioState(page)).paused).toBe(true);
	expect((await audioState(page)).src ?? '').not.toContain('/api/v1/party/');
	await listenFromBar(page, seed.room.id);
	expect((await audioState(page)).src).toContain('/api/v1/party/rooms/');
	const leasedSource = (await audioState(page)).src;
	// The room session outlives the route: audio and the shell chip follow the
	// listener home.
	await page.getByRole('navigation', { name: 'Main' }).getByRole('link', { name: 'Home', exact: true }).click();
	await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
	await expect(page.locator('.player .title')).toHaveText('Glass Meridian');
	await expect.poll(async () => (await audioState(page)).paused).toBe(false);
	expect((await audioState(page)).src).toBe(leasedSource);
	const chip = page.getByRole('link', { name: /^In a party/ });
	await expect(chip).toBeVisible();
	await expect(chip).toContainText(seed.room.name);
	await chip.click();
	await expect(page.locator('.party-hub')).toBeVisible();
	await expect.poll(async () => (await audioState(page)).paused).toBe(false);
	// Ending the room releases the party lease and adopts the shared queue
	// into the host's own player, still playing where the party was.
	await page.getByRole('button', { name: 'End party', exact: true }).click();
	await page.getByRole('button', { name: 'End party for everyone', exact: true }).click();
	await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
	await expect(chip).toHaveCount(0);
	await expect.poll(async () => (await audioState(page)).src ?? '').not.toContain('/api/v1/party/');
	await expect.poll(async () => (await audioState(page)).paused).toBe(false);
	await expect(page.locator('.player .title')).toHaveText('Glass Meridian');
});
