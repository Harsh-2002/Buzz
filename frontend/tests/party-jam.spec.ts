import {
	expect,
	test,
	type Browser,
	type BrowserContext,
	type Page
} from '@playwright/test';
import { isComposed } from './e2e-env.ts';

test.skip(isComposed, 'Requires the fixture Party rooms; party-guest-composed.spec.ts covers the Go API.');

// The Jam rule: a guest seat and a member seat drive the same room. A guest
// hears the room on their phone from the join, adds songs by search (opaque
// tokens, duplicates refused), removes songs they added, and writes
// playback. A non-host member writes playback too. The server, not any
// device, advances the queue.

interface Host {
	ctx: BrowserContext;
	page: Page;
	origin: string;
	csrf: string;
	rooms: string[];
}

let sequence = 0;

async function openHost(browser: Browser, baseURL: string | undefined, user = 'demo-a'): Promise<Host> {
	if (!baseURL) throw new Error('Fixture base URL is required.');
	const origin = new URL(baseURL).origin;
	const ctx = await browser.newContext({ baseURL, viewport: { width: 1280, height: 900 } });
	sequence += 1;
	const login = await ctx.request.post('/api/v1/auth/password', {
		headers: { Origin: origin },
		data: { username: user, password: 'fixture', deviceId: `party-jam-${sequence}-${Date.now().toString(36)}` }
	});
	expect(login.ok(), 'sign in').toBe(true);
	const state = (await (await ctx.request.get('/api/v1/auth/state')).json()) as { csrfToken: string };
	return { ctx, page: await ctx.newPage(), origin, csrf: state.csrfToken, rooms: [] };
}

function headers(host: Host): Record<string, string> {
	return { Origin: host.origin, 'X-CSRF-Token': host.csrf };
}

async function room(host: Host, roomId: string) {
	const response = await host.ctx.request.get(`/api/v1/party/rooms/${roomId}`);
	expect(response.ok()).toBe(true);
	return response.json();
}

async function addTrack(host: Host, roomId: string, trackId: string) {
	const current = await room(host, roomId);
	const response = await host.ctx.request.post(`/api/v1/party/rooms/${roomId}/queue`, {
		headers: headers(host),
		data: { trackId, revision: current.revision }
	});
	expect(response.ok()).toBe(true);
	return response.json();
}

async function setPlaying(host: Host, roomId: string, entryId: string, playing: boolean, positionMs = 0) {
	const current = await room(host, roomId);
	const response = await host.ctx.request.put(`/api/v1/party/rooms/${roomId}/playback`, {
		headers: headers(host),
		data: { entryId, playing, positionMs, revision: current.revision }
	});
	expect(response.ok()).toBe(true);
	return response.json();
}

async function createRoom(
	host: Host,
	name: string,
	publicRoom: boolean
): Promise<{ roomId: string; guestUrl?: string; invite: string }> {
	const data: Record<string, unknown> = { name };
	if (publicRoom) {
		data.visibility = 'public';
		data.guestLinkMinutes = 120;
		data.guestAcknowledgement = true;
	}
	const response = await host.ctx.request.post('/api/v1/party/rooms', {
		headers: headers(host),
		data
	});
	expect(response.status()).toBe(201);
	const body = await response.json();
	host.rooms.push(body.room.id);
	return { roomId: body.room.id, guestUrl: body.guestUrl, invite: body.invite };
}

async function newGuest(browser: Browser, baseURL: string | undefined): Promise<{ ctx: BrowserContext; page: Page }> {
	if (!baseURL) throw new Error('Fixture base URL is required.');
	const ctx = await browser.newContext({ baseURL, viewport: { width: 390, height: 844 } });
	return { ctx, page: await ctx.newPage() };
}

async function joinAsGuest(page: Page, guestUrl: string, name: string): Promise<void> {
	await page.goto(guestUrl);
	await expect(page.getByRole('heading', { level: 1, name: 'Join this party' })).toBeVisible();
	await page.getByLabel('Your name').fill(name);
	await page.getByRole('button', { name: 'Join this party' }).click();
	await expect(page.getByRole('heading', { level: 2, name: 'Now playing' })).toBeVisible();
}

async function closeAll(host: Host, ...ctxs: BrowserContext[]): Promise<void> {
	for (const id of new Set(host.rooms)) {
		try {
			const current = await room(host, id);
			await host.ctx.request.delete(`/api/v1/party/rooms/${id}`, {
				headers: headers(host),
				data: { revision: current.revision }
			});
		} catch {
			// Already gone.
		}
	}
	for (const ctx of [host.ctx, ...ctxs]) await ctx.close().catch(() => undefined);
}

test('a guest pauses, starts and skips the shared room from their phone', async ({ browser, baseURL }) => {
	const host = await openHost(browser, baseURL);
	const guest = await newGuest(browser, baseURL);
	try {
		const created = await createRoom(host, 'Guest controls', true);
		const first = await addTrack(host, created.roomId, 'trk-101');
		const queued = await addTrack(host, created.roomId, 'trk-102');
		await setPlaying(host, created.roomId, queued.entries[0].id, true);

		await joinAsGuest(guest.page, created.guestUrl!, 'Kit');
		await expect(guest.page.locator('[data-guest-title]')).toHaveText('Glass Meridian');

		// Pause the room itself, not just this phone's listening.
		await guest.page.getByRole('button', { name: 'Pause party' }).click();
		await expect.poll(async () => (await room(host, created.roomId)).playback.playing).toBe(false);

		// Start it again from the guest seat.
		await guest.page.getByRole('button', { name: 'Play party' }).click();
		await expect.poll(async () => (await room(host, created.roomId)).playback.playing).toBe(true);

		// Skip to the next song in the shared queue.
		await guest.page.getByRole('button', { name: 'Next track' }).click();
		await expect(guest.page.locator('[data-guest-title]')).toHaveText('Paper Orbit');
		const now = await room(host, created.roomId);
		expect(now.playback.entryId).toBe(queued.entries[1].id);
		expect(first.revision).toBeLessThan(now.revision);
	} finally {
		await closeAll(host, guest.ctx);
	}
});

test('a guest adds songs by search, sees duplicates refused, and removes their own', async ({
	browser,
	baseURL
}) => {
	const host = await openHost(browser, baseURL);
	const guest = await newGuest(browser, baseURL);
	try {
		const created = await createRoom(host, 'Guest queue', true);
		await joinAsGuest(guest.page, created.guestUrl!, 'Kit');

		await guest.page.getByRole('button', { name: 'Add songs' }).first().click();
		await guest.page.getByPlaceholder('Search songs').fill('Paper');
		await guest.page.getByRole('button', { name: /Paper Orbit/ }).first().waitFor();
		await guest.page.getByRole('button', { name: 'Add Paper Orbit to the party' }).click();
		await expect(guest.page.locator('.queue-row')).toContainText('Paper Orbit');
		await expect(guest.page.getByRole('status').filter({ hasText: 'Added Paper Orbit.' })).toBeVisible();
		// The song this guest added carries its own remove button.
		const remove = guest.page.getByRole('button', { name: 'Remove Paper Orbit from the party' });
		await expect(remove).toBeVisible();
		// The result just added reads "In queue".
		await expect(guest.page.getByRole('button', { name: 'Paper Orbit is in the queue' })).toBeVisible();

		// A fresh search mints a new token for the same song; the server still
		// refuses the duplicate and the page says so quietly.
		await guest.page.getByPlaceholder('Search songs').fill('Paper Orbit');
		await guest.page.waitForTimeout(600);
		await guest.page.getByRole('button', { name: 'Add Paper Orbit to the party' }).click();
		await expect(guest.page.getByText('That song is already in the queue.')).toBeVisible();
		await expect(guest.page.locator('.queue-row')).toHaveCount(1);

		// Removing their own song empties the queue again.
		await remove.click();
		await expect(guest.page.locator('.queue-row')).toHaveCount(0);
		expect((await room(host, created.roomId)).entries).toHaveLength(0);
	} finally {
		await closeAll(host, guest.ctx);
	}
});

test('a non-host member pauses the room and picks a song', async ({ browser, baseURL }) => {
	const host = await openHost(browser, baseURL);
	const member = await openHost(browser, baseURL, 'demo-b');
	try {
		const created = await createRoom(host, 'Member controls', false);
		const first = await addTrack(host, created.roomId, 'trk-101');
		const queued = await addTrack(host, created.roomId, 'trk-102');
		await setPlaying(host, created.roomId, queued.entries[0].id, true);
		expect(first.entries).toHaveLength(1);

		await member.page.goto(`/party?room=${created.roomId}#${created.invite}`);
		await member.page.getByRole('button', { name: 'Join this party' }).click();
		// Joining lands in the normal shared player.
		await member.page.waitForURL('**/now-playing');
		await expect(member.page.locator('.title-frame h2')).toHaveText('Glass Meridian');

		// Playback is not host-only: any member can pause the room.
		await member.page.locator('.player .play').click();
		await expect.poll(async () => (await room(host, created.roomId)).playback.playing).toBe(false);

		// …and pick the next song straight from the shared queue.
		await member.page.locator('.player .queue-link').click();
		await expect(member.page.getByRole('heading', { level: 1, name: 'Queue' })).toBeVisible();
		await member.page.getByRole('button', { name: 'Play Paper Orbit', exact: true }).click();
		await expect(member.page.locator('.current h2')).toHaveText('Paper Orbit');
		const now = await room(host, created.roomId);
		expect(now.playback.entryId).toBe(queued.entries[1].id);
	} finally {
		await closeAll(host, member.ctx);
	}
});

test('a track menu adds to the shared queue without starting playback', async ({ browser, baseURL }) => {
	const host = await openHost(browser, baseURL);
	try {
		const created = await createRoom(host, 'Menu add', false);
		await host.page.goto(`/party?room=${created.roomId}`);
		await expect(host.page.locator('.party-hub')).toBeVisible();
		// A client-side navigation keeps the restored room while using the
		// normal library UI.
		await host.page.evaluate(() => {
			const link = document.createElement('a');
			link.href = '/album/alb-1';
			document.body.append(link);
			link.click();
		});
		await host.page.waitForURL('**/album/alb-1');
		await host.page.getByLabel('More options for Glass Meridian').click();
		await host.page.getByRole('menuitem', { name: 'Add to queue' }).click();
		await host.page.locator('.player .queue-link').click();
		await expect(host.page.getByRole('heading', { level: 1, name: 'Queue' })).toBeVisible();
		await expect(host.page.locator('.queue-root')).toContainText('Glass Meridian');
		const now = await room(host, created.roomId);
		expect(now.playback.entryId).toBeNull();
		expect(now.entries).toHaveLength(1);
	} finally {
		await closeAll(host);
	}
});
