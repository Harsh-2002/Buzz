import {
	expect,
	test,
	type Browser,
	type BrowserContext,
	type Page
} from '@playwright/test';
import { isComposed } from './e2e-env.ts';

test.skip(isComposed, 'Requires the fixture Party rooms; party-guest-composed.spec.ts covers the Go API.');

// Guest phone listening: it defaults on when the guest link is created.
// Joining starts playback on the guest device at once (aligned to the party
// anchor); one tap is needed only if the browser blocks autoplay. Turning
// it off, kicking the guest, or making the room private stops it.

interface Host {
	ctx: BrowserContext;
	page: Page;
	origin: string;
	csrf: string;
	rooms: string[];
}

let sequence = 0;

async function openHost(browser: Browser, baseURL: string | undefined): Promise<Host> {
	if (!baseURL) throw new Error('Fixture base URL is required.');
	const origin = new URL(baseURL).origin;
	const ctx = await browser.newContext({ baseURL, viewport: { width: 1280, height: 900 } });
	await ctx.addInitScript(() => {
		Object.defineProperty(navigator, 'share', { configurable: true, value: undefined });
	});
	await ctx.grantPermissions(['clipboard-read', 'clipboard-write'], { origin });
	sequence += 1;
	const login = await ctx.request.post('/api/v1/auth/password', {
		headers: { Origin: origin },
		data: {
			username: 'demo-a',
			password: 'fixture',
			deviceId: `party-guest-audio-${sequence}-${Date.now().toString(36)}`
		}
	});
	expect(login.ok(), 'sign in').toBe(true);
	const state = (await (await ctx.request.get('/api/v1/auth/state')).json()) as { csrfToken: string };
	return { ctx, page: await ctx.newPage(), origin, csrf: state.csrfToken, rooms: [] };
}

function writeHeaders(host: Host): Record<string, string> {
	return { Origin: host.origin, 'X-CSRF-Token': host.csrf };
}

async function hostRoom(host: Host, roomId: string) {
	const response = await host.ctx.request.get(`/api/v1/party/rooms/${roomId}`);
	expect(response.ok()).toBe(true);
	return response.json();
}

async function setGuestAudio(host: Host, roomId: string, value: boolean) {
	const current = await hostRoom(host, roomId);
	const response = await host.ctx.request.put(`/api/v1/party/rooms/${roomId}/settings`, {
		headers: writeHeaders(host),
		data: { revision: current.revision, guestAudio: value }
	});
	expect(response.ok()).toBe(true);
	return response.json();
}

async function addTrack(host: Host, roomId: string, trackId: string) {
	const current = await hostRoom(host, roomId);
	const response = await host.ctx.request.post(`/api/v1/party/rooms/${roomId}/queue`, {
		headers: writeHeaders(host),
		data: { trackId, revision: current.revision }
	});
	expect(response.ok()).toBe(true);
	return response.json();
}

async function playEntry(host: Host, roomId: string, entryId: string) {
	const current = await hostRoom(host, roomId);
	const response = await host.ctx.request.put(`/api/v1/party/rooms/${roomId}/playback`, {
		headers: writeHeaders(host),
		data: { entryId, playing: true, positionMs: 0, revision: current.revision }
	});
	expect(response.ok()).toBe(true);
	return response.json();
}

async function createPlayingRoom(host: Host, audioOn: boolean) {
	const created = await host.ctx.request.post('/api/v1/party/rooms', {
		headers: writeHeaders(host),
		data: { name: 'Phone room', visibility: 'public', guestLinkMinutes: 120, guestAcknowledgement: true }
	});
	expect(created.status()).toBe(201);
	const body = await created.json();
	const roomId: string = body.room.id;
	host.rooms.push(roomId);
	await addTrack(host, roomId, 'trk-101');
	const queued = await addTrack(host, roomId, 'trk-102');
	const entries = queued.entries;
	// Creating the link now defaults guest audio on; set the switch
	// explicitly so each test starts from the state it names.
	await setGuestAudio(host, roomId, audioOn);
	await playEntry(host, roomId, entries[0].id);
	return { roomId, guestUrl: body.guestUrl as string, entries };
}

async function newGuest(browser: Browser, baseURL: string | undefined, viewport = { width: 390, height: 844 }) {
	if (!baseURL) throw new Error('Fixture base URL is required.');
	const ctx = await browser.newContext({ baseURL, viewport });
	return { ctx, page: await ctx.newPage() };
}

async function joinAsGuest(page: Page, guestUrl: string, name: string): Promise<void> {
	await page.goto(guestUrl);
	await expect(page.getByRole('heading', { level: 1, name: 'Join this party' })).toBeVisible();
	await page.getByLabel('Your name').fill(name);
	await page.getByRole('button', { name: 'Join this party' }).click();
	await expect(page.getByRole('heading', { level: 2, name: 'Now playing' })).toBeVisible();
}

async function closeAll(host: Host, ...guests: BrowserContext[]): Promise<void> {
	for (const id of new Set(host.rooms)) {
		try {
			const current = await hostRoom(host, id);
			await host.ctx.request.delete(`/api/v1/party/rooms/${id}`, {
				headers: writeHeaders(host),
				data: { revision: current.revision }
			});
		} catch {
			// Already gone.
		}
	}
	for (const ctx of [host.ctx, ...guests]) await ctx.close().catch(() => undefined);
}

function audioState(page: Page) {
	return page.evaluate(() => {
		const audio = document.querySelector<HTMLAudioElement>('[data-guest-audio]');
		if (!audio) return null;
		return { src: audio.src, currentSrc: audio.currentSrc, paused: audio.paused, currentTime: audio.currentTime };
	});
}

test('guest lands already listening, hears the current song, and follows a track change', async ({ browser, baseURL }) => {
	const host = await openHost(browser, baseURL);
	const guest = await newGuest(browser, baseURL);
	try {
		const { roomId, guestUrl, entries } = await createPlayingRoom(host, true);
		await joinAsGuest(guest.page, guestUrl, 'Kit');

		const listen = guest.page.locator('[data-guest-listen]');
		await expect(listen).toBeVisible();
		// No tap: joining starts listening on this device right away.
		await expect.poll(() => guest.page.locator('[data-guest-audio]').count()).toBe(1);
		await expect.poll(async () => (await audioState(guest.page))?.paused).toBe(false);
		await expect.poll(async () => (await audioState(guest.page))?.currentTime ?? 0).toBeGreaterThan(0.5);
		await expect(listen).toContainText('Listening');
		await expect(listen.getByRole('button', { name: 'Stop listening' })).toBeVisible();
		const first = await audioState(guest.page);
		expect(first?.src).toContain(`/guest/entries/${entries[0].id}/stream`);
		expect(first?.src).not.toContain('trk-101');

		// The guest cookie opens no catalog route.
		for (const path of ['/api/v1/library', '/api/v1/tracks/trk-101', '/api/v1/tracks/trk-101/stream', '/api/v1/search?q=a']) {
			const response = await guest.ctx.request.get(path);
			expect(response.status(), path).toBe(401);
		}

		// A track change loads the next entry on the same element.
		await playEntry(host, roomId, entries[1].id);
		await expect.poll(async () => (await audioState(guest.page))?.src ?? '').toContain(`/guest/entries/${entries[1].id}/stream`);
		const before = (await audioState(guest.page))?.currentTime ?? 0;
		await expect.poll(async () => (await audioState(guest.page))?.currentTime ?? 0).toBeGreaterThan(before);
		await expect(guest.page.locator('[data-guest-title]')).toHaveText(entries[1].track.title);

		// Turning phone listening off hides the control and stops the element.
		await setGuestAudio(host, roomId, false);
		await expect(guest.page.locator('[data-guest-listen]')).toHaveCount(0);
		await expect(guest.page.locator('[data-guest-audio]')).toHaveCount(0);
		await expect(guest.page.locator('[data-guest-now]')).toContainText("Playing on the host's speaker.");
	} finally {
		await closeAll(host, guest.ctx);
	}
});

test('the host switch defaults on and controls the guest control live', async ({ browser, baseURL }) => {
	const host = await openHost(browser, baseURL);
	const guest = await newGuest(browser, baseURL);
	try {
		const { roomId, guestUrl } = await createPlayingRoom(host, true);
		await joinAsGuest(guest.page, guestUrl, 'Kit');
		// On from link creation: the guest is already listening, no tap.
		await expect.poll(() => guest.page.locator('[data-guest-audio]').count()).toBe(1);
		await expect.poll(async () => (await audioState(guest.page))?.paused).toBe(false);

		await host.page.goto(`/party?room=${roomId}`);
		await host.page.getByRole('button', { name: 'Invite', exact: true }).click();
		const panel = host.page.locator('[data-guest-panel]');
		await expect(panel).toBeVisible();
		const toggle = panel.getByRole('switch', { name: 'Listen on their phones' });
		await expect(toggle).toHaveAttribute('aria-checked', 'true');
		await toggle.click();
		await expect(toggle).toHaveAttribute('aria-checked', 'false');
		await expect(guest.page.locator('[data-guest-listen]')).toHaveCount(0);
		await expect(guest.page.locator('[data-guest-audio]')).toHaveCount(0);
		await expect(guest.page.locator('[data-guest-now]')).toContainText("Playing on the host's speaker.");

		await toggle.click();
		await expect(toggle).toHaveAttribute('aria-checked', 'true');
		// Tuning back on starts the guest's audio again without a tap there.
		await expect(guest.page.locator('[data-guest-listen]')).toBeVisible();
		await expect.poll(async () => (await audioState(guest.page))?.paused).toBe(false);
	} finally {
		await closeAll(host, guest.ctx);
	}
});

test('kick and the private switch stop guest audio', async ({ browser, baseURL }) => {
	const host = await openHost(browser, baseURL);
	const guest = await newGuest(browser, baseURL);
	try {
		const first = await createPlayingRoom(host, true);
		await joinAsGuest(guest.page, first.guestUrl, 'Kit');
		await expect.poll(async () => (await audioState(guest.page))?.paused).toBe(false);

		const room = await hostRoom(host, first.roomId);
		const guestMember = room.members.find((member: { kind: string }) => member.kind === 'guest');
		const kicked = await host.ctx.request.delete(`/api/v1/party/rooms/${first.roomId}/members/${guestMember.id}`, {
			headers: writeHeaders(host),
			data: {}
		});
		expect(kicked.status()).toBe(204);
		await expect(guest.page.getByRole('heading', { level: 1, name: 'You were removed' })).toBeVisible();
		await expect(guest.page.locator('[data-guest-audio]')).toHaveCount(0);

		const second = await createPlayingRoom(host, true);
		const guest2 = await newGuest(browser, baseURL);
		try {
			await joinAsGuest(guest2.page, second.guestUrl, 'Mae');
			await expect.poll(async () => (await audioState(guest2.page))?.paused).toBe(false);
			const madePrivate = await host.ctx.request.delete(`/api/v1/party/rooms/${second.roomId}/guest`, {
				headers: writeHeaders(host),
				data: {}
			});
			expect(madePrivate.status()).toBe(204);
			await expect(guest2.page.getByRole('heading', { level: 1, name: 'The host made this party private' })).toBeVisible();
			await expect(guest2.page.locator('[data-guest-audio]')).toHaveCount(0);
		} finally {
			await guest2.ctx.close().catch(() => undefined);
		}
	} finally {
		await closeAll(host, guest.ctx);
	}
});

test('320px at 200% text: the listen control fits, targets stay 44px, and playing audio shifts nothing', async ({
	browser,
	baseURL
}) => {
	const host = await openHost(browser, baseURL);
	const guest = await newGuest(browser, baseURL, { width: 320, height: 568 });
	try {
		const { guestUrl } = await createPlayingRoom(host, true);
		await guest.ctx.addInitScript(() => {
			const holder = window as unknown as { __cls: number };
			holder.__cls = 0;
			new PerformanceObserver((list) => {
				for (const entry of list.getEntries() as unknown as Array<{
					value: number;
					hadRecentInput: boolean;
				}>) {
					if (!entry.hadRecentInput) holder.__cls += entry.value;
				}
			}).observe({ type: 'layout-shift', buffered: true });
		});
		await joinAsGuest(guest.page, guestUrl, 'Kit');
		await guest.page.addStyleTag({ content: 'html { font-size: 200% !important; }' });
		const listen = guest.page.locator('[data-guest-listen]');
		await expect(listen).toBeVisible();
		const overflow = await guest.page.evaluate(() => ({
			scroll: document.documentElement.scrollWidth,
			client: document.documentElement.clientWidth
		}));
		expect(overflow.scroll, 'horizontal overflow at 320px/200%').toBeLessThanOrEqual(overflow.client);
		// Already listening from the join: the one control is Stop listening.
		await expect.poll(async () => (await audioState(guest.page))?.paused).toBe(false);
		const button = listen.getByRole('button', { name: 'Stop listening' });
		const box = await button.boundingBox();
		expect(box, 'listen button box').not.toBeNull();
		expect(box!.height, 'listen button height').toBeGreaterThanOrEqual(44);

		await guest.page.evaluate(() => {
			(window as unknown as { __cls: number }).__cls = 0;
		});
		await expect
			.poll(async () => (await audioState(guest.page))?.currentTime ?? 0)
			.toBeGreaterThan(0.5);
		const cls = await guest.page.evaluate(() => (window as unknown as { __cls: number }).__cls);
		expect(cls, 'guest audio must not shift layout').toBeLessThanOrEqual(0.02);
	} finally {
		await closeAll(host, guest.ctx);
	}
});
