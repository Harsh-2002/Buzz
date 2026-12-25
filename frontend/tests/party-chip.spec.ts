import { expect, test, type Browser, type BrowserContext, type Page } from '@playwright/test';
import { isComposed } from './e2e-env.ts';
test.skip(isComposed, 'Requires the fixture Party rooms.');
interface PartySnapshot {
	id: string;
	name: string;
	revision: number;
	you: string;
	entries: {
		id: string;
		addedBy: string | null;
		addedByName: string | null;
		track: { id: string; title: string } | null;
	}[];
	playback: { entryId: string | null; playing: boolean; positionMs: number };
}
interface Session {
	ctx: BrowserContext;
	page: Page;
	origin: string;
	csrf: string;
}
let sequence = 0;
async function openSession(
	browser: Browser,
	baseURL: string | undefined,
	username: string,
	viewport = { width: 390, height: 844 }
): Promise<Session> {
	if (!baseURL) throw new Error('Fixture base URL is required.');
	const origin = new URL(baseURL).origin;
	const ctx = await browser.newContext({ baseURL, viewport });
	sequence += 1;
	const login = await ctx.request.post('/api/v1/auth/password', {
		headers: { Origin: origin },
		data: {
			username,
			password: 'fixture',
			deviceId: `party-chip-${username}-${sequence}-${Date.now().toString(36)}`
		}
	});
	expect(login.ok()).toBe(true);
	const state = (await (await ctx.request.get('/api/v1/auth/state')).json()) as {
		csrfToken: string;
	};
	return { ctx, page: await ctx.newPage(), origin, csrf: state.csrfToken };
}
function headers(session: Session): Record<string, string> {
	return { Origin: session.origin, 'X-CSRF-Token': session.csrf };
}
async function getRoom(session: Session, roomId: string): Promise<PartySnapshot> {
	const response = await session.ctx.request.get(`/api/v1/party/rooms/${roomId}`);
	expect(response.ok()).toBe(true);
	return (await response.json()) as PartySnapshot;
}
async function createPlayingRoom(
	host: Session,
	name: string
): Promise<{ roomId: string; invite: string; trackId: string }> {
	const created = await host.ctx.request.post('/api/v1/party/rooms', {
		headers: headers(host),
		data: { name }
	});
	expect(created.status()).toBe(201);
	const seed = (await created.json()) as {
		room: PartySnapshot;
		invite: string;
	};
	if (name && seed.room.name !== name) {
		const renamed = await host.ctx.request.put(
			`/api/v1/party/rooms/${seed.room.id}/settings`,
			{
				headers: headers(host),
				data: { name, revision: seed.room.revision }
			}
		);
		expect(renamed.ok()).toBe(true);
		seed.room = (await renamed.json()) as PartySnapshot;
	}
	const added = await host.ctx.request.post(
		`/api/v1/party/rooms/${seed.room.id}/queue`,
		{
			headers: headers(host),
			data: { trackId: 'trk-101', revision: seed.room.revision }
		}
	);
	expect(added.ok()).toBe(true);
	const queued = (await added.json()) as PartySnapshot;
	const entry = queued.entries[0];
	expect(entry.track?.id).toBe('trk-101');
	const playback = await host.ctx.request.put(
		`/api/v1/party/rooms/${seed.room.id}/playback`,
		{
			headers: headers(host),
			data: {
				entryId: entry.id,
				playing: true,
				positionMs: 0,
				revision: queued.revision
			}
		}
	);
	expect(playback.ok()).toBe(true);
	return { roomId: seed.room.id, invite: seed.invite, trackId: entry.track!.id };
}
async function audioState(page: Page): Promise<{ src: string | null; paused: boolean }> {
	return page.evaluate(() => {
		const audio = document.querySelector('audio');
		if (!audio) throw new Error('audio element missing');
		return { src: audio.getAttribute('src'), paused: audio.paused };
	});
}
function player(page: Page) {
	return page.getByRole('region', { name: 'Player', exact: true });
}
async function openRoomAndListen(page: Page, roomId: string): Promise<void> {
	await page.goto(`/party?room=${roomId}`);
	await expect(page.locator('.party-hub')).toBeVisible();
	await expect(player(page).locator('.title')).toHaveText('Glass Meridian');
	// The button reads Pause because the room is playing; tapping it starts
	// this device's listener without changing the shared anchor.
	await page.locator('.player .play').click();
	await expect.poll(async () => (await audioState(page)).paused).toBe(false);
	expect((await audioState(page)).src).toContain(`/api/v1/party/rooms/${roomId}/`);
}
async function goHome(page: Page): Promise<void> {
	await page.getByRole('navigation', { name: 'Main' }).getByRole('link', { name: 'Home', exact: true }).click();
	await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
}
async function endRoom(page: Page): Promise<void> {
	await page.getByRole('button', { name: 'End party', exact: true }).click();
	await page.getByRole('button', { name: 'End party for everyone', exact: true }).click();
	await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
}
test('the room chip keeps the session across navigation until the room ends', async ({
	browser,
	baseURL
}) => {
	const host = await openSession(browser, baseURL, 'demo-a');
	let roomId = '';
	try {
		const created = await createPlayingRoom(host, 'Kitchen listening');
		roomId = created.roomId;
		await openRoomAndListen(host.page, roomId);
		await goHome(host.page);
		const chip = host.page.getByRole('link', { name: /^In a party/ });
		await expect(chip).toBeVisible();
		await expect(chip).toContainText('Kitchen listening');
		await expect(chip).toContainText('Listening');
		expect((await audioState(host.page)).paused).toBe(false);
		expect((await audioState(host.page)).src).toContain('/api/v1/party/rooms/');
		// The chip reserves space above the mini-player.
		const geometry = await host.page.evaluate(() => {
			const chip = document.querySelector('.party-chip');
			const player = document.querySelector('.player');
			const nav = document.querySelector('nav.app-nav');
			if (!chip || !player || !nav) throw new Error('chip, player, or nav missing');
			const chipBox = chip.getBoundingClientRect();
			const playerBox = player.getBoundingClientRect();
			const navBox = nav.getBoundingClientRect();
			return {
				chipBottom: chipBox.bottom,
				playerTop: playerBox.height > 0 ? playerBox.top : navBox.top,
				reserve: getComputedStyle(document.documentElement).getPropertyValue(
					'--party-chip-reserve'
				)
			};
		});
		expect(geometry.chipBottom).toBeLessThanOrEqual(geometry.playerTop);
		expect(geometry.reserve.trim()).not.toBe('');
		await chip.click();
		await expect(host.page.locator('.party-hub')).toBeVisible();
		await expect(host.page.getByRole('link', { name: /^In a party/ })).toHaveCount(0);
		expect((await audioState(host.page)).paused).toBe(false);
		await endRoom(host.page);
		// Ending hands the shared queue back to the host's own player; the
		// party stream is gone and the personal stream carries on.
		await expect.poll(async () => (await audioState(host.page)).src ?? '').not.toContain(
			'/api/v1/party/'
		);
		await expect(host.page.getByRole('link', { name: /^In a party/ })).toHaveCount(0);
		await goHome(host.page);
		await expect(host.page.getByRole('link', { name: /^In a party/ })).toHaveCount(0);
		await expect(host.page.locator('.player .title')).toHaveText('Glass Meridian');
	} finally {
		if (roomId) {
			await host.ctx.request.delete(`/api/v1/party/rooms/${roomId}`, {
				headers: headers(host)
			});
		}
		await host.ctx.close();
	}
});
test('offline pauses the room and reconnecting keeps the session', async ({ browser, baseURL }) => {
	const host = await openSession(browser, baseURL, 'demo-a');
	let roomId = '';
	try {
		const created = await createPlayingRoom(host, 'Kitchen listening');
		roomId = created.roomId;
		await openRoomAndListen(host.page, roomId);
		await goHome(host.page);
		const chip = host.page.getByRole('link', { name: /^In a party/ });
		await expect(chip).toContainText('Listening');
		await host.ctx.setOffline(true);
		await expect(chip).toContainText('Offline');
		await expect.poll(async () => (await audioState(host.page)).paused).toBe(true);
		expect((await audioState(host.page)).src).toBeNull();
		// The room snapshot is kept; the hub explains the offline state.
		await chip.click();
		await expect(
			host.page.getByText('You’re offline. Playback and edits are paused until you reconnect.')
		).toBeVisible();
		await expect(host.page.locator('.hub-head .page-header__meta')).toContainText('Offline');
		await host.ctx.setOffline(false);
		await expect(host.page.getByText(/You’re offline/)).toHaveCount(0, { timeout: 15_000 });
		await expect(host.page.locator('.hub-head .page-header__meta')).not.toContainText(
			'Reconnecting'
		);
		// The normal queue keeps the shared state after the event stream reconnects.
		await host.page.getByRole('link', { name: 'Queue', exact: true }).first().click();
		await expect(host.page.getByRole('heading', { level: 1, name: 'Queue' })).toBeVisible();
		await expect(host.page.locator('.current h2')).toHaveText('Glass Meridian');
		await host.page.getByRole('link', { name: 'Party', exact: true }).click();
		await expect(host.page.locator('.party-hub')).toBeVisible();
		await endRoom(host.page);
		await expect(host.page.getByRole('link', { name: /^In a party/ })).toHaveCount(0);
	} finally {
		if (roomId) {
			await host.ctx.request.delete(`/api/v1/party/rooms/${roomId}`, {
				headers: headers(host)
			});
		}
		await host.ctx.close();
	}
});
test('removal and sign-out clear the chip and release room audio', async ({ browser, baseURL }) => {
	const host = await openSession(browser, baseURL, 'demo-a');
	const member = await openSession(browser, baseURL, 'demo-b');
	let roomId = '';
	try {
		const created = await createPlayingRoom(host, 'Kitchen listening');
		roomId = created.roomId;
		const joined = await member.ctx.request.post(
			`/api/v1/party/rooms/${roomId}/join`,
			{ headers: headers(member), data: { invite: created.invite } }
		);
		expect(joined.ok()).toBe(true);
		const memberSnapshot = (await joined.json()) as PartySnapshot;
		await openRoomAndListen(member.page, roomId);
		await goHome(member.page);
		const chip = member.page.getByRole('link', { name: /^In a party/ });
		await expect(chip).toContainText('Listening');
		// The host removes the member: the stream is refused and audio stops.
		const hostSnapshot = await getRoom(host, roomId);
		const removal = await host.ctx.request.delete(
			`/api/v1/party/rooms/${roomId}/members/${memberSnapshot.you}`,
			{
				headers: headers(host),
				data: { revision: hostSnapshot.revision }
			}
		);
		expect(removal.status()).toBe(204);
		await expect(member.page.getByRole('link', { name: /^In a party/ })).toHaveCount(0, {
			timeout: 15_000
		});
		await expect.poll(async () => (await audioState(member.page)).paused).toBe(true);
		expect((await audioState(member.page)).src).toBeNull();
		// A fresh room for the sign-out check.
		const second = await createPlayingRoom(host, 'Sign-out room');
		roomId = second.roomId;
		await openRoomAndListen(host.page, roomId);
		await goHome(host.page);
		await expect(host.page.getByRole('link', { name: /^In a party/ })).toContainText('Listening');
		// Host session is phone-sized: Settings is the upper-nav item there.
		await host.page.locator('nav.app-nav .nav-list').getByRole('link', { name: 'Settings', exact: true }).click();
		await expect(host.page.getByRole('heading', { level: 1, name: 'Settings' })).toBeVisible();
		await host.page.getByRole('button', { name: 'Sign out', exact: true }).click();
		await expect(host.page).toHaveURL(/\/setup$/);
		await expect(host.page.getByRole('link', { name: /^In a party/ })).toHaveCount(0);
		await expect.poll(async () => (await audioState(host.page)).paused).toBe(true);
	} finally {
		if (roomId) {
			await host.ctx.request.delete(`/api/v1/party/rooms/${roomId}`, {
				headers: headers(host)
			});
		}
		await host.ctx.close();
		await member.ctx.close();
	}
});
