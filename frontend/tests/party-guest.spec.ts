import {
	expect,
	test,
	type Browser,
	type BrowserContext,
	type Page,
	type Request as PwRequest
} from '@playwright/test';
import { isComposed } from './e2e-env.ts';
import { startParty } from './party-start.ts';

test.skip(isComposed, 'Requires the fixture Party rooms; party-guest-composed.spec.ts covers the Go API.');

// ---- Helpers ----------------------------------------------------------------

interface Host {
	ctx: BrowserContext;
	page: Page;
	origin: string;
	csrf: string;
	/** Rooms this host made; a host may keep two, the server eight guest rooms. */
	rooms: string[];
}

interface GuestRoom {
	roomId: string;
	guestUrl: string;
	guestInvite: string;
	revision: number;
	invite: string;
}

let sequence = 0;

async function openHost(
	browser: Browser,
	baseURL: string | undefined,
	username = 'demo-a',
	viewport = { width: 1280, height: 900 }
): Promise<Host> {
	if (!baseURL) throw new Error('Fixture base URL is required.');
	const origin = new URL(baseURL).origin;
	const ctx = await browser.newContext({ baseURL, viewport });
	await ctx.addInitScript(() => {
		// Desktop Chromium has no usable share sheet; keep the copy path.
		Object.defineProperty(navigator, 'share', { configurable: true, value: undefined });
	});
	await ctx.grantPermissions(['clipboard-read', 'clipboard-write'], { origin });
	sequence += 1;
	const login = await ctx.request.post('/api/v1/auth/password', {
		headers: { Origin: origin },
		data: {
			username,
			password: 'fixture',
			deviceId: `party-guest-${username}-${sequence}-${Date.now().toString(36)}`
		}
	});
	expect(login.ok(), `sign in ${username}`).toBe(true);
	const state = (await (await ctx.request.get('/api/v1/auth/state')).json()) as { csrfToken: string };
	return { ctx, page: await ctx.newPage(), origin, csrf: state.csrfToken, rooms: [] };
}

function writeHeaders(host: Host): Record<string, string> {
	return { Origin: host.origin, 'X-CSRF-Token': host.csrf };
}

async function createGuestRoom(host: Host, name = 'Garden party', minutes = 120): Promise<GuestRoom> {
	const response = await host.ctx.request.post('/api/v1/party/rooms', {
		headers: writeHeaders(host),
		data: { name, visibility: 'public', guestLinkMinutes: minutes, guestAcknowledgement: true }
	});
	expect(response.status()).toBe(201);
	const created = await response.json();
	host.rooms.push(created.room.id);
	if (name && created.room.name !== name) {
		const renamed = await host.ctx.request.put(`/api/v1/party/rooms/${created.room.id}/settings`, {
			headers: writeHeaders(host),
			data: { name, revision: created.room.revision }
		});
		expect(renamed.ok()).toBe(true);
		created.room = await renamed.json();
	}
	return {
		roomId: created.room.id,
		guestUrl: created.guestUrl,
		guestInvite: created.guestInvite,
		revision: created.room.revision,
		invite: created.invite
	};
}

async function room(host: Host, roomId: string) {
	const response = await host.ctx.request.get(`/api/v1/party/rooms/${roomId}`);
	expect(response.ok()).toBe(true);
	return response.json();
}

async function addTrack(host: Host, roomId: string, trackId: string) {
	const current = await room(host, roomId);
	const response = await host.ctx.request.post(`/api/v1/party/rooms/${roomId}/queue`, {
		headers: writeHeaders(host),
		data: { trackId, revision: current.revision }
	});
	expect(response.ok()).toBe(true);
	return response.json();
}

async function play(host: Host, roomId: string, entryId: string | null, playing = true) {
	const current = await room(host, roomId);
	const response = await host.ctx.request.put(`/api/v1/party/rooms/${roomId}/playback`, {
		headers: writeHeaders(host),
		data: { entryId, playing, positionMs: 0, revision: current.revision }
	});
	expect(response.ok()).toBe(true);
	return response.json();
}

async function newGuest(
	browser: Browser,
	baseURL: string | undefined,
	viewport = { width: 390, height: 844 }
): Promise<{ ctx: BrowserContext; page: Page }> {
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

async function expectNoHorizontalOverflow(page: Page, label: string): Promise<void> {
	const overflow = await page.evaluate(() => ({
		scroll: document.documentElement.scrollWidth,
		client: document.documentElement.clientWidth
	}));
	expect(overflow.scroll, `${label}: horizontal overflow`).toBeLessThanOrEqual(overflow.client);
}

/** End every room the host made, then close the contexts. Cleanup never masks a failure. */
async function closeAll(...parties: Array<BrowserContext | Host>): Promise<void> {
	for (const party of parties) {
		if ('ctx' in party) {
			const rooms = new Set(party.rooms);
			const current = party.page.url();
			const open = new URL(current, 'http://x').searchParams.get('room');
			if (open) rooms.add(open);
			for (const id of rooms) {
				try {
					const snapshot = await party.ctx.request.get(`/api/v1/party/rooms/${id}`);
					if (!snapshot.ok()) continue;
					const { revision } = await snapshot.json();
					await party.ctx.request.delete(`/api/v1/party/rooms/${id}`, {
						headers: writeHeaders(party),
						data: { revision }
					});
				} catch {
					// Already gone.
				}
			}
			await party.ctx.close().catch(() => undefined);
		} else {
			await party.close().catch(() => undefined);
		}
	}
}

// ---- Host flow --------------------------------------------------------------

test('host opens a guest room, shares the link once, and manages a guest', async ({ browser, baseURL }) => {
	const host = await openHost(browser, baseURL);
	const guest = await newGuest(browser, baseURL);
	try {
		// Every party starts private; its Invite sheet opens by itself.
		await startParty(host.page, 'Garden party');
		await host.page.getByRole('button', { name: 'Invite', exact: true }).click();
		const panel = host.page.locator('[data-guest-panel]');
		await expect(panel.locator('[data-guest-status]')).toContainText('Only the party link works right now');
		// The guest link is turned on here: the acknowledgement is required, and
		// the default link lifetime is 2 hours.
		await panel.getByRole('button', { name: 'Create link' }).click();
		const confirmPublic = panel.getByRole('button', { name: 'Create link', exact: true });
		await expect(panel.getByRole('radio', { name: '2 hours' })).toBeChecked();
		await expect(panel.getByRole('radio', { name: '15 min' })).toBeAttached();
		await expect(panel.getByRole('radio', { name: '4 hours' })).toBeAttached();
		await expect(confirmPublic).toBeDisabled();
		await panel
			.getByRole('checkbox', {
				name: /private gathering of people I know. I won’t post this link publicly. I’m responsible for the music I share./
			})
			.check();
		await expect(confirmPublic).toBeEnabled();
		await confirmPublic.click();
		await expect(panel.locator('[data-guest-count]')).toHaveText('0 of 6 guests');
		await expect(panel.locator('[data-guest-status]')).toContainText('Anyone with the link can join');
		await expect(panel.getByText(/Shown once\. Anyone with it can join this party until it expires/)).toBeVisible();

		const linkField = panel.getByLabel('Link to share');
		const guestUrl = await linkField.inputValue();
		expect(guestUrl).toMatch(/\/party\?room=[A-Za-z0-9_-]+&guest=1#pg_[A-Za-z0-9_-]+$/);

		// Copy puts exactly the link on the clipboard.
		await panel.getByRole('button', { name: 'Copy link' }).click();
		await expect(panel.getByText('Link copied.')).toBeVisible();
		expect(await host.page.evaluate(() => navigator.clipboard.readText())).toBe(guestUrl);

		// Phone listening defaults on with the link: no speaker hint for the host.
		await expect(host.page.getByText(/Guests hear the music from this device/)).toHaveCount(0);
		await host.page.keyboard.press('Escape');
		await host.page.getByText('Party settings').click();
		await expect(host.page.getByText('When off, only you can add to the queue.')).toBeVisible();
		await expect(host.page.getByRole('switch', { name: 'Members can add songs' })).toBeEnabled();
		await host.page.keyboard.press('Escape');

		// The guest joins in a separate browser context with no Jellyfin login.
		await guest.page.goto(guestUrl);
		await expect(guest.page.getByRole('heading', { level: 1, name: 'Join this party' })).toBeVisible();
		await guest.page.getByLabel('Your name').fill('Sam');
		await guest.page.getByRole('button', { name: 'Join this party' }).click();
		await expect(guest.page.getByRole('heading', { level: 1, name: 'Garden party' })).toBeVisible();
		// Already listening on this phone from the join: its own audio element,
		// and no host-speaker line.
		await expect(guest.page.locator('[data-guest-now]')).not.toContainText("Playing on the host's speaker.");
		await expect(guest.page.locator('.connection')).toContainText('listening');
		await expect(guest.page.locator('[data-guest-audio]')).toHaveCount(1);

		// The host sees the guest, badged, with a count, and only a Remove action.
		await host.page.getByRole('button', { name: 'Invite', exact: true }).click();
		await expect(panel.locator('[data-guest-count]')).toHaveText('1 of 6 guests');
		await host.page.keyboard.press('Escape');
		const member = host.page.locator('.member', { hasText: 'Sam' });
		await expect(member.locator('.tag--guest')).toHaveText('Guest');
		await expect(member.getByRole('button', { name: 'Make host' })).toHaveCount(0);

		// Live updates reach the guest without a reload.
		const first = (await addTrack(host, guestRoomId(guestUrl), 'trk-101')).entries[0];
		await expect(guest.page.getByRole('listitem').filter({ hasText: first.track.title })).toBeVisible();
		await play(host, guestRoomId(guestUrl), first.id, true);
		await expect(guest.page.locator('[data-guest-title]')).toHaveText(first.track.title);
		await expect(guest.page.locator('[data-guest-now]')).toContainText('Playing');
		const second = (await addTrack(host, guestRoomId(guestUrl), 'trk-102')).entries[1];
		await play(host, guestRoomId(guestUrl), second.id, false);
		await expect(guest.page.locator('[data-guest-title]')).toHaveText(second.track.title);
		await expect(guest.page.locator('[data-guest-now]')).toContainText('Paused');

		// The host removes the guest; the guest sees why and cannot rejoin from here.
		await member.getByRole('button', { name: 'Remove', exact: true }).click();
		await expect(host.page.getByText(/Remove Sam\? They can’t rejoin until you let them back\./)).toBeVisible();
		await expect(host.page.locator('.confirm bdi')).toHaveText('Sam');
		await member.getByRole('button', { name: 'Remove', exact: true }).last().click();
		await expect(guest.page.getByRole('heading', { level: 1, name: 'You were removed' })).toBeVisible();
		await host.page.getByRole('button', { name: 'Invite', exact: true }).click();
		await expect(panel.locator('[data-guest-count]')).toHaveText('0 of 6 guests');
		await guest.page.reload();
		await expect(guest.page.getByRole('heading', { level: 1, name: 'You were removed' })).toBeVisible();
	} finally {
		await closeAll(host, guest.ctx);
	}
});

test('a signed-in member in a public room has their own audio and can add songs', async ({
	browser,
	baseURL
}) => {
	const host = await openHost(browser, baseURL, 'demo-a');
	const member = await openHost(browser, baseURL, 'demo-b');
	try {
		const created = await createGuestRoom(host, 'Mixed room');
		await member.page.goto(`/party?room=${created.roomId}#${created.invite}`);
		await member.page.getByRole('button', { name: 'Join this party' }).click();
		await expect(member.page.getByRole('heading', { level: 1, name: 'Mixed room' })).toBeVisible();
		// Members of a public room add songs and listen on this device once one plays.
		await expect(member.page.getByRole('button', { name: 'Add songs' }).first()).toBeVisible();
		await expect(member.page.getByText('Audio plays from the host’s speaker.')).toHaveCount(0);
		await member.page.getByRole('button', { name: 'Add songs' }).first().click();
		await expect(member.page.getByLabel('Search your library')).toBeVisible();
	} finally {
		await closeAll(host, member);
	}
});

test('host rotates the link, makes the room private, and makes it public again', async ({ browser, baseURL }) => {
	const host = await openHost(browser, baseURL);
	const old = await newGuest(browser, baseURL);
	const fresh = await newGuest(browser, baseURL);
	const inside = await newGuest(browser, baseURL);
	try {
		const created = await createGuestRoom(host, 'Rotating room');
		await host.page.goto(`/party?room=${created.roomId}`);
		await host.page.getByRole('button', { name: 'Invite', exact: true }).click();
		const panel = host.page.locator('[data-guest-panel]');
		await expect(panel).toBeVisible();
		// A reload never shows the link again: it was shown once.
		await expect(panel.getByLabel('Link to share')).toHaveCount(0);
		await expect(panel.getByText('The link is shown once. Create a new link to share it again.')).toBeVisible();

		// A guest is already inside when the link is rotated.
		await joinAsGuest(inside.page, created.guestUrl, 'Ines');
		await expect(panel.locator('[data-guest-count]')).toHaveText('1 of 6 guests');

		await panel.getByRole('button', { name: 'New link' }).click();
		await expect(panel.getByText('The current link stops working. People already in the party stay.')).toBeVisible();
		await panel.locator('label.option', { hasText: '1 hour' }).click();
		await expect(panel.getByRole('radio', { name: '1 hour' })).toBeChecked();
		await panel.getByRole('button', { name: 'Make new link' }).click();
		const newUrl = await panel.getByLabel('Link to share').inputValue();
		expect(newUrl).not.toBe(created.guestUrl);

		// The old link admits nobody, with one generic message; current guests stay.
		await old.page.goto(created.guestUrl);
		await expect(old.page.getByRole('heading', { level: 1, name: 'Join this party' })).toBeVisible();
		await old.page.getByLabel('Your name').fill('Late');
		await old.page.getByRole('button', { name: 'Join this party' }).click();
		await expect(old.page.getByRole('heading', { level: 1, name: 'This link isn’t working' })).toBeVisible();
		await expect(inside.page.getByRole('heading', { level: 1, name: 'Rotating room' })).toBeVisible();
		await joinAsGuest(fresh.page, newUrl, 'Fran');
		await expect(panel.locator('[data-guest-count]')).toHaveText('2 of 6 guests');

		// Making the room private removes the guests and stops the link.
		await panel.getByRole('button', { name: 'Done' }).click();
		await panel.getByRole('button', { name: 'Turn off link' }).click();
		await expect(panel.getByText(/People without an account will be removed now/)).toBeVisible();
		await panel.getByRole('button', { name: 'Turn off link', exact: true }).last().click();
		await expect(panel.locator('[data-guest-status]')).toContainText('Only the party link works right now');
		await expect(inside.page.getByRole('heading', { level: 1, name: 'The host made this party private' })).toBeVisible();
		await expect(fresh.page.getByRole('heading', { level: 1, name: 'The host made this party private' })).toBeVisible();
		await expect(inside.page.locator('[data-guest-end="private"]')).toBeVisible();

		// And public again with a new link (the acknowledgement is required).
		await panel.getByRole('button', { name: 'Create link' }).click();
		await expect(panel.getByRole('button', { name: 'Create link', exact: true })).toBeDisabled();
		await panel
			.getByRole('checkbox', {
				name: /private gathering of people I know. I won’t post this link publicly. I’m responsible for the music I share./
			})
			.check();
		await panel.getByRole('button', { name: 'Create link', exact: true }).click();
		const again = await panel.getByLabel('Link to share').inputValue();
		expect(again).toMatch(/#pg_/);
		await expect(panel.locator('[data-guest-status]')).toContainText('Anyone with the link can join');
	} finally {
		await closeAll(host, old.ctx, fresh.ctx, inside.ctx);
	}
});

test('an expired link is shown to the host and a room ending reaches guests', async ({ browser, baseURL }) => {
	const host = await openHost(browser, baseURL);
	const guest = await newGuest(browser, baseURL);
	try {
		const created = await createGuestRoom(host, 'Short room');
		await host.page.clock.install({ time: new Date() });
		await host.page.goto(`/party?room=${created.roomId}`);
		await host.page.getByRole('button', { name: 'Invite', exact: true }).click();
		const panel = host.page.locator('[data-guest-panel]');
		await expect(panel.locator('[data-guest-status]')).toContainText('Anyone with the link can join');
		// 3 hours later the 2 hour link has passed its expiry.
		await host.page.clock.fastForward('03:00:00');
		await expect(panel.locator('[data-guest-status]')).toContainText('This link has expired');

		await joinAsGuest(guest.page, created.guestUrl, 'Ola');
		const response = await host.ctx.request.delete(`/api/v1/party/rooms/${created.roomId}`, {
			headers: writeHeaders(host),
			data: { revision: (await room(host, created.roomId)).revision }
		});
		expect(response.ok()).toBe(true);
		// The server names this end itself (the stream's `end` frame and a
		// 401 reason of "ended"): an ending is not a private switch, and the
		// guest is told exactly that, with no guessing from freshness.
		await expect(guest.page.getByRole('heading', { level: 1, name: 'The party has ended' })).toBeVisible();
		await expect(guest.page.locator('[data-guest-end="ended"]')).toBeVisible();
		await expect(guest.page.getByRole('heading', { level: 1, name: 'private' })).toHaveCount(0);
	} finally {
		await closeAll(host, guest.ctx);
	}
});

test('an idle guest expiry arrives as its own end reason', async ({ browser, baseURL }) => {
	const host = await openHost(browser, baseURL);
	const guest = await newGuest(browser, baseURL);
	try {
		const created = await createGuestRoom(host, 'Idle room');
		await joinAsGuest(guest.page, created.guestUrl, 'Uma');
		// There is no fixture hook for the server's 10-minute idle clock, so
		// the reload's stream carries the exact frame the server sends when
		// a guest idles out. The client must finish with that wording.
		await guest.page.route('**/guest/events', (route) =>
			route.fulfill({
				status: 200,
				headers: { 'Content-Type': 'text/event-stream', 'Cache-Control': 'no-cache' },
				body: 'event: end\ndata: {"reason":"idle"}\n\n'
			})
		);
		await guest.page.reload();
		await expect(
			guest.page.getByRole('heading', { level: 1, name: 'You were away for a while' })
		).toBeVisible();
		await expect(guest.page.locator('[data-guest-end="idle"]')).toBeVisible();
	} finally {
		await closeAll(host, guest.ctx);
	}
});

test('a stream dropped with no end frame and a session the server no longer knows ends generically', async ({
	browser,
	baseURL
}) => {
	const host = await openHost(browser, baseURL);
	const guest = await newGuest(browser, baseURL);
	try {
		const created = await createGuestRoom(host, 'Restart room');
		// While `gone` is false both routes pass through, so the join, reload
		// and stream are the real fixture's. Flipping it simulates the fresh
		// process after a restart: event connects are refused and the guest
		// snapshot answers the 401 with no reason an unknown cookie gets.
		let gone = false;
		await guest.page.route('**/guest/events', (route) =>
			gone ? route.abort('connectionfailed') : route.continue()
		);
		await guest.page.route(
			new RegExp(`/api/v1/party/rooms/${created.roomId}/guest$`),
			(route) =>
				gone
					? route.fulfill({
							status: 401,
							contentType: 'application/json',
							body: JSON.stringify({
								error: {
									code: 'guest_session_expired',
									message: 'This guest session has ended.',
									retryable: false
								}
							})
						})
					: route.continue()
		);
		await joinAsGuest(guest.page, created.guestUrl, 'Vic');
		await guest.page.reload();
		await expect(guest.page.getByRole('heading', { level: 1, name: 'Restart room' })).toBeVisible();

		gone = true;
		// Returning to the tab is the probe: the snapshot read names the loss.
		await guest.page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')));
		await expect(guest.page.getByRole('heading', { level: 1, name: 'Your session ended' })).toBeVisible();
		await expect(guest.page.locator('[data-guest-end="expired"]')).toBeVisible();
	} finally {
		await closeAll(host, guest.ctx);
	}
});

test('a party that cannot be created says why in the lobby', async ({ browser, baseURL }) => {
	const host = await openHost(browser, baseURL);
	try {
		await host.page.route('**/api/v1/party/rooms', (route) =>
			route.request().method() === 'POST'
				? route.fulfill({
						status: 409,
						contentType: 'application/json',
						body: JSON.stringify({ error: { code: 'guest_unavailable', message: 'Guest links are not enabled.' } })
					})
				: route.continue()
		);
		await host.page.goto('/party');
		await host.page.getByRole('button', { name: 'Start a party', exact: true }).click();
		await expect(host.page.getByRole('alert')).toHaveText('Guest links are not enabled.');
		// Nothing was created, and the form is still there to try again.
		await expect(host.page.getByRole('button', { name: 'Start a party', exact: true })).toBeEnabled();
	} finally {
		await closeAll(host);
	}
});

// ---- Guest landing states ----------------------------------------------------

test('landing states: names, taken names, full rooms, rate limits, dead links and private rooms', async ({
	browser,
	baseURL
}) => {
	const host = await openHost(browser, baseURL);
	const first = await newGuest(browser, baseURL);
	const second = await newGuest(browser, baseURL);
	const extra: BrowserContext[] = [];
	try {
		const created = await createGuestRoom(host, 'Busy room');
		await joinAsGuest(first.page, created.guestUrl, 'Sam');

		await second.page.goto(created.guestUrl);
		const name = second.page.getByLabel('Your name');
		const join = second.page.getByRole('button', { name: 'Join this party' });
		await expect(name).toHaveCSS('font-size', '16px');

		// Client-side validation names the problem and keeps the link usable.
		await join.click();
		await expect(second.page.getByRole('alert')).toHaveText('Enter a name.');
		await name.fill('Host');
		await join.click();
		await expect(second.page.getByRole('alert')).toHaveText('Pick a different name.');
		await name.fill('a<b>');
		await join.click();
		await expect(second.page.getByRole('alert')).toHaveText('Use plain letters and numbers.');
		await expect(name).toHaveAttribute('aria-invalid', 'true');

		// A taken name is a field error from the server, not a dead end.
		await name.fill('sam');
		await join.click();
		await expect(second.page.getByRole('alert')).toContainText('That name is taken');
		await expect(name).toBeFocused();

		// A 429 holds the button back and says how long.
		await second.page.route('**/guest/join', (route) =>
			route.fulfill({
				status: 429,
				headers: { 'Retry-After': '2', 'Content-Type': 'application/json' },
				body: JSON.stringify({ error: { code: 'rate_limited', message: 'Too many attempts.' } })
			})
		);
		await name.fill('Alex');
		await join.click();
		await expect(second.page.getByRole('alert')).toContainText('Too many tries. Wait 2 seconds and try again.');
		await expect(join).toBeDisabled();
		await expect(join).toBeEnabled({ timeout: 6000 });
		await second.page.unroute('**/guest/join');

		// A full room (6 guests) is its own state, then the link joins once there is space.
		for (let index = 0; index < 5; index += 1) {
			const ctx = await browser.newContext({ baseURL });
			extra.push(ctx);
			const joined = await ctx.request.post(`/api/v1/party/rooms/${created.roomId}/guest/join`, {
				headers: { Origin: new URL(baseURL ?? '').origin },
				data: { invite: created.guestInvite, name: `Guest ${index + 1}` }
			});
			expect(joined.ok()).toBe(true);
		}
		await join.click();
		await expect(second.page.getByRole('heading', { level: 1, name: 'The party is full' })).toBeVisible();
		await second.page.getByRole('button', { name: 'Try again' }).click();
		await expect(second.page.getByLabel('Your name')).toBeVisible();

		// A dead link is one generic message whatever is wrong with it.
		const dead = await newGuest(browser, baseURL);
		extra.push(dead.ctx);
		await dead.page.goto(`/party?room=${created.roomId}&guest=1#pg_${'x'.repeat(43)}`);
		await dead.page.getByLabel('Your name').fill('Zed');
		await dead.page.getByRole('button', { name: 'Join this party' }).click();
		await expect(dead.page.getByRole('heading', { level: 1, name: 'This link isn’t working' })).toBeVisible();
		const unknown = await newGuest(browser, baseURL);
		extra.push(unknown.ctx);
		await unknown.page.goto(`/party?room=room_unknown&guest=1#pg_${'y'.repeat(43)}`);
		await unknown.page.getByLabel('Your name').fill('Zed');
		await unknown.page.getByRole('button', { name: 'Join this party' }).click();
		await expect(unknown.page.getByRole('heading', { level: 1, name: 'This link isn’t working' })).toBeVisible();
		// The same page text, so nothing says which kind of dead it was.
		expect(await dead.page.locator('[data-guest-end]').innerText()).toBe(
			await unknown.page.locator('[data-guest-end]').innerText()
		);
		// A link without its secret (copied incompletely, or reloaded after the
		// secret left the bar) asks to be opened again. That is a fact about this
		// page, not about the room, so it reveals nothing.
		const bare = await newGuest(browser, baseURL);
		extra.push(bare.ctx);
		await bare.page.goto(`/party?room=${created.roomId}&guest=1`);
		await expect(bare.page.getByRole('heading', { level: 1, name: 'Open the link again' })).toBeVisible();
		await expect(bare.page.getByText('This link needs to be opened again from the host.')).toBeVisible();

		// A private room refuses guests with the same generic message.
		const privateRoom = await host.ctx.request.post('/api/v1/party/rooms', {
			headers: writeHeaders(host),
			data: { name: 'Private only' }
		});
		expect(privateRoom.status()).toBe(201);
		const privateId = (await privateRoom.json()).room.id as string;
		host.rooms.push(privateId);
		const off = await newGuest(browser, baseURL);
		extra.push(off.ctx);
		await off.page.goto(`/party?room=${privateId}&guest=1#pg_${'z'.repeat(43)}`);
		await off.page.getByLabel('Your name').fill('Zed');
		await off.page.getByRole('button', { name: 'Join this party' }).click();
		await expect(off.page.getByRole('heading', { level: 1, name: 'This link isn’t working' })).toBeVisible();

		// A server that can't be reached offers a retry that keeps the link.
		const flaky = await newGuest(browser, baseURL);
		extra.push(flaky.ctx);
		let blocked = true;
		await flaky.page.route('**/guest/session', (route) =>
			blocked ? route.abort('connectionfailed') : route.continue()
		);
		await flaky.page.goto(created.guestUrl);
		await expect(flaky.page.getByRole('heading', { level: 1, name: 'Can’t reach the party' })).toBeVisible();
		blocked = false;
		await flaky.page.getByRole('button', { name: 'Try again' }).click();
		await expect(flaky.page.getByLabel('Your name')).toBeVisible();
	} finally {
		await closeAll(host, first.ctx, second.ctx, ...extra);
	}
});

test('a guest can leave, reload back into the party, and never reaches the member app', async ({
	browser,
	baseURL
}) => {
	const host = await openHost(browser, baseURL);
	const guest = await newGuest(browser, baseURL);
	try {
		const created = await createGuestRoom(host, 'Reload room');
		await joinAsGuest(guest.page, created.guestUrl, 'Mo');
		const roomUrl = guest.page.url();
		expect(new URL(roomUrl).hash).toBe('');

		// A reload has no fragment; the guest cookie brings the seat back.
		await guest.page.reload();
		await expect(guest.page.getByRole('heading', { level: 1, name: 'Reload room' })).toBeVisible();
		await expect(guest.page.locator('.person', { hasText: 'Mo' }).getByText('You')).toBeVisible();

		// A guest has no Jellyfin session: a member route leads to sign-in, not to data.
		await guest.page.goto('/library/albums');
		await expect(guest.page).toHaveURL(/\/setup/);
		await guest.page.goto(roomUrl);
		await expect(guest.page.getByRole('heading', { level: 1, name: 'Reload room' })).toBeVisible();

		await guest.page.getByRole('button', { name: 'Leave party' }).click();
		await expect(guest.page.getByText('Leave this party?')).toBeVisible();
		await guest.page.getByRole('button', { name: 'Stay' }).click();
		await expect(guest.page.getByRole('heading', { level: 1, name: 'Reload room' })).toBeVisible();
		await guest.page.getByRole('button', { name: 'Leave party' }).click();
		await guest.page.getByRole('button', { name: 'Leave party' }).last().click();
		await expect(guest.page.getByRole('heading', { level: 1, name: 'You left this party' })).toBeVisible();
		await expect.poll(async () => (await room(host, created.roomId)).members.length).toBe(1);
		await guest.page.reload();
		await expect(guest.page.getByRole('heading', { level: 1, name: 'Open the link again' })).toBeVisible();
	} finally {
		await closeAll(host, guest.ctx);
	}
});

test('a signed-in member who opens a public link joins as a member, after confirming', async ({
	browser,
	baseURL
}) => {
	const host = await openHost(browser, baseURL, 'demo-a');
	const member = await openHost(browser, baseURL, 'demo-b');
	try {
		const created = await createGuestRoom(host, 'Both ways');
		const first = (await addTrack(host, created.roomId, 'trk-101')).entries[0];
		await play(host, created.roomId, first.id, true);
		await member.page.goto(created.guestUrl);
		// The member app takes over with its own shell and a confirm card;
		// nothing joins silently, and the secret is out of the address bar.
		await expect(member.page.getByRole('heading', { level: 1, name: 'Join this party' })).toBeVisible();
		await expect.poll(() => new URL(member.page.url()).hash).toBe('');
		expect(member.page.url()).not.toContain('pg_');
		await expect(member.page.locator('.app-nav')).toBeVisible();
		await expect(member.page.locator('audio')).toBeAttached();
		await member.page.getByRole('button', { name: 'Join this party' }).click();
		await expect(member.page.getByRole('heading', { level: 1, name: 'Both ways' })).toBeVisible();
		// A member of a public room has their own Listen control.
		await expect(member.page.getByRole('button', { name: 'Listen on this device' })).toBeVisible();
		const snap = await room(host, created.roomId);
		const me = snap.members.find(
			(item: { kind?: string; name?: string }) => item.kind === 'member' && item.name !== 'Demo A'
		);
		expect(me, 'the member joined as a member').toBeTruthy();

		// Pasting a public link into the member Party page confirms the same way.
		const second = await createGuestRoom(host, 'Pasted public');
		const pasted = await openHost(browser, baseURL, 'demo-b');
		try {
			await pasted.page.goto('/party');
			await pasted.page.getByLabel('Invite link').fill(second.guestUrl);
			await pasted.page.getByRole('button', { name: 'Open invite' }).click();
			await expect(pasted.page.getByRole('heading', { level: 1, name: 'Join this party' })).toBeVisible();
			await pasted.page.getByRole('button', { name: 'Join this party' }).click();
			await expect(pasted.page.getByRole('heading', { level: 1, name: 'Pasted public' })).toBeVisible();
		} finally {
			await closeAll(pasted);
		}
	} finally {
		await closeAll(host, member);
	}
});

test('a guest who loses the connection sees it, and catches up when it returns', async ({ browser, baseURL }) => {
	const host = await openHost(browser, baseURL);
	const guest = await newGuest(browser, baseURL);
	try {
		const created = await createGuestRoom(host, 'Flaky room');
		await joinAsGuest(guest.page, created.guestUrl, 'Lou');
		await expect(guest.page.locator('.connection')).toContainText('listening');

		await guest.ctx.setOffline(true);
		await expect(guest.page.getByText('You’re offline. The party will update when you reconnect.')).toBeVisible();
		await expect(guest.page.locator('.connection')).toContainText('Offline');

		// The room moves on while the guest is away.
		const entry = (await addTrack(host, created.roomId, 'trk-101')).entries[0];
		await play(host, created.roomId, entry.id, true);

		await guest.ctx.setOffline(false);
		await expect(guest.page.locator('[data-guest-title]')).toHaveText(entry.track.title, { timeout: 20_000 });
		await expect(guest.page.locator('.connection')).toContainText('listening');
		await expect(guest.page.getByText('Reconnecting to the party…')).toHaveCount(0);
	} finally {
		await closeAll(host, guest.ctx);
	}
});

test('online dots follow guests through presence events without a read for every change', async ({
	browser,
	baseURL
}) => {
	const host = await openHost(browser, baseURL);
	const guest = await newGuest(browser, baseURL);
	try {
		const created = await createGuestRoom(host, 'Presence room');
		const reads: number[] = [];
		host.page.on('request', (request) => {
			const url = new URL(request.url());
			if (request.method() === 'GET' && url.pathname === `/api/v1/party/rooms/${created.roomId}`) {
				reads.push(Date.now());
			}
		});
		await host.page.goto(`/party?room=${created.roomId}`);
		await expect(host.page.getByRole('heading', { level: 2, name: 'People' })).toBeVisible();
		await joinAsGuest(guest.page, created.guestUrl, 'Pia');
		const row = host.page.locator('.member', { hasText: 'Pia' });
		await expect(row.locator('.presence')).toHaveText('Here');

		// The guest goes away: presence flips without any room edit.
		const guestUrl = guest.page.url();
		await guest.page.close();
		await expect(row.locator('.presence')).toHaveText(/Last seen/, { timeout: 20_000 });

		// Reconnecting many times produces a handful of reads, not one per change.
		const before = reads.length;
		for (let round = 0; round < 6; round += 1) {
			const page = await guest.ctx.newPage();
			await page.goto(guestUrl);
			await expect(page.getByRole('heading', { level: 1, name: 'Presence room' })).toBeVisible();
			await page.close();
		}
		const again = await guest.ctx.newPage();
		await again.goto(guestUrl);
		await expect(row.locator('.presence')).toHaveText('Here', { timeout: 20_000 });
		expect(reads.length - before).toBeLessThanOrEqual(10);
	} finally {
		await closeAll(host, guest.ctx);
	}
});

test('a guest whose stream keeps being refused still learns it was removed', async ({ browser, baseURL }) => {
	const host = await openHost(browser, baseURL);
	const guest = await newGuest(browser, baseURL);
	try {
		const created = await createGuestRoom(host, 'Hammered room');
		await joinAsGuest(guest.page, created.guestUrl, 'Bo');
		let attempts = 0;
		await guest.page.route('**/guest/events', (route) => {
			attempts += 1;
			return attempts <= 6 ? route.abort('connectionfailed') : route.continue();
		});
		await guest.page.reload();
		await expect(guest.page.getByRole('heading', { level: 1, name: 'Hammered room' })).toBeVisible();
		await expect.poll(() => attempts).toBeGreaterThanOrEqual(2);

		// Removal needs no revision, and reaches the guest through its reads even
		// while the stream is down.
		const snapshot = await room(host, created.roomId);
		const bo = snapshot.members.find((member: { kind?: string }) => member.kind === 'guest');
		const removed = await host.ctx.request.delete(
			`/api/v1/party/rooms/${created.roomId}/members/${bo.id}`,
			{ headers: writeHeaders(host) }
		);
		expect(removed.status()).toBe(204);
		await expect(guest.page.getByRole('heading', { level: 1, name: 'You were removed' })).toBeVisible({
			timeout: 20_000
		});
		// The client reopens by itself, slowly: nowhere near a request per tick.
		expect(attempts).toBeLessThanOrEqual(12);
	} finally {
		await closeAll(host, guest.ctx);
	}
});

test('names are bidi-isolated and the host can confirm removing a right-to-left guest', async ({
	browser,
	baseURL
}) => {
	const host = await openHost(browser, baseURL);
	const guest = await newGuest(browser, baseURL);
	try {
		const created = await createGuestRoom(host, 'Bidi room');
		await joinAsGuest(guest.page, created.guestUrl, 'أحمد');
		await expect(guest.page.locator('.person bdi', { hasText: 'أحمد' })).toBeVisible();
		await host.page.goto(`/party?room=${created.roomId}`);
		const row = host.page.locator('.member', { hasText: 'أحمد' });
		await expect(row.locator('bdi')).toHaveText('أحمد');
		await row.getByRole('button', { name: 'Remove', exact: true }).click();
		await expect(host.page.locator('.confirm bdi')).toHaveText('أحمد');
		// The accessible name isolates the stranger's text so it cannot reorder the sentence.
		await expect(host.page.locator('.confirm[role="group"]')).toHaveAttribute(
			'aria-label',
			'Confirm removing \u2068أحمد\u2069'
		);
	} finally {
		await closeAll(host, guest.ctx);
	}
});

// ---- Secrets and isolation ---------------------------------------------------

function guestRoomId(url: string): string {
	return new URL(url).searchParams.get('room') ?? '';
}

test('the invite never leaves memory: not the URL, storage, logs, referrers, or any request but the join body', async ({
	browser,
	baseURL
}) => {
	const host = await openHost(browser, baseURL);
	const guest = await newGuest(browser, baseURL);
	try {
		const created = await createGuestRoom(host, 'Secret room');
		const secret = created.guestInvite;
		const requests: PwRequest[] = [];
		const logs: string[] = [];
		guest.page.on('request', (request) => requests.push(request));
		guest.page.on('console', (message) => logs.push(message.text()));
		guest.page.on('pageerror', (error) => logs.push(String(error)));

		await guest.page.goto(created.guestUrl);
		await expect(guest.page.getByRole('heading', { level: 1, name: 'Join this party' })).toBeVisible();

		// Stripped from the bar and from this history entry as soon as the page runs.
		await expect.poll(() => new URL(guest.page.url()).hash).toBe('');
		expect(guest.page.url()).not.toContain(secret);
		expect(await guest.page.evaluate(() => JSON.stringify(history.state ?? null))).not.toContain(secret);
		expect(await guest.page.evaluate(() => history.length)).toBeLessThanOrEqual(2);

		await guest.page.getByLabel('Your name').fill('Ivy');
		await guest.page.getByRole('button', { name: 'Join this party' }).click();
		await expect(guest.page.getByRole('heading', { level: 1, name: 'Secret room' })).toBeVisible();
		await expect(guest.page.locator('[data-guest-now]')).toBeVisible();

		const joins = requests.filter((request) => request.url().endsWith('/guest/join'));
		expect(joins).toHaveLength(1);
		expect(joins[0].method()).toBe('POST');
		expect(JSON.parse(joins[0].postData() ?? '{}')).toEqual({ invite: secret, name: 'Ivy' });
		for (const request of requests) {
			expect(request.url(), 'request URL').not.toContain(secret);
			expect(request.url(), 'request URL').not.toContain(encodeURIComponent(secret));
			const headers = await request.allHeaders();
			for (const [key, value] of Object.entries(headers)) {
				expect(`${key}: ${value}`, 'request header').not.toContain(secret);
			}
			if (request !== joins[0]) expect(request.postData() ?? '', 'request body').not.toContain(secret);
			// No request ever carries a referrer that could hold the page's secret.
			expect(headers.referer ?? '').not.toContain('pg_');
		}

		// Nothing stores it, and the page stores nothing that belongs to the member app.
		const stored = await guest.page.evaluate(async () => {
			const databases = 'databases' in indexedDB ? await indexedDB.databases() : [];
			const cacheKeys = await caches.keys();
			const cacheUrls: string[] = [];
			for (const key of cacheKeys) {
				const cache = await caches.open(key);
				for (const entry of await cache.keys()) cacheUrls.push(entry.url);
			}
			const registrations = await navigator.serviceWorker.getRegistrations();
			return {
				local: Object.fromEntries(Object.entries(localStorage)),
				session: Object.fromEntries(Object.entries(sessionStorage)),
				cookie: document.cookie,
				databases: databases.map((database) => database.name),
				cacheKeys,
				cacheUrls,
				registrations: registrations.length,
				html: document.documentElement.outerHTML,
				entries: performance.getEntries().map((entry) => entry.name)
			};
		});
		expect(JSON.stringify(stored.local)).not.toContain(secret);
		expect(JSON.stringify(stored.session)).not.toContain(secret);
		expect(JSON.stringify(stored.local)).not.toMatch(/account|device|queue|player|download|party/i);
		expect(stored.cookie).toBe('');
		expect(stored.databases).toEqual([]);
		expect(stored.cacheKeys).toEqual([]);
		expect(stored.registrations).toBe(0);
		expect(stored.html).not.toContain(secret);
		// The browser's own navigation record keeps the URL it was opened with. It
		// is readable only by this page's scripts, never sent anywhere, and cannot
		// be edited, so it is the one place the first address survives.
		const navigation = await guest.page.evaluate(
			() => performance.getEntriesByType('navigation').map((entry) => entry.name)
		);
		for (const name of stored.entries) {
			if (navigation.includes(name)) continue;
			expect(name).not.toContain(secret);
		}
		for (const line of logs) expect(line).not.toContain(secret);
	} finally {
		await closeAll(host, guest.ctx);
	}
});

test('a guest page only ever calls the guest API and plays through guest audio', async ({ browser, baseURL }) => {
	const host = await openHost(browser, baseURL);
	const guest = await newGuest(browser, baseURL);
	try {
		const created = await createGuestRoom(host, 'Narrow room');
		const entry = (await addTrack(host, created.roomId, 'trk-101')).entries[0];
		await play(host, created.roomId, entry.id, true);
		const calls: string[] = [];
		guest.page.on('request', (request) => {
			const url = new URL(request.url());
			if (url.pathname.startsWith('/api/')) calls.push(`${request.method()} ${url.pathname}`);
		});
		await joinAsGuest(guest.page, created.guestUrl, 'Kit');
		await expect(guest.page.locator('[data-guest-title]')).toHaveText(entry.track.title);
		// Another change makes the guest read the snapshot again over the stream.
		await addTrack(host, created.roomId, 'trk-102');
		await expect(guest.page.getByRole('listitem').filter({ hasText: 'Kit' })).toBeVisible();
		await expect.poll(() => calls.filter((call) => call.endsWith(`/guest`)).length).toBeGreaterThan(1);

		const base = `/api/v1/party/rooms/${created.roomId}/guest`;
		// The one member-route read on a guest page: learns only whether a
		// Jellyfin session exists, so a signed-in visitor joins as a member.
		// Everything else is a guest route of this room: snapshot, session,
		// join, events, and the guest audio negotiation/stream for entries.
		const allowed = (call: string): boolean =>
			call === 'GET /api/v1/auth/state' ||
			call === 'GET /api/v1/party/guest/identity' ||
			call === `GET ${base}` ||
			call === `GET ${base}/session` ||
			call === `POST ${base}/join` ||
			call === `GET ${base}/events` ||
			new RegExp(`^GET ${base}/entries/[^/]+/(audio|stream)$`).test(call) ||
			new RegExp(`^HEAD ${base}/entries/[^/]+/(audio|stream)$`).test(call);
		for (const call of calls) expect(allowed(call), call).toBe(true);
		// Listening starts at the join (its negotiation is a guest route);
		// no media element other than the guest's own may exist.
		expect(await guest.page.locator('[data-guest-audio]').count()).toBe(1);
		expect(await guest.page.locator('video').count()).toBe(0);
		for (const call of calls) expect(call).not.toContain('trk-');
		expect(await guest.page.locator('img').count()).toBe(0);
		// The tab did not open the member app's local databases either.
		expect(
			await guest.page.evaluate(async () =>
				'databases' in indexedDB ? (await indexedDB.databases()).length : 0
			)
		).toBe(0);
	} finally {
		await closeAll(host, guest.ctx);
	}
});

// ---- Accessibility ----------------------------------------------------------

test('guest pages have one landmark and heading, a sensible focus order, and polite live updates', async ({
	browser,
	baseURL
}) => {
	const host = await openHost(browser, baseURL);
	const guest = await newGuest(browser, baseURL);
	try {
		const created = await createGuestRoom(host, 'Accessible room');
		const page = guest.page;
		await page.goto(created.guestUrl);
		await expect(page.getByRole('heading', { level: 1, name: 'Join this party' })).toBeVisible();
		await expect(page.locator('main')).toHaveCount(1);
		await expect(page.getByRole('heading', { level: 1 })).toHaveCount(1);
		await expect(page.locator('html')).toHaveAttribute('lang', 'en');

		// The page opens with focus on its heading, like every route; from there the
		// one field and the one action are all that is tabbable.
		await expect(page.getByRole('heading', { level: 1, name: 'Join this party' })).toBeFocused();
		const order: string[] = [];
		for (let step = 0; step < 3; step += 1) {
			await page.keyboard.press('Tab');
			order.push(
				await page.evaluate(() => {
					const node = document.activeElement as HTMLElement | null;
					if (!node || node === document.body) return 'none';
					return `${node.tagName.toLowerCase()}:${node.textContent?.trim().slice(0, 20) || node.getAttribute('autocomplete') || ''}`;
				})
			);
		}
		expect(order[0]).toBe('input:nickname');
		expect(order[1]).toBe('button:Join this party');
		expect(order[2]).toBe('none');
		await page.keyboard.press('Shift+Tab');
		await page.keyboard.press('Shift+Tab');
		await page.keyboard.press('Shift+Tab');
		await expect(page.getByRole('link', { name: 'Skip to content' })).toBeFocused();

		await page.getByLabel('Your name').fill('Ada');
		await page.getByRole('button', { name: 'Join this party' }).click();
		await expect(page.getByRole('heading', { level: 1, name: 'Accessible room' })).toBeFocused();

		// Track changes are announced once, politely, never every second.
		const live = page.locator('[role="status"][aria-live="polite"][aria-atomic="true"]');
		await expect(live).toHaveText('Nothing is playing.');
		const entry = (await addTrack(host, created.roomId, 'trk-101')).entries[0];
		await play(host, created.roomId, entry.id, true);
		await expect(live).toContainText(`Now playing: ${entry.track.title}`);
		await expect(page.locator('main')).toHaveCount(1);
		for (const button of await page.getByRole('button').all()) {
			expect((await button.innerText()).trim() || (await button.getAttribute('aria-label')) || '').not.toBe('');
		}

		// A new screen takes focus: the heading of the end state.
		const room = await (await host.ctx.request.get(`/api/v1/party/rooms/${created.roomId}`)).json();
		const ada = room.members.find((member: { kind?: string }) => member.kind === 'guest');
		await host.ctx.request.delete(`/api/v1/party/rooms/${created.roomId}/members/${ada.id}`, {
			headers: writeHeaders(host),
			data: { revision: room.revision }
		});
		await expect(page.getByRole('heading', { level: 1, name: 'You were removed' })).toBeFocused();
		await expect(page.getByRole('alert')).toContainText('You can’t rejoin from this browser.');
	} finally {
		await closeAll(host, guest.ctx);
	}
});

// ---- Layout -----------------------------------------------------------------

const WIDTHS = [320, 390, 768, 1024, 1440];

async function expectTargets(page: Page, label: string): Promise<void> {
	const short = await page.evaluate(() => {
		const bad: string[] = [];
		const nodes = document.querySelectorAll<HTMLElement>(
			'main button, main a[href], main input:not([type=radio]):not([type=checkbox]), main [role=switch], main label.option span, main label.ack'
		);
		for (const node of nodes) {
			const box = node.getBoundingClientRect();
			if (box.width === 0 || box.height === 0) continue;
			if (box.height < 43.5) bad.push(`${node.tagName.toLowerCase()} "${(node.textContent || node.getAttribute('aria-label') || '').trim().slice(0, 30)}" ${Math.round(box.height)}px`);
		}
		return bad;
	});
	expect(short, `${label}: targets under 44px`).toEqual([]);
}

test('guest screens breathe: no overflow, 44px targets, stable geometry from 320 to 1440 and at 200% text', async ({
	browser,
	baseURL
}) => {
	const host = await openHost(browser, baseURL);
	const long = 'a.very.long.guest.name.without.breaks';
	try {
		const created = await createGuestRoom(host, 'A listening room with a rather long nam');
		await addTrack(host, created.roomId, 'trk-101');
		await addTrack(host, created.roomId, 'trk-102');
		const entries = (await room(host, created.roomId)).entries;
		await play(host, created.roomId, entries[0].id, true);

		for (const width of WIDTHS) {
			for (const scale of width === 320 ? [100, 200] : [100]) {
				const guest = await newGuest(browser, baseURL, { width, height: 800 });
				const label = `${width}px @${scale}%`;
				try {
					if (scale === 200) {
						await guest.page.addInitScript(() => {
							const style = document.createElement('style');
							style.textContent = 'html{font-size:200% !important}';
							document.addEventListener('DOMContentLoaded', () => document.head.append(style));
						});
					}
					await guest.page.goto(created.guestUrl);
					await expect(guest.page.getByRole('heading', { level: 1, name: 'Join this party' })).toBeVisible();
					await expectNoHorizontalOverflow(guest.page, `${label} landing`);
					await expectTargets(guest.page, `${label} landing`);

					await guest.page.getByLabel('Your name').fill(`${long}-${width}`.slice(0, 24));
					await guest.page.getByRole('button', { name: 'Join this party' }).click();
					await expect(guest.page.getByRole('heading', { level: 2, name: 'Now playing' })).toBeVisible();
					await expectNoHorizontalOverflow(guest.page, `${label} room`);
					await expectTargets(guest.page, `${label} room`);

					// Geometry: the card and the queue never move when the song changes.
					// Measure only once the stream is live: until then the
					// reconnecting banner is up, and its collapse on connect
					// (not the song change) is what would move the queue.
					await expect(guest.page.locator('.live-word')).toHaveCount(0);
					const before = await guest.page.locator('.queue-section').boundingBox();
					await play(host, created.roomId, entries[1].id, true);
					await expect(guest.page.locator('[data-guest-title]')).toHaveText(entries[1].track.title);
					await expect(guest.page.locator('.live-word')).toHaveCount(0);
					const after = await guest.page.locator('.queue-section').boundingBox();
					expect(Math.abs((after?.y ?? 0) - (before?.y ?? 0)), `${label} queue shift`).toBeLessThanOrEqual(1);
					await play(host, created.roomId, entries[0].id, true);

					// The content frame keeps a gutter on both sides of the page.
					const frame = await guest.page.locator('.guest-page').boundingBox();
					expect(frame?.x ?? 0, `${label} left gutter`).toBeGreaterThanOrEqual(8);
					expect((frame?.x ?? 0) + (frame?.width ?? 0), `${label} right gutter`).toBeLessThanOrEqual(width - 8);

					await guest.page.getByRole('button', { name: 'Leave party' }).click();
					await expectTargets(guest.page, `${label} leave`);
					await guest.page.getByRole('button', { name: 'Leave party' }).last().click();
					await expect(guest.page.getByRole('heading', { level: 1, name: 'You left this party' })).toBeVisible();
					await expectNoHorizontalOverflow(guest.page, `${label} end`);
					await expectTargets(guest.page, `${label} end`);
				} finally {
					await guest.ctx.close();
				}
			}
		}
	} finally {
		await closeAll(host);
	}
});

test('the host guest panel and the create options breathe at every width', async ({ browser, baseURL }) => {
	for (const width of WIDTHS) {
		const host = await openHost(browser, baseURL, 'demo-a', { width, height: 900 });
		const label = `${width}px`;
		try {
			await host.page.goto('/party');
			await expectNoHorizontalOverflow(host.page, `${label} create`);
			await expectTargets(host.page, `${label} create`);
			await startParty(host.page, 'Wide enough', { guest: true });
			await expect(host.page.locator('[data-guest-link-card]')).toBeVisible();
			await expectNoHorizontalOverflow(host.page, `${label} panel`);
			await expectTargets(host.page, `${label} panel`);
			await host.page.getByRole('button', { name: 'Done' }).click();
			await host.page
				.locator('[data-guest-panel]')
				.getByRole('button', { name: 'New link' })
				.click();
			await expectNoHorizontalOverflow(host.page, `${label} rotate`);
			await expectTargets(host.page, `${label} rotate`);
		} finally {
			await closeAll(host);
		}
	}
});

test('guest screens add no layout shift while the room updates', async ({ browser, baseURL }) => {
	const host = await openHost(browser, baseURL);
	const guest = await newGuest(browser, baseURL);
	try {
		const created = await createGuestRoom(host, 'Steady room');
		await guest.page.addInitScript(() => {
			const w = window as unknown as {
				__cls: number;
				__shifts: { value: number; sources: string[] }[];
			};
			w.__cls = 0;
			w.__shifts = [];
			const label = (node: Node | null): string => {
				if (!(node instanceof Element)) return String(node?.nodeName ?? 'unknown');
				const cls = typeof node.className === 'string' ? node.className.trim().split(/\s+/)[0] : '';
				return `${node.tagName.toLowerCase()}${node.id ? `#${node.id}` : ''}${cls ? `.${cls}` : ''}`;
			};
			new PerformanceObserver((list) => {
				for (const entry of list.getEntries() as unknown as Array<{
					value: number;
					hadRecentInput: boolean;
					sources?: { node: Node | null }[];
				}>) {
					if (entry.hadRecentInput) continue;
					w.__cls += entry.value;
					w.__shifts.push({
						value: entry.value,
						sources: (entry.sources ?? []).map((source) => label(source.node))
					});
				}
			}).observe({ type: 'layout-shift', buffered: true });
		});
		await joinAsGuest(guest.page, created.guestUrl, 'Ray');
		const first = (await addTrack(host, created.roomId, 'trk-101')).entries[0];
		const second = (await addTrack(host, created.roomId, 'trk-102')).entries[1];
		await play(host, created.roomId, first.id, true);
		await expect(guest.page.locator('[data-guest-title]')).toHaveText(first.track.title);
		// Measure only the room update below, once the stream is live: until
		// then the reconnecting banner is up, and its collapse on connect
		// (plus the queue filling and the progress row appearing) is content
		// arriving, not the song change moving settled content. Those
		// arrivals landing inside or outside the 500 ms input-exclusion
		// window after the join click made the old from-landing total flaky.
		await expect(guest.page.locator('.live-word')).toHaveCount(0);
		await expect(guest.page.locator('.queue-row')).toHaveCount(2);
		await guest.page.evaluate(() => {
			const w = window as unknown as { __cls: number; __shifts: unknown[] };
			w.__cls = 0;
			w.__shifts = [];
		});
		const before = await guest.page.locator('.queue-section').boundingBox();
		await play(host, created.roomId, second.id, true);
		await expect(guest.page.locator('[data-guest-title]')).toHaveText(second.track.title);
		await expect(guest.page.locator('.live-word')).toHaveCount(0);
		await guest.page.waitForTimeout(600);
		const after = await guest.page.locator('.queue-section').boundingBox();
		expect(Math.abs((after?.y ?? 0) - (before?.y ?? 0)), 'queue shift on song change').toBeLessThanOrEqual(1);
		const measured = await guest.page.evaluate(() => {
			const w = window as unknown as { __cls: number; __shifts: { value: number; sources: string[] }[] };
			return { __cls: w.__cls, __shifts: w.__shifts };
		});
		expect(measured.__cls, JSON.stringify(measured.__shifts)).toBeLessThanOrEqual(0.02);
	} finally {
		await closeAll(host, guest.ctx);
	}
});

// ---- Appearance and motion ----------------------------------------------------

test('guest screens follow the saved Day and Night setting and reduced motion', async ({ browser, baseURL }) => {
	const host = await openHost(browser, baseURL);
	try {
		const created = await createGuestRoom(host, 'Palette room');
		for (const scheme of ['light', 'dark'] as const) {
			const ctx = await browser.newContext({ baseURL, colorScheme: scheme, reducedMotion: 'reduce' });
			const page = await ctx.newPage();
			try {
				await page.goto(created.guestUrl);
				await expect(page.getByRole('heading', { level: 1, name: 'Join this party' })).toBeVisible();
				const colors = await page.evaluate(() => {
					const style = getComputedStyle(document.body);
					return { bg: style.backgroundColor, ink: style.color };
				});
				expect(colors.bg, scheme).not.toBe(colors.ink);
				// Guests are System+Mono: the canvas follows the device scheme.
				expect(colors.bg, scheme).toBe(scheme === 'light' ? 'rgb(244, 244, 244)' : 'rgb(20, 20, 20)');
				await expect(page.locator('html')).toHaveAttribute('data-theme-mode', 'system');
				await expect(page.locator('html')).toHaveAttribute('data-palette', 'mono');
				// Reduced motion removes the route transition.
				expect(await page.locator('.page-frame').evaluate((node) => getComputedStyle(node).animationName)).toBe('none');
			} finally {
				await ctx.close();
			}
		}
	} finally {
		await closeAll(host);
	}
});


// ---- Security review follow-ups ----------------------------------------------

function inviteOf(guestUrl: string): string {
	return new URL(guestUrl).hash;
}

test('a mangled guest link is still a guest link, and the secret never stays in the address bar', async ({
	browser,
	baseURL
}) => {
	const host = await openHost(browser, baseURL);
	const extra: BrowserContext[] = [];
	try {
		const created = await createGuestRoom(host, 'Mangled room');
		const hash = inviteOf(created.guestUrl);
		const id = created.roomId;

		// guest=%31 and a trailing slash are the same link a chat app may produce.
		for (const path of [
			`/party?room=${id}&guest=%31${hash}`,
			`/party/?room=${id}&guest=1${hash}`
		]) {
			const guest = await newGuest(browser, baseURL);
			extra.push(guest.ctx);
			await guest.page.goto(path);
			await expect(guest.page.getByRole('heading', { level: 1, name: 'Join this party' })).toBeVisible();
			expect(guest.page.url(), path).not.toContain('pg_');
			expect(await guest.page.evaluate(() => location.hash), path).toBe('');
			await expect(guest.page.locator('#music-boot')).toHaveCount(0);
			await guest.page.getByLabel('Your name').fill(path.includes('%31') ? 'Pct' : 'Slash');
			await guest.page.getByRole('button', { name: 'Join this party' }).click();
			await expect(guest.page.getByRole('heading', { level: 1, name: 'Mangled room' })).toBeVisible();
		}

		// Two guest values are not a guest link. The secret still leaves the bar
		// at once, is not kept, and the member app (which needs a sign-in) opens.
		const odd = await newGuest(browser, baseURL);
		extra.push(odd.ctx);
		await odd.page.goto(`/party?room=${id}&guest=0&guest=1${hash}`);
		await expect(odd.page.locator('.guest-shell')).toHaveCount(0);
		await expect(odd.page.getByRole('heading', { level: 1, name: /Sign in/ })).toBeVisible();
		// Not a guest link, so the secret is dropped rather than stashed for anyone.
		expect(await odd.page.evaluate(() => '__musicGuestInvite' in window)).toBe(false);
		expect(odd.page.url()).not.toContain('pg_');

		// A guest invite on any party address leaves the bar, whatever the query says.
		const bare = await newGuest(browser, baseURL);
		extra.push(bare.ctx);
		await bare.page.goto(`/party${hash}`);
		expect(bare.page.url()).not.toContain('pg_');
		expect(await bare.page.evaluate(() => location.hash)).toBe('');
	} finally {
		await closeAll(host, ...extra);
	}
});

test('reloading before joining asks the guest to open the link again, calmly', async ({ browser, baseURL }) => {
	const host = await openHost(browser, baseURL);
	const guest = await newGuest(browser, baseURL);
	try {
		const created = await createGuestRoom(host, 'Reload first');
		await guest.page.goto(created.guestUrl);
		await expect(guest.page.getByRole('heading', { level: 1, name: 'Join this party' })).toBeVisible();
		await guest.page.reload();
		const heading = guest.page.getByRole('heading', { level: 1, name: 'Open the link again' });
		await expect(heading).toBeVisible();
		await expect(guest.page.getByText('This link needs to be opened again from the host.')).toBeVisible();
		// No action that would lead into the member app: the only link is the skip link.
		const hrefs = await guest.page.getByRole('link').evaluateAll((nodes) =>
			nodes.map((node) => node.getAttribute('href'))
		);
		for (const href of hrefs) expect(href).toBe('#main-content');
		expect(guest.page.url()).not.toContain('pg_');
		// Opening the original link again works.
		await guest.page.goto(created.guestUrl);
		await expect(guest.page.getByRole('heading', { level: 1, name: 'Join this party' })).toBeVisible();
	} finally {
		await closeAll(host, guest.ctx);
	}
});

test('a refused stream waits out Retry-After, and tab focus does not multiply reads', async ({
	browser,
	baseURL
}) => {
	const host = await openHost(browser, baseURL);
	const guest = await newGuest(browser, baseURL);
	try {
		const created = await createGuestRoom(host, 'Busy room');
		await joinAsGuest(guest.page, created.guestUrl, 'Ana');

		const streams: number[] = [];
		const refused: number[] = [];
		let snapshots = 0;
		// Refuse the first snapshot read after the stream drops, whenever that
		// is: counting reads from route setup is fragile, because a presence
		// refresh from before the reload can consume the first count and get
		// the recovery read refused instead.
		let streamRefused = false;
		let refusalSent = false;
		await guest.page.route('**/guest/events', (route) => {
			streams.push(Date.now());
			streamRefused = true;
			return route.fulfill({
				status: 429,
				headers: { 'Retry-After': '4', 'Content-Type': 'application/json' },
				body: JSON.stringify({ error: { code: 'rate_limited', message: 'Slow down.' } })
			});
		});
		await guest.page.route(new RegExp(`/api/v1/party/rooms/${created.roomId}/guest$`), (route) => {
			snapshots += 1;
			// The read that recovers the seat passes. The one after the stream
			// drops is refused with a hold; later ones pass.
			if (streamRefused && !refusalSent) {
				refusalSent = true;
				refused.push(Date.now());
				return route.fulfill({
					status: 429,
					headers: { 'Retry-After': '4', 'Content-Type': 'application/json' },
					body: JSON.stringify({ error: { code: 'rate_limited', message: 'Slow down.' } })
				});
			}
			return route.continue();
		});
		await guest.page.reload();
		await expect(guest.page.getByRole('heading', { level: 1, name: 'Busy room' })).toBeVisible();
		await expect.poll(() => refused.length, { timeout: 15_000 }).toBe(1);
		await guest.page.waitForTimeout(8000);
		const hold = refused[0];
		// While the server said to wait, the page made no new stream attempt.
		const inside = streams.filter((at) => at > hold + 300 && at < hold + 3500);
		expect(inside, 'stream attempts during the Retry-After hold').toEqual([]);
		// And it is nowhere near a request per second overall.
		expect(streams.length).toBeGreaterThanOrEqual(2);
		expect(streams.length).toBeLessThanOrEqual(6);

		// Coming back to the tab again and again costs at most one more read.
		await guest.page.unroute('**/guest/events');
		await guest.page.waitForTimeout(1800);
		const before = snapshots;
		await guest.page.evaluate(() => {
			for (let i = 0; i < 25; i += 1) document.dispatchEvent(new Event('visibilitychange'));
		});
		await guest.page.waitForTimeout(600);
		expect(snapshots - before).toBeLessThanOrEqual(2);
	} finally {
		await closeAll(host, guest.ctx);
	}
});

test('a stream that cannot be reached for ten minutes stops and offers Retry', async ({ browser, baseURL }) => {
	const host = await openHost(browser, baseURL);
	const guest = await newGuest(browser, baseURL);
	try {
		const created = await createGuestRoom(host, 'Long outage');
		// Fake time must be in place before the page starts, or its timers are real.
		await guest.page.clock.install();
		await joinAsGuest(guest.page, created.guestUrl, 'Ola');
		await guest.page.route('**/guest/events', (route) => route.fulfill({ status: 503, body: '' }));
		let reads = 0;
		await guest.page.route(new RegExp(`/api/v1/party/rooms/${created.roomId}/guest$`), (route) => {
			reads += 1;
			return route.fulfill({
				status: 503,
				headers: { 'Content-Type': 'application/json' },
				body: JSON.stringify({ error: { code: 'unavailable', message: 'Down.' } })
			});
		});
		// A visibility change starts the failing run; then walk the clock forward.
		await guest.page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')));
		const heading = guest.page.getByRole('heading', { level: 1, name: 'Can’t reach the party' });
		for (let minute = 0; minute < 14; minute += 1) {
			if (await heading.isVisible()) break;
			await guest.page.clock.runFor(60_000);
			await guest.page.waitForTimeout(150);
		}
		await expect(heading).toBeVisible();
		const settled = reads;
		await guest.page.clock.runFor(5 * 60_000);
		await guest.page.waitForTimeout(300);
		expect(reads, 'no more reads once it gave up').toBe(settled);
		await expect(guest.page.getByRole('button', { name: 'Try again' })).toBeVisible();
	} finally {
		await closeAll(host, guest.ctx);
	}
});

test('the host’s one-time link goes away when its view closes, when it expires, and warns about a wrong address', async ({
	browser,
	baseURL
}) => {
	const host = await openHost(browser, baseURL);
	try {
		await host.page.clock.install();
		await startParty(host.page, 'Fleeting link', { guest: true, lifetime: '15 min' });
		const card = host.page.locator('[data-guest-link-card]');
		await expect(card).toBeVisible();
		expect(await card.getByLabel('Link to share').inputValue()).toContain('pg_');

		// Leaving the Party view drops the secret; coming back does not show it.
		await host.page.keyboard.press('Escape');
		await host.page.getByRole('link', { name: 'Library' }).first().click();
		await expect(host.page).toHaveURL(/\/library/);
		await host.page.goBack();
		await expect(host.page.getByRole('heading', { level: 1, name: 'Fleeting link' })).toBeVisible();
		await expect(host.page.locator('[data-guest-link-card]')).toHaveCount(0);
		await host.page.getByRole('button', { name: 'Invite', exact: true }).click();
		await expect(host.page.getByText('The link is shown once. Create a new link to share it again.')).toBeVisible();

		// A new link is shown again, and disappears at its expiry without a click.
		const panel = host.page.locator('[data-guest-panel]');
		await panel.getByRole('button', { name: 'New link' }).click();
		await panel.getByRole('radio', { name: '15 min' }).check({ force: true });
		await panel.getByRole('button', { name: 'Make new link' }).click();
		await expect(host.page.locator('[data-guest-link-card]')).toBeVisible();
		await host.page.clock.runFor('16:00');
		await expect(host.page.locator('[data-guest-link-card]')).toHaveCount(0);
	} finally {
		await closeAll(host);
	}
});

test('the host is told when the server’s link points at another address', async ({ browser, baseURL }) => {
	const host = await openHost(browser, baseURL);
	try {
		// The guest link now comes from turning it on in the Invite sheet.
		await host.page.route('**/api/v1/party/rooms/*/guest', async (route) => {
			if (route.request().method() !== 'POST') return route.continue();
			const response = await route.fetch();
			const body = await response.json();
			const original = new URL(body.guestUrl);
			body.guestUrl = `https://party.example${original.pathname}${original.search}${original.hash}`;
			return route.fulfill({ response, json: body });
		});
		await startParty(host.page, 'Wrong address', { guest: true });
		const note = host.page.locator('[data-guest-link-note]');
		await expect(note).toBeVisible();
		await expect(note).toContainText('party.example');
		await expect(host.page.getByLabel('Link to share')).toHaveValue(/^https:\/\/party\.example\/party\?room=/);
		const id = new URL(host.page.url()).searchParams.get('room');
		if (id) host.rooms.push(id);
	} finally {
		await closeAll(host);
	}
});

test('a stranger’s room name cannot reorder the tab title or an accessible name', async ({ browser, baseURL }) => {
	const host = await openHost(browser, baseURL);
	const guest = await newGuest(browser, baseURL);
	try {
		const name = 'שלום חברים';
		const created = await createGuestRoom(host, name);
		await joinAsGuest(guest.page, created.guestUrl, 'Dee');
		await expect(guest.page.getByRole('heading', { level: 1, name })).toBeVisible();
		await expect.poll(() => guest.page.title()).toBe(`\u2068${name}\u2069 · Buzz`);

		await host.page.goto(`/party?room=${created.roomId}`);
		await expect(host.page.getByRole('heading', { level: 1, name })).toBeVisible();
		await expect.poll(() => host.page.title()).toBe(`\u2068${name}\u2069 · Party · Buzz`);
	} finally {
		await closeAll(host, guest.ctx);
	}
});
