import {
	expect,
	test,
	type Browser,
	type BrowserContext,
	type Locator,
	type Page
} from '@playwright/test';
import {
	e2ePassword,
	e2eSecondPassword,
	e2eSecondUsername,
	e2eUsername,
	isComposed
} from './e2e-env.ts';

test.skip(!isComposed, 'Requires the composed Go Party API and its fixture Jellyfin.');

/** A host row keeps Select visible; Move and Remove sit behind its More button. */
async function openRowMore(row: Locator, title: string): Promise<void> {
	const more = row.getByRole('button', { name: `More actions for ${title}` });
	if ((await more.getAttribute('aria-expanded')) !== 'true') await more.click();
}

interface PartyMember {
	id: string;
	name: string;
	host: boolean;
	online: boolean;
}

interface PartyEntry {
	id: string;
	addedBy: string | null;
	addedByName: string | null;
	track: { id: string; title: string } | null;
}

interface PartySnapshot {
	id: string;
	name: string;
	revision: number;
	host: boolean;
	you: string;
	members: PartyMember[];
	settings: { membersCanAdd: boolean; guestAudio: boolean };
	limits: { members: number; entries: number };
	entries: PartyEntry[];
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
	password: string,
	viewport = { width: 1280, height: 900 },
	initScript?: () => void
): Promise<Session> {
	if (!baseURL) throw new Error('Composed base URL is required.');
	const origin = new URL(baseURL).origin;
	const ctx = await browser.newContext({ baseURL, viewport });
	await ctx.addInitScript(() => {
		// Desktop Chromium has no usable Web Share sheet; keep the copy fallback.
		Object.defineProperty(navigator, 'share', { configurable: true, value: undefined });
	});
	if (initScript) await ctx.addInitScript(initScript);
	sequence += 1;
	const label = username.replace(/[^A-Za-z0-9]+/g, '');
	const login = await ctx.request.post('/api/v1/auth/password', {
		headers: { Origin: origin },
		data: {
			username,
			password,
			deviceId: `party-composed-${label}-${sequence}-${Date.now().toString(36)}`
		}
	});
	expect(login.ok(), `sign in ${username}`).toBe(true);
	const state = (await (await ctx.request.get('/api/v1/auth/state')).json()) as {
		csrfToken: string;
	};
	return { ctx, page: await ctx.newPage(), origin, csrf: state.csrfToken };
}

function writeHeaders(session: Session): Record<string, string> {
	return { Origin: session.origin, 'X-CSRF-Token': session.csrf };
}

async function getRoom(session: Session, roomId: string): Promise<PartySnapshot> {
	const response = await session.ctx.request.get(`/api/v1/party/rooms/${roomId}`);
	expect(response.ok()).toBe(true);
	return (await response.json()) as PartySnapshot;
}

async function createRoom(
	session: Session,
	name?: string
): Promise<{ room: PartySnapshot; invite: string }> {
	const response = await session.ctx.request.post('/api/v1/party/rooms', {
		headers: writeHeaders(session),
		data: name ? { name } : {}
	});
	expect(response.status()).toBe(201);
	return (await response.json()) as { room: PartySnapshot; invite: string };
}

async function joinRoom(
	session: Session,
	roomId: string,
	invite: string
): Promise<PartySnapshot> {
	const response = await session.ctx.request.post(`/api/v1/party/rooms/${roomId}/join`, {
		headers: writeHeaders(session),
		data: { invite }
	});
	expect(response.ok()).toBe(true);
	return (await response.json()) as PartySnapshot;
}

async function addTrack(session: Session, roomId: string, trackId: string): Promise<PartySnapshot> {
	const room = await getRoom(session, roomId);
	const response = await session.ctx.request.post(`/api/v1/party/rooms/${roomId}/queue`, {
		headers: writeHeaders(session),
		data: { trackId, revision: room.revision }
	});
	expect(response.ok()).toBe(true);
	return (await response.json()) as PartySnapshot;
}

async function selectEntry(
	session: Session,
	roomId: string,
	entryId: string,
	playing: boolean,
	positionMs: number,
	audioFormats?: string[]
): Promise<PartySnapshot> {
	const room = await getRoom(session, roomId);
	const response = await session.ctx.request.put(`/api/v1/party/rooms/${roomId}/playback`, {
		headers: writeHeaders(session),
		data: { entryId, playing, positionMs, revision: room.revision, audioFormats }
	});
	expect(response.ok()).toBe(true);
	return (await response.json()) as PartySnapshot;
}

async function closeRoom(session: Session, roomId: string): Promise<void> {
	try {
		await session.ctx.request.delete(`/api/v1/party/rooms/${roomId}`, {
			headers: writeHeaders(session)
		});
	} catch {
		// Cleanup only; a failed or already-ended room must not mask the assertion.
	}
}

function inviteUrl(session: Session, roomId: string, invite: string): string {
	return `${session.origin}/party?room=${roomId}#${encodeURIComponent(invite)}`;
}

function roomIdFromUrl(page: Page): string {
	const id = new URL(page.url()).searchParams.get('room');
	if (!id) throw new Error(`No room id in ${page.url()}`);
	return id;
}

async function revealInvite(page: Page): Promise<string> {
	await page.evaluate(() => {
		Object.defineProperty(navigator, 'clipboard', {
			configurable: true,
			value: { writeText: () => Promise.reject(new Error('denied')) }
		});
	});
	if (!(await page.getByRole('dialog').isVisible().catch(() => false))) {
		await page.getByRole('button', { name: 'Invite', exact: true }).click();
	}
	const copy = page.getByRole('button', { name: 'Copy link', exact: true });
	await expect(copy).toBeVisible();
	await copy.click();
	const field = page.getByLabel('Copy this invite link');
	await expect(field).toBeVisible();
	const href = await field.inputValue();
	const url = new URL(href);
	expect(url.pathname).toBe('/party');
	const invite = decodeURIComponent(url.hash.slice(1));
	expect(invite).not.toBe('');
	await page.keyboard.press('Escape');
	return invite;
}

async function openRoomPage(session: Session, roomId: string, name: string): Promise<void> {
	await session.page.goto(`/party?room=${roomId}`);
	await expect(session.page.getByRole('heading', { name: 'Queue' })).toBeVisible();
	await expect(session.page.getByRole('heading', { level: 1, name })).toBeVisible();
	await expect(session.page.locator('.connection')).toContainText('listening');
}

/**
 * Presence registration bumps the room revision. Wait for the page to show
 * every open member as here before a room write so the write is not rejected
 * by a presence-only conflict that the event stream has not delivered yet.
 */
async function expectEveryoneHere(page: Page): Promise<void> {
	await expect(page.locator('.member .presence.away')).toHaveCount(0);
}

async function joinThroughInvite(session: Session, roomId: string, invite: string): Promise<void> {
	await session.page.goto(inviteUrl(session, roomId, invite));
	await expect(session.page.getByRole('button', { name: 'Join this party' })).toBeVisible();
	await session.page.getByRole('button', { name: 'Join this party' }).click();
	await expect(session.page.getByRole('heading', { name: 'Queue' })).toBeVisible();
	await expect(session.page.locator('.connection')).toContainText('listening');
}

async function searchAndAdd(page: Page, title: string): Promise<void> {
	const toggle = page.getByRole('button', { name: 'Add songs' }).first();
	if ((await toggle.getAttribute('aria-expanded')) !== 'true') await toggle.click();
	await page.getByPlaceholder('Search your library').fill(title);
	await page.getByRole('button', { name: 'Search', exact: true }).click();
	const add = page.getByRole('button', { name: `Add ${title} to the party` });
	await expect(add).toBeVisible();
	await expect(add).toBeEnabled();
	await add.click();
	await expect(page.locator('.queue-row', { hasText: title })).toBeVisible();
}

async function audioState(page: Page): Promise<{ src: string | null; paused: boolean }> {
	return page.evaluate(() => {
		const audio = document.querySelector('audio');
		if (!audio) throw new Error('audio element missing');
		return { src: audio.getAttribute('src'), paused: audio.paused };
	});
}

async function openSettings(page: Page): Promise<void> {
	const dialog = page.getByRole('dialog');
	if (await dialog.isVisible().catch(() => false)) return;
	await page.getByRole('button', { name: 'Party settings' }).click();
	await expect(page.getByRole('heading', { name: 'Party settings' })).toBeVisible();
}

async function closeSettings(page: Page): Promise<void> {
	await page.keyboard.press('Escape');
}

test('composed: lobby create, invite join, hidden-track redaction, gating, queue edits', async ({
	browser,
	baseURL
}) => {
	const host = await openSession(browser, baseURL, e2eUsername, e2ePassword);
	const member = await openSession(browser, baseURL, e2eSecondUsername, e2eSecondPassword, {
		width: 390,
		height: 844
	});
	let roomId = '';
	try {
		await host.page.goto('/party');
		await expect(host.page.getByRole('heading', { level: 1, name: 'Party' })).toBeVisible();
		await host.page.getByLabel('Party name').fill('Composed kitchen');
		await host.page.getByRole('button', { name: 'Start a party', exact: true }).click();
		await expect(host.page.getByRole('heading', { level: 1, name: 'Composed kitchen' })).toBeVisible();
		await expect(host.page.locator('dialog[open]').getByRole('heading', { name: 'Invite' })).toBeVisible();
		await host.page.keyboard.press('Escape');
		await expect(host.page.locator('dialog[open]')).toHaveCount(0);
		await expect(host.page).toHaveURL(/\/party\?room=/);
		roomId = roomIdFromUrl(host.page);
		await expect(host.page.locator('.connection')).toContainText('You’re in');
		await expect(host.page.locator('.connection')).toContainText('listening');

		// The create body name is accepted and trimmed by the real server.
		const created = await getRoom(host, roomId);
		expect(created.name).toBe('Composed kitchen');
		expect(created.host).toBe(true);
		expect(created.members).toHaveLength(1);
		expect(created.members[0]).toMatchObject({ name: e2eUsername, host: true, online: true });

		const members = host.page.locator('.members-section');
		await expect(members.locator('.member')).toHaveCount(1);
		await expect(members).toContainText(e2eUsername);
		await expect(members).toContainText('You');
		await expect(members).toContainText('Host');
		await expect(members).toContainText('Here');

		const invite = await revealInvite(host.page);
		await member.page.goto(inviteUrl(member, roomId, invite));
		await expect(member.page.getByText(`Join this party as ${e2eSecondUsername}.`)).toBeVisible();
		await expect(member.page.getByRole('heading', { level: 1, name: 'Join this party' })).toBeVisible();
		await member.page.getByRole('button', { name: 'Join this party' }).click();
		await expect(member.page.getByRole('heading', { name: 'Queue' })).toBeVisible();
		await expect(member.page).toHaveURL(`${member.origin}/party?room=${roomId}`);
		await expect(member.page.locator('.connection')).toContainText('You’re in');
		await expect(member.page.locator('.connection')).toContainText('listening');

		await expect(members.locator('.member')).toHaveCount(2);
		await expect(members).toContainText(`${e2eSecondUsername}`);
		await expect(members).toContainText('2 of 8');
		for (const name of [e2eUsername, e2eSecondUsername]) {
			await expect(members.locator('.member', { hasText: name })).toContainText('Here');
		}
		await expect(
			member.page.locator('.members-section .member', { hasText: e2eSecondUsername })
		).toContainText('You');

		// The host adds a track hidden from Demo B, then a visible one.
		await searchAndAdd(host.page, 'Circuit Bloom');
		await searchAndAdd(host.page, 'Glass Meridian');

		// Demo B searches their own visible library and adds a song.
		await searchAndAdd(member.page, 'Cinder Path');
		await expect(member.page.locator('.queue-row', { hasText: 'Cinder Path' })).toContainText(
			`Added by ${e2eSecondUsername}`
		);

		// Hidden-track redaction is per account, not per room.
		const memberView = await getRoom(member, roomId);
		const hidden = memberView.entries.find((entry) => entry.addedByName === e2eUsername);
		expect(hidden?.track).toBeNull();
		const hostView = await getRoom(host, roomId);
		expect(hostView.entries.find((entry) => entry.id === hidden?.id)?.track?.id).toBe('trk-121');
		await expect(member.page.locator('.queue-row', { hasText: 'Unavailable song' })).toBeVisible();
		await expect(member.page.getByText('Circuit Bloom')).toHaveCount(0);
		await member.page.getByRole('button', { name: 'Add songs' }).first().click();
		await member.page.getByPlaceholder('Search your library').fill('Circuit Bloom');
		await member.page.getByRole('button', { name: 'Search', exact: true }).click();
		await expect(member.page.getByText(/results? for/)).toBeVisible();
		await expect(
			member.page.getByRole('button', { name: 'Add Circuit Bloom to the party' })
		).toHaveCount(0);

		// Only the host can stop members adding; the API enforces it too.
		await openSettings(host.page);
		const addSwitch = host.page.getByRole('switch', { name: 'Members can add songs' });
		await expect(addSwitch).toHaveAttribute('aria-checked', 'true');
		await addSwitch.click();
		await expect(addSwitch).toHaveAttribute('aria-checked', 'false');
		await expect(member.page.getByRole('button', { name: 'Add songs' }).first()).toHaveCount(0);
		await expect(member.page.getByPlaceholder('Search your library')).toHaveCount(0);
		const before = await getRoom(member, roomId);
		const refused = await member.ctx.request.post(`/api/v1/party/rooms/${roomId}/queue`, {
			headers: writeHeaders(member),
			data: { trackId: 'trk-102', revision: before.revision }
		});
		expect(refused.status()).toBe(403);
		expect((await refused.json()).error.code).toBe('forbidden');
		await addSwitch.click();
		await expect(addSwitch).toHaveAttribute('aria-checked', 'true');
		await closeSettings(host.page);
		await member.page.getByRole('button', { name: 'Add songs' }).first().click();
		await expect(member.page.getByPlaceholder('Search your library')).toBeVisible();
		const memberNow = await getRoom(member, roomId);
		const deniedHidden = await member.ctx.request.post(
			`/api/v1/party/rooms/${roomId}/queue`,
			{
				headers: writeHeaders(member),
				data: { trackId: 'trk-121', revision: memberNow.revision }
			}
		);
		expect(deniedHidden.status()).toBe(404);
		expect((await deniedHidden.json()).error.code).toBe('not_found');

		// A member removes their own entry, and the host follows.
		const ownRow = member.page.locator('.queue-row', { hasText: 'Cinder Path' });
		await ownRow.getByRole('button', { name: 'Remove Cinder Path from the party' }).click();
		await expect(member.page.locator('.queue-row', { hasText: 'Cinder Path' })).toHaveCount(0);
		await expect(host.page.locator('.queue-row', { hasText: 'Cinder Path' })).toHaveCount(0);

		// The host removes another member's entry.
		await searchAndAdd(member.page, 'Cinder Path');
		const hostCinder = host.page.locator('.queue-row', { hasText: 'Cinder Path' });
		await expect(hostCinder).toBeVisible();
		await openRowMore(hostCinder, 'Cinder Path');
		await hostCinder
			.getByRole('button', { name: 'Remove Cinder Path from the party' })
			.click();
		await expect(member.page.locator('.queue-row', { hasText: 'Cinder Path' })).toHaveCount(0);

		// Reorder across the queue; both members see the same order.
		await searchAndAdd(host.page, 'Paper Orbit');
		const paperRow = host.page.locator('.queue-row', { hasText: 'Paper Orbit' });
		await openRowMore(paperRow, 'Paper Orbit');
		await paperRow.getByRole('button', { name: 'Move Paper Orbit up' }).click();
		await expect(host.page.locator('.queue-title').nth(1)).toContainText('Paper Orbit');
		await expect(member.page.locator('.queue-title').nth(1)).toContainText('Paper Orbit');

		// The host removes the hidden entry; Demo B loses its placeholder.
		const bloomRow = host.page.locator('.queue-row', { hasText: 'Circuit Bloom' });
		await openRowMore(bloomRow, 'Circuit Bloom');
		await bloomRow.getByRole('button', { name: 'Remove Circuit Bloom from the party' }).click();
		await expect(member.page.locator('.queue-row', { hasText: 'Unavailable song' })).toHaveCount(0);

		// Rename reaches every member through the event stream.
		await openSettings(host.page);
		await host.page.getByRole('button', { name: 'Rename', exact: true }).click();
		await host.page.getByLabel('Party name').fill('Composed session');
		await host.page.getByRole('button', { name: 'Save', exact: true }).click();
		await expect(host.page.getByRole('heading', { level: 1, name: 'Composed session' })).toBeVisible();
		await expect(member.page.getByRole('heading', { level: 1, name: 'Composed session' })).toBeVisible();
	} finally {
		if (roomId) await closeRoom(host, roomId);
		await host.ctx.close();
		await member.ctx.close();
	}
});

test('composed: host playback, member Listen, chip, hidden current track, offline recovery, room end', async ({
	browser,
	baseURL
}) => {
	const host = await openSession(browser, baseURL, e2eUsername, e2ePassword);
	const member = await openSession(browser, baseURL, e2eSecondUsername, e2eSecondPassword, {
		width: 390,
		height: 844
	});
	let roomId = '';
	try {
		const created = await createRoom(host, 'Composed audio');
		roomId = created.room.id;
		await joinRoom(member, roomId, created.invite);
		let room = await addTrack(host, roomId, 'trk-101');
		room = await addTrack(host, roomId, 'trk-102');
		await addTrack(host, roomId, 'trk-121');

		await openRoomPage(host, roomId, 'Composed audio');
		await openRoomPage(member, roomId, 'Composed audio');
		await expectEveryoneHere(host.page);

		await host.page.getByRole('button', { name: 'Select Glass Meridian', exact: true }).click();
		await expect(host.page.getByRole('button', { name: 'Play party', exact: true })).toBeEnabled();
		await host.page.getByRole('button', { name: 'Play party', exact: true }).click();
		await expect(host.page.locator('.current .track-title')).toHaveText('Glass Meridian');
		await expect(host.page.getByRole('button', { name: 'Pause party', exact: true })).toBeVisible();
		await expect(member.page.locator('.current .track-title')).toHaveText('Glass Meridian');

		// Room audio is opt-in and uses the dedicated room stream.
		await expect(member.page.locator('.listen [role="status"]')).toHaveText('Not listening');
		expect((await audioState(member.page)).src).toBeNull();
		await member.page.getByRole('button', { name: 'Listen on this device', exact: true }).click();
		await expect(member.page.locator('.listen [role="status"]')).toHaveText('Listening');
		await expect.poll(async () => (await audioState(member.page)).paused).toBe(false);
		await expect
			.poll(async () => (await audioState(member.page)).src ?? '')
			.toContain(`/api/v1/party/rooms/${roomId}/entries/`);
		await expect
			.poll(() =>
				member.page.locator('audio').evaluate((audio: HTMLAudioElement) => audio.currentTime)
			)
			.toBeGreaterThan(1);

		// The chip keeps the room session and audio across SPA navigation.
		await member.page
			.getByRole('navigation', { name: 'Main' })
			.getByRole('link', { name: 'Home', exact: true })
			.click();
		await expect(member.page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
		const chip = member.page.getByRole('link', { name: /^In a party/ });
		await expect(chip).toBeVisible();
		await expect(chip).toContainText('Composed audio');
		await expect(chip).toContainText('Listening');
		expect((await audioState(member.page)).paused).toBe(false);
		await chip.click();
		await expect(member.page.getByRole('heading', { name: 'Queue' })).toBeVisible();
		await expect(chip).toHaveCount(0);
		expect((await audioState(member.page)).paused).toBe(false);

		// Host pause and resume reach the listener.
		await host.page.getByRole('button', { name: 'Pause party', exact: true }).click();
		await expect(member.page.locator('.listen [role="status"]')).toHaveText('Paused.');
		await expect.poll(async () => (await audioState(member.page)).paused).toBe(true);
		await host.page.getByRole('button', { name: 'Play party', exact: true }).click();
		await expect(member.page.locator('.listen [role="status"]')).toHaveText('Listening');

		// Next advances the shared anchor.
		await host.page.getByRole('button', { name: 'Next track', exact: true }).click();
		await expect(host.page.locator('.current .track-title')).toHaveText('Paper Orbit');
		await expect(member.page.locator('.current .track-title')).toHaveText('Paper Orbit');

		// A track hidden from Demo B stays redacted in now playing and audio.
		await host.page.getByRole('button', { name: 'Select Circuit Bloom', exact: true }).click();
		await host.page.getByRole('button', { name: 'Play party', exact: true }).click();
		await expect(host.page.locator('.current .track-title')).toHaveText('Circuit Bloom');
		await expect(member.page.locator('.current .track-title')).toHaveText(
			'This song isn’t in your library'
		);
		await expect(member.page.locator('.listen [role="status"]')).toHaveText(
			'This song isn’t available to your account.'
		);
		await expect.poll(async () => (await audioState(member.page)).src).toBeNull();

		// Return to a visible anchor for the reconnect pass.
		await host.page.getByRole('button', { name: 'Select Paper Orbit', exact: true }).click();
		await host.page.getByRole('button', { name: 'Play party', exact: true }).click();
		await expect(member.page.locator('.current .track-title')).toHaveText('Paper Orbit');

		// Offline pauses and releases room audio; reconnecting keeps the room.
		await member.ctx.setOffline(true);
		await expect(member.page.locator('.connection')).toContainText('Offline');
		await expect(
			member.page.getByText(/You’re offline. The queue is read-only/)
		).toBeVisible();
		await expect.poll(async () => (await audioState(member.page)).paused).toBe(true);
		await expect.poll(async () => (await audioState(member.page)).src).toBeNull();
		await member.ctx.setOffline(false);
		await expect(member.page.locator('.connection')).toContainText('listening', { timeout: 15_000 });
		await member.page.getByRole('button', { name: 'Listen on this device', exact: true }).click();
		await expect(member.page.locator('.listen [role="status"]')).toHaveText('Listening');

		// Writes work again after the event stream reconnects.
		await searchAndAdd(member.page, 'Tidal Notions');
		await expect(host.page.locator('.queue-row', { hasText: 'Tidal Notions' })).toBeVisible();

		// Ending the room clears the member and releases audio.
		await openSettings(host.page);
		await host.page.getByRole('button', { name: 'End party', exact: true }).click();
		await host.page.getByRole('button', { name: 'End party', exact: true }).click();
		await expect(host.page.getByRole('heading', { level: 1, name: 'Party' })).toBeVisible();
		await expect(member.page.getByRole('heading', { level: 1, name: 'Party ended' })).toBeVisible();
		await expect.poll(async () => (await audioState(member.page)).paused).toBe(true);
		await expect.poll(async () => (await audioState(member.page)).src).toBeNull();
		await member.page
			.getByRole('navigation', { name: 'Main' })
			.getByRole('link', { name: 'Home', exact: true })
			.click();
		await expect(member.page.getByRole('link', { name: /^In a party/ })).toHaveCount(0);
	} finally {
		if (roomId) await closeRoom(host, roomId);
		await host.ctx.close();
		await member.ctx.close();
	}
});

test('composed: invite rotation, leave and rejoin, host transfer, removal, and unknown rooms', async ({
	browser,
	baseURL
}) => {
	const host = await openSession(browser, baseURL, e2eUsername, e2ePassword);
	const member = await openSession(browser, baseURL, e2eSecondUsername, e2eSecondPassword);
	let roomId = '';
	try {
		const created = await createRoom(host, 'Composed control');
		roomId = created.room.id;
		await joinRoom(member, roomId, created.invite);
		await openRoomPage(host, roomId, 'Composed control');
		await openRoomPage(member, roomId, 'Composed control');
		await expectEveryoneHere(host.page);

		// Rotate the invite through the UI; the API-created link is now stale.
		await host.page.getByRole('button', { name: 'Invite', exact: true }).click();
		await host.page.getByRole('button', { name: 'Create invite link', exact: true }).click();
		await host.page.getByRole('button', { name: 'New link', exact: true }).click();
		await host.page
			.getByRole('group', { name: 'Confirm a new invite link' })
			.getByRole('button', { name: 'Make new link', exact: true })
			.click();
		const currentInvite = await revealInvite(host.page);
		expect(currentInvite).not.toBe(created.invite);
		await host.page.keyboard.press('Escape');

		// A member can leave and rejoin with the current invite.
		await member.page.getByRole('button', { name: 'Party settings' }).click();
		await member.page.getByRole('button', { name: 'Leave party', exact: true }).click();
		await member.page
			.getByRole('group', { name: 'Confirm leaving the party' })
			.getByRole('button', { name: 'Leave party', exact: true })
			.click();
		await expect(member.page.getByRole('heading', { level: 1, name: 'Party' })).toBeVisible();
		await expect(member.page.getByRole('status')).toContainText('You left this party.');
		await expect(host.page.locator('.members-section')).toContainText('1 of 8');

		// The rotated link no longer admits anyone.
		await member.page.goto(inviteUrl(member, roomId, created.invite));
		await member.page.getByRole('button', { name: 'Join this party' }).click();
		await expect(member.page.getByRole('heading', { level: 1, name: 'Invite unavailable' })).toBeVisible();
		await expect(member.page.getByRole('alert')).toContainText(
			'This invite is invalid or has expired.'
		);

		// Return to the lobby to clear the rejected-link state before the new link.
		await member.page.goto('/party');
		await member.page.goto(inviteUrl(member, roomId, currentInvite));
		await expect(member.page.getByRole('button', { name: 'Join this party' })).toBeVisible();
		await member.page.getByRole('button', { name: 'Join this party' }).click();
		await expect(member.page.getByRole('heading', { name: 'Queue' })).toBeVisible();
		await expect(host.page.locator('.members-section')).toContainText('2 of 8');
		await expectEveryoneHere(host.page);

		// Transfer the host seat to Demo B and back; controls follow the seat.
		const memberRow = host.page.locator('.member', { hasText: e2eSecondUsername });
		await memberRow.getByRole('button', { name: 'Make host', exact: true }).click();
		await host.page
			.getByRole('group', { name: `Confirm hosting ${e2eSecondUsername}` })
			.getByRole('button', { name: 'Make host', exact: true })
			.click();
		// The new host's settings hold the host controls; the old host's only holds Leave.
		await openSettings(member.page);
		await expect(member.page.getByRole('switch', { name: 'Members can add songs' })).toBeVisible();
		await closeSettings(member.page);
		await openSettings(host.page);
		await expect(host.page.getByRole('switch', { name: 'Members can add songs' })).toHaveCount(0);
		await expect(host.page.getByRole('button', { name: 'Leave party' })).toBeVisible();
		await closeSettings(host.page);

		const hostRow = member.page.locator('.member', { hasText: e2eUsername });
		await hostRow.getByRole('button', { name: 'Make host', exact: true }).click();
		await member.page
			.getByRole('group', { name: `Confirm hosting ${e2eUsername}` })
			.getByRole('button', { name: 'Make host', exact: true })
			.click();
		await openSettings(host.page);
		await expect(host.page.getByRole('switch', { name: 'Members can add songs' })).toBeVisible();
		await closeSettings(host.page);

		// A removed session cannot use the current invite to return.
		await host.page
			.locator('.member', { hasText: e2eSecondUsername })
			.getByRole('button', { name: 'Remove', exact: true })
			.click();
		await host.page
			.getByRole('group', { name: `Confirm removing ${e2eSecondUsername}` })
			.getByRole('button', { name: 'Remove', exact: true })
			.click();
		await expect(member.page.getByRole('heading', { level: 1, name: 'Party ended' })).toBeVisible();
		await expect(member.page.getByRole('alert')).toContainText('no longer a member');
		await expect(host.page.locator('.members-section')).toContainText('1 of 8');

		await member.page.goto(inviteUrl(member, roomId, currentInvite));
		await member.page.getByRole('button', { name: 'Join this party' }).click();
		await expect(member.page.getByRole('heading', { level: 1, name: 'Invite unavailable' })).toBeVisible();

		// Ending the room returns the host to the lobby.
		await openSettings(host.page);
		await host.page.getByRole('button', { name: 'End party', exact: true }).click();
		await host.page.getByRole('button', { name: 'End party', exact: true }).click();
		await expect(host.page.getByRole('heading', { level: 1, name: 'Party' })).toBeVisible();

		// An ended or expired room id reaches the same terminal state.
		await host.page.goto('/party?room=room_doesnotexist_123');
		await expect(host.page.getByRole('heading', { level: 1, name: 'Party ended' })).toBeVisible();
		await expect(host.page.getByRole('alert')).toContainText('ended or the invite has expired');
	} finally {
		if (roomId) await closeRoom(host, roomId);
		await host.ctx.close();
		await member.ctx.close();
	}
});

test('composed: a forced-compat member gets a progressive stream and reloads it on seek', async ({
	browser,
	baseURL
}) => {
	const host = await openSession(browser, baseURL, e2eUsername, e2ePassword);
	const member = await openSession(
		browser,
		baseURL,
		e2eSecondUsername,
		e2eSecondPassword,
		{ width: 390, height: 844 },
		() => {
			const original = HTMLMediaElement.prototype.canPlayType;
			HTMLMediaElement.prototype.canPlayType = function (type: string) {
				if (/mpeg|ogg|opus|webm|flac/i.test(type)) return '';
				return original.call(this, type);
			};
		}
	);
	let roomId = '';
	const audioRequests: string[] = [];
	const streamRequests: string[] = [];
	const personalRequests: string[] = [];
	member.page.on('request', (request) => {
		const url = new URL(request.url());
		if (url.pathname.endsWith('/audio')) audioRequests.push(request.url());
		if (url.pathname.endsWith('/stream')) streamRequests.push(request.url());
		if (url.pathname.startsWith('/api/v1/playback/') || url.pathname.startsWith('/api/v1/history/')) {
			personalRequests.push(url.pathname);
		}
	});
	try {
		const created = await createRoom(host, 'Composed conversion');
		roomId = created.room.id;
		await joinRoom(member, roomId, created.invite);
		let room = await addTrack(host, roomId, 'trk-101');
		const entryId = room.entries[0].id;
		room = await selectEntry(host, roomId, entryId, true, 0, ['mp3']);
		await openRoomPage(host, roomId, 'Composed conversion');
		await openRoomPage(member, roomId, 'Composed conversion');

		const planResponse = member.page.waitForResponse(
			(response) => new URL(response.url()).pathname.endsWith('/audio')
		);
		const streamResponse = member.page.waitForResponse(
			(response) => new URL(response.url()).pathname.endsWith('/stream')
		);
		await member.page.getByRole('button', { name: 'Listen on this device', exact: true }).click();
		const plan = (await (await planResponse).json()) as {
			mode: string;
			basePositionMs: number;
		};
		expect(plan.mode).toBe('progressive');
		const headers = (await streamResponse).headers();
		expect(headers['x-party-playback-mode']).toBe('progressive');
		expect(headers['accept-ranges']).toBe('none');
		await expect(member.page.locator('.listen [role="status"]')).toHaveText('Listening');
		await expect
			.poll(() => member.page.locator('audio').evaluate((audio: HTMLAudioElement) => audio.currentTime))
			.toBeGreaterThan(0);

		// A queue-only revision refreshes the snapshot without restarting audio.
		const beforeQueue = audioRequests.length;
		await addTrack(host, roomId, 'trk-102');
		await member.page.waitForTimeout(700);
		expect(audioRequests.length).toBe(beforeQueue);

		// A host seek restarts the progressive stream at the new projection.
		await selectEntry(host, roomId, entryId, true, 30000, ['mp3']);
		await expect
			.poll(() =>
				streamRequests.some((url) => {
					const position = Number(new URL(url).searchParams.get('positionMs'));
					return Number.isFinite(position) && position >= 30000;
				})
			)
			.toBe(true);
		await expect(member.page.locator('.listen [role="status"]')).toHaveText('Listening');
		await expect
			.poll(() => member.page.locator('audio').evaluate((audio: HTMLAudioElement) => audio.paused))
			.toBe(false);
		expect(personalRequests).toEqual([]);
	} finally {
		if (roomId) await closeRoom(host, roomId);
		await host.ctx.close();
		await member.ctx.close();
	}
});
