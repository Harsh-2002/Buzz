import {
	expect,
	test,
	type Browser,
	type BrowserContext,
	type Locator,
	type Page
} from '@playwright/test';
import { isComposed } from './e2e-env.ts';

test.skip(isComposed, 'Requires the fixture Party rooms.');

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

/** A host row keeps Select visible; Move and Remove sit behind its More button. */
async function openRowMore(row: Locator, title: string): Promise<void> {
	const more = row.getByRole('button', { name: `More actions for ${title}` });
	if ((await more.getAttribute('aria-expanded')) !== 'true') await more.click();
}

let sequence = 0;

async function openSession(
	browser: Browser,
	baseURL: string | undefined,
	username: string,
	viewport = { width: 1280, height: 800 }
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
			deviceId: `party-ui-${username}-${sequence}-${Date.now().toString(36)}`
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
	name: string
): Promise<{ room: PartySnapshot; invite: string }> {
	const response = await session.ctx.request.post('/api/v1/party/rooms', {
		headers: writeHeaders(session),
		data: { name }
	});
	expect(response.status()).toBe(201);
	const created = (await response.json()) as { room: PartySnapshot; invite: string };
	if (name && created.room.name !== name) {
		// The create contract does not require the name; apply it like the UI.
		const renamed = await session.ctx.request.put(
			`/api/v1/party/rooms/${created.room.id}/settings`,
			{ headers: writeHeaders(session), data: { name, revision: created.room.revision } }
		);
		expect(renamed.ok()).toBe(true);
		created.room = (await renamed.json()) as PartySnapshot;
	}
	return created;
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

async function addTrack(
	session: Session,
	roomId: string,
	trackId: string
): Promise<PartySnapshot> {
	const room = await getRoom(session, roomId);
	const response = await session.ctx.request.post(`/api/v1/party/rooms/${roomId}/queue`, {
		headers: writeHeaders(session),
		data: { trackId, revision: room.revision }
	});
	expect(response.ok()).toBe(true);
	return (await response.json()) as PartySnapshot;
}

async function setPlayback(
	session: Session,
	roomId: string,
	entryId: string | null,
	playing: boolean,
	positionMs = 0
): Promise<PartySnapshot> {
	const room = await getRoom(session, roomId);
	const response = await session.ctx.request.put(`/api/v1/party/rooms/${roomId}/playback`, {
		headers: writeHeaders(session),
		data: { entryId, playing, positionMs, revision: room.revision }
	});
	expect(response.ok()).toBe(true);
	return (await response.json()) as PartySnapshot;
}

function inviteUrl(session: Session, roomId: string, invite: string): string {
	return `${session.origin}/party?room=${roomId}#${invite}`;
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

async function openRoomPage(session: Session, roomId: string, name?: string): Promise<void> {
	await session.page.goto(`/party?room=${roomId}`);
	await expect(session.page.getByRole('heading', { name: 'Queue' })).toBeVisible();
	if (name) await expect(session.page.getByRole('heading', { level: 1, name })).toBeVisible();
}

/**
 * A member going online bumps the room revision before this page hears about
 * it. That is a real presence change, not a stale write: wait until the page
 * shows every open member as here before a room write, so the write carries
 * the revision the server already holds instead of tripping its conflict path.
 */
async function expectEveryoneHere(session: Session): Promise<void> {
	await expect(session.page.locator('.member .presence.away')).toHaveCount(0);
}

async function joinThroughInvite(session: Session, roomId: string, invite: string): Promise<void> {
	await session.page.goto(inviteUrl(session, roomId, invite));
	await expect(session.page.getByRole('button', { name: 'Join this party' })).toBeVisible();
	await session.page.getByRole('button', { name: 'Join this party' }).click();
	await expect(session.page.getByRole('heading', { name: 'Queue' })).toBeVisible();
	await expect(session.page.locator('.connection')).toContainText('listening');
}

async function searchAndAdd(session: Session, title: string): Promise<void> {
	const page = session.page;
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

test('creates a named room from the lobby', async ({ browser, baseURL }) => {
	const host = await openSession(browser, baseURL, 'demo-a');
	try {
		await host.page.goto('/party');
		await expect(host.page.getByRole('heading', { level: 1, name: 'Party' })).toBeVisible();
		await expect(host.page.getByText('One queue, everyone listening together.')).toBeVisible();
		await host.page.getByLabel('Party name').fill('Sunday kitchen');
		await host.page.getByRole('button', { name: 'Start a party', exact: true }).click();

		await expect(host.page.getByRole('heading', { level: 1, name: 'Sunday kitchen' })).toBeVisible();
		// A new party opens its Invite sheet by itself; sharing is the next step.
		await expect(host.page.locator('dialog[open]').getByRole('heading', { name: 'Invite' })).toBeVisible();
		await host.page.keyboard.press('Escape');
		await expect(host.page.locator('dialog[open]')).toHaveCount(0);
		await expect(host.page).toHaveURL(/\/party\?room=/);
		await expect(host.page.locator('.connection')).toContainText('You’re in');
		await expect(host.page.locator('.connection')).toContainText('listening');
		const members = host.page.locator('.members-section');
		await expect(members.locator('.member')).toHaveCount(1);
		await expect(members).toContainText('Demo A');
		await expect(members).toContainText('You');
		await expect(members).toContainText('Host');
		await expect(host.page.getByText('No songs yet.')).toBeVisible();
		await expect(host.page.getByRole('button', { name: 'Invite', exact: true })).toBeVisible();
		await host.page.getByRole('button', { name: 'Invite', exact: true }).click();
		await expect(host.page.getByRole('button', { name: 'New link', exact: true })).toBeVisible();
	} finally {
		const roomId = new URL(host.page.url()).searchParams.get('room');
		if (roomId) await closeRoom(host, roomId);
		await host.ctx.close();
	}
});

test('three members join one room and a member can only manage their own song', async ({
	browser,
	baseURL
}) => {
	const host = await openSession(browser, baseURL, 'demo-a');
	const member = await openSession(browser, baseURL, 'demo-b', { width: 390, height: 844 });
	const third = await openSession(browser, baseURL, 'demo-c', { width: 390, height: 844 });
	let roomId = '';
	try {
		const created = await createRoom(host, 'Kitchen listening');
		roomId = created.room.id;
		await addTrack(host, roomId, 'trk-101');
		await addTrack(host, roomId, 'trk-102');
		await addTrack(host, roomId, 'trk-105');
		await openRoomPage(host, roomId, 'Kitchen listening');

		await member.page.goto(inviteUrl(member, roomId, created.invite));
		await expect(member.page.getByText('Join this party as Demo B.')).toBeVisible();
		await expect(member.page.getByRole('heading', { level: 1, name: 'Join this party' })).toBeVisible();
		await member.page.getByRole('button', { name: 'Join this party' }).click();
		await expect(member.page.getByRole('heading', { name: 'Queue' })).toBeVisible();
		await expect(member.page).toHaveURL(`${member.origin}/party?room=${roomId}`);
		await expect(member.page.locator('.connection')).toContainText('You’re in');
		await expect(member.page.locator('.connection')).toContainText('listening');

		await third.page.goto(inviteUrl(third, roomId, created.invite));
		await third.page.getByRole('button', { name: 'Join this party' }).click();
		await expect(third.page.getByRole('heading', { name: 'Queue' })).toBeVisible();

		const members = host.page.locator('.members-section');
		await expect(members.locator('.member')).toHaveCount(3);
		await expect(members.locator('.member', { hasText: 'Demo A' })).toContainText('Host');
		await expect(members.locator('.member', { hasText: 'Demo A' })).toContainText('You');
		await expect(members.locator('.member', { hasText: 'Demo B' })).not.toContainText('You');
		await expect(members.locator('.member', { hasText: 'Demo C' })).not.toContainText('You');
		await expect(
			member.page.locator('.members-section .member', { hasText: 'Demo B' })
		).toContainText('You');
		for (const name of ['Demo A', 'Demo B', 'Demo C']) {
			await expect(members.locator('.member', { hasText: name })).toContainText('Here');
		}
		await expect(members).toContainText('3 of 8');

		// A member opens the same quiet settings sheet, but it holds no host controls.
		await member.page.getByRole('button', { name: 'Party settings' }).click();
		await expect(member.page.getByRole('switch', { name: 'Members can add songs' })).toHaveCount(0);
		await expect(member.page.getByRole('button', { name: 'Leave party' })).toBeVisible();
		await member.page.keyboard.press('Escape');
		await expect(member.page.getByText('Invite people')).toHaveCount(0);

		const hostSong = member.page.locator('.queue-row', { hasText: 'Glass Meridian' });
		await expect(hostSong).toContainText('Added by Demo A');
		await expect(
			hostSong.getByRole('button', { name: 'Remove Glass Meridian from the party' })
		).toHaveCount(0);

		await expectEveryoneHere(member);
		await searchAndAdd(member, 'Cinder Path');
		const ownSong = member.page.locator('.queue-row', { hasText: 'Cinder Path' });
		await expect(ownSong).toContainText('Added by Demo B');
		const removeOwn = ownSong.getByRole('button', {
			name: 'Remove Cinder Path from the party'
		});
		await expect(removeOwn).toBeVisible();
		await removeOwn.click();
		await expect(member.page.locator('.queue-row', { hasText: 'Cinder Path' })).toHaveCount(0);

		// The host's page follows the same queue and member list.
		await expect(host.page.locator('.members-section')).toContainText('Demo C');
		await expect(host.page.locator('.queue-row')).toHaveCount(3);
	} finally {
		if (roomId) await closeRoom(host, roomId);
		await host.ctx.close();
		await member.ctx.close();
		await third.ctx.close();
	}
});

test('host renames, reorders, gates adding, and controls room playback', async ({
	browser,
	baseURL
}) => {
	const host = await openSession(browser, baseURL, 'demo-a');
	const member = await openSession(browser, baseURL, 'demo-b', { width: 390, height: 844 });
	let roomId = '';
	try {
		const created = await createRoom(host, 'Kitchen listening');
		roomId = created.room.id;
		await addTrack(host, roomId, 'trk-101');
		await addTrack(host, roomId, 'trk-102');
		await addTrack(host, roomId, 'trk-105');
		await joinRoom(member, roomId, created.invite);
		await openRoomPage(host, roomId, 'Kitchen listening');
		await openRoomPage(member, roomId, 'Kitchen listening');
		await expectEveryoneHere(host);

		// Rename is host-only and follows the event stream.
		await host.page.getByText('Party settings', { exact: true }).click();
		await host.page.getByRole('button', { name: 'Rename', exact: true }).click();
		await host.page.getByLabel('Party name').fill('Sunday session');
		await host.page.getByRole('button', { name: 'Save', exact: true }).click();
		await expect(host.page.getByRole('heading', { level: 1, name: 'Sunday session' })).toBeVisible();
		await expect(member.page.getByRole('heading', { level: 1, name: 'Sunday session' })).toBeVisible();

		// Only the host can stop members adding songs.
		const addSwitch = host.page.getByRole('switch', { name: 'Members can add songs' });
		await expect(addSwitch).toHaveAttribute('aria-checked', 'true');
		await addSwitch.click();
		await expect(addSwitch).toHaveAttribute('aria-checked', 'false');
		await expect(member.page.getByRole('button', { name: 'Add songs' }).first()).toHaveCount(0);
		await expect(member.page.getByPlaceholder('Search your library')).toHaveCount(0);
		await addSwitch.click();
		await expect(addSwitch).toHaveAttribute('aria-checked', 'true');
		await host.page.keyboard.press('Escape');
		await member.page.getByRole('button', { name: 'Add songs' }).first().click();
		await expect(member.page.getByPlaceholder('Search your library')).toBeVisible();

		// Reorder with the accessible up control.
		const paperRow = host.page.locator('.queue-row', { hasText: 'Paper Orbit' });
		await openRowMore(paperRow, 'Paper Orbit');
		await paperRow.getByRole('button', { name: 'Move Paper Orbit up' }).click();
		await expect(host.page.locator('.queue-title').first()).toContainText('Paper Orbit');

		// The host selects and starts the shared anchor.
		await paperRow.getByRole('button', { name: 'Select Paper Orbit' }).click();
		await expect(host.page.getByRole('button', { name: 'Play party', exact: true })).toBeEnabled();
		await host.page.getByRole('button', { name: 'Play party', exact: true }).click();
		await expect(host.page.locator('.current .track-title')).toHaveText('Paper Orbit');
		await expect(member.page.locator('.current .track-title')).toHaveText('Paper Orbit');
		await expect(member.page.locator('.listen [role="status"]')).toHaveText('Not listening');

		// Removing the playing song asks first and clears the anchor.
		const currentRow = host.page.locator('.queue-row.is-current');
		await openRowMore(currentRow, 'Paper Orbit');
		await currentRow.getByRole('button', { name: 'Remove Paper Orbit from the party' }).click();
		const confirm = currentRow.getByRole('group', { name: 'Confirm removing Paper Orbit' });
		await expect(confirm).toContainText('Stop playback and remove this song?');
		await confirm.getByRole('button', { name: 'Remove', exact: true }).click();
		await expect(host.page.locator('.current .track-title')).toHaveText('Nothing playing');
		await expect(host.page.locator('.queue-row', { hasText: 'Paper Orbit' })).toHaveCount(0);
		await expect(member.page.locator('.current .track-title')).toHaveText('Nothing playing');
	} finally {
		if (roomId) await closeRoom(host, roomId);
		await host.ctx.close();
		await member.ctx.close();
	}
});

test('host transfer, invite rotation, removal, and ending reach every member', async ({
	browser,
	baseURL
}) => {
	const host = await openSession(browser, baseURL, 'demo-a');
	const member = await openSession(browser, baseURL, 'demo-b');
	const third = await openSession(browser, baseURL, 'demo-c');
	let roomId = '';
	const extra: BrowserContext[] = [];
	try {
		const created = await createRoom(host, 'Kitchen listening');
		roomId = created.room.id;
		await addTrack(host, roomId, 'trk-101');
		await joinRoom(member, roomId, created.invite);
		await joinRoom(third, roomId, created.invite);
		await openRoomPage(host, roomId, 'Kitchen listening');
		await openRoomPage(member, roomId, 'Kitchen listening');
		await openRoomPage(third, roomId, 'Kitchen listening');
		await expectEveryoneHere(host);

		// The API-created room has no invite in this page yet. Create one,
		// then rotate it through the confirmation.
		await host.page.getByRole('button', { name: 'Invite', exact: true }).click();
		await host.page.getByRole('button', { name: 'Create invite link', exact: true }).click();
		await expect(host.page.getByRole('button', { name: 'New link', exact: true })).toBeVisible();
		await host.page.getByRole('button', { name: 'New link', exact: true }).click();
		await host.page
			.getByRole('group', { name: 'Confirm a new invite link' })
			.getByRole('button', { name: 'Make new link', exact: true })
			.click();
		await host.page.keyboard.press('Escape');

		// Hand host control to Demo C.
		const thirdRow = host.page.locator('.member', { hasText: 'Demo C' });
		await thirdRow.getByRole('button', { name: 'Make host', exact: true }).click();
		const hostConfirm = thirdRow.getByRole('group', { name: 'Confirm hosting Demo C' });
		await expect(hostConfirm).toContainText('Make Demo C the host?');
		await hostConfirm.getByRole('button', { name: 'Make host', exact: true }).click();
		// The new host's settings hold the host controls; the old host's only holds Leave.
		await third.page.getByRole('button', { name: 'Party settings' }).click();
		await expect(third.page.getByRole('switch', { name: 'Members can add songs' })).toBeVisible();
		await third.page.keyboard.press('Escape');
		await host.page.getByRole('button', { name: 'Party settings' }).click();
		await expect(host.page.getByRole('switch', { name: 'Members can add songs' })).toHaveCount(0);
		await expect(host.page.getByRole('button', { name: 'Leave party' })).toBeVisible();
		await host.page.keyboard.press('Escape');
		await expect(host.page.locator('.members-section')).toContainText('Demo C');

		// The new host has no invite secret yet, so it creates one.
		await third.page.getByRole('button', { name: 'Invite', exact: true }).click();
		await third.page.getByRole('button', { name: 'Create invite link', exact: true }).click();
		await third.page.evaluate(() => {
			Object.defineProperty(navigator, 'clipboard', {
				configurable: true,
				value: { writeText: () => Promise.reject(new Error('denied')) }
			});
		});
		await third.page.getByRole('button', { name: 'Copy link', exact: true }).click();
		const shareField = third.page.getByLabel('Copy this invite link');
		await expect(shareField).toBeVisible();
		const newInvite = await shareField.inputValue();
		expect(newInvite).toContain(`/party?room=${roomId}#`);
		const freshInvite = newInvite.slice(newInvite.indexOf('#') + 1);
		expect(freshInvite).not.toBe(created.invite);
		await third.page.keyboard.press('Escape');

		const stale = await openSession(browser, baseURL, 'demo-b');
		extra.push(stale.ctx);
		await stale.page.goto(inviteUrl(stale, roomId, created.invite));
		await stale.page.getByRole('button', { name: 'Join this party' }).click();
		await expect(stale.page.getByRole('heading', { level: 1, name: 'Invite unavailable' })).toBeVisible();
		await expect(stale.page).toHaveURL(`${stale.origin}/party?room=${roomId}`);

		const newcomer = await openSession(browser, baseURL, 'demo-c');
		extra.push(newcomer.ctx);
		await newcomer.page.goto(inviteUrl(newcomer, roomId, freshInvite));
		await newcomer.page.getByRole('button', { name: 'Join this party' }).click();
		await expect(newcomer.page.getByRole('heading', { name: 'Queue' })).toBeVisible();
		await expect(third.page.locator('.members-section')).toContainText('4 of 8');

		// Remove Demo B from the party; the removed session cannot write or listen.
		const removedRow = third.page.locator('.member', { hasText: 'Demo B' });
		await removedRow.getByRole('button', { name: 'Remove', exact: true }).click();
		const removeConfirm = removedRow.getByRole('group', { name: 'Confirm removing Demo B' });
		await removeConfirm.getByRole('button', { name: 'Remove', exact: true }).click();
		await expect(member.page.getByRole('heading', { level: 1, name: 'Party ended' })).toBeVisible();
		await expect(member.page.getByRole('alert')).toContainText('no longer a member');
		await expect(third.page.locator('.members-section')).toContainText('3 of 8');

		// A removed session cannot use the current invite to return.
		await member.page.goto(inviteUrl(member, roomId, freshInvite));
		await member.page.getByRole('button', { name: 'Join this party' }).click();
		await expect(member.page.getByRole('heading', { level: 1, name: 'Invite unavailable' })).toBeVisible();
		await expect(member.page.getByRole('alert')).toContainText('This invite is invalid or has expired.');

		// Ending the room clears everyone.
		await third.page.getByText('Party settings', { exact: true }).click();
		await third.page.getByRole('button', { name: 'End party', exact: true }).click();
		await third.page.getByRole('button', { name: 'End party', exact: true }).click();
		await expect(third.page.getByRole('heading', { level: 1, name: 'Party' })).toBeVisible();
		await expect(host.page.getByRole('heading', { level: 1, name: 'Party ended' })).toBeVisible();
		await expect(newcomer.page.getByRole('heading', { level: 1, name: 'Party ended' })).toBeVisible();
	} finally {
		if (roomId) await closeRoom(host, roomId);
		await host.ctx.close();
		await member.ctx.close();
		await third.ctx.close();
		for (const context of extra) await context.close();
	}
});


test('confirmations move focus in, return it on cancel, and announce politely', async ({
	browser,
	baseURL
}) => {
	const host = await openSession(browser, baseURL, 'demo-a');
	const member = await openSession(browser, baseURL, 'demo-b');
	let roomId = '';
	try {
		const created = await createRoom(host, 'Focus room');
		roomId = created.room.id;
		await joinRoom(member, roomId, created.invite);
		const queued = await addTrack(host, roomId, 'trk-101');
		await setPlayback(host, roomId, queued.entries[0].id, true);
		await openRoomPage(host, roomId, 'Focus room');
		await openRoomPage(member, roomId, 'Focus room');

		const live = host.page.locator('.page > .sr-only[aria-live="polite"]');
		const rename = host.page.getByRole('button', { name: 'Rename', exact: true });
		await host.page.getByText('Party settings', { exact: true }).click();
		await rename.click();
		await expect(host.page.getByLabel('Party name')).toBeFocused();
		await expect(live).toHaveText('Rename the party.');
		await host.page.getByRole('button', { name: 'Cancel', exact: true }).click();
		await expect(rename).toBeFocused();
		await expect(live).toHaveText('Party name unchanged.');

		const end = host.page.getByRole('button', { name: 'End party', exact: true });
		await end.click();
		const endConfirm = host.page.getByRole('group', { name: 'Confirm ending the party' });
		await expect(endConfirm.getByRole('button', { name: 'End party', exact: true })).toBeFocused();
		await expect(live).toHaveText('Confirm ending the party for everyone.');
		await endConfirm.getByRole('button', { name: 'Cancel', exact: true }).click();
		await expect(end).toBeFocused();
		await expect(live).toHaveText('Party kept open.');
		await host.page.keyboard.press('Escape');

		await host.page.locator('.member', { hasText: 'Demo B' })
			.getByRole('button', { name: 'Remove', exact: true }).click();
		const memberConfirm = host.page.getByRole('group', { name: 'Confirm removing Demo B' });
		await expect(memberConfirm.getByRole('button', { name: 'Remove', exact: true })).toBeFocused();
		await expect(live).toHaveText('Confirm removing Demo B.');
		await memberConfirm.getByRole('button', { name: 'Cancel', exact: true }).click();
		await expect(
			host.page.locator('.member', { hasText: 'Demo B' })
				.getByRole('button', { name: 'Remove', exact: true })
		).toBeFocused();

		await openRowMore(
			host.page.locator('.queue-row', { hasText: 'Glass Meridian' }),
			'Glass Meridian'
		);
		await host.page.getByRole('button', { name: 'Remove Glass Meridian from the party' }).click();
		const queueConfirm = host.page.getByRole('group', { name: 'Confirm removing Glass Meridian' });
		await expect(queueConfirm.getByRole('button', { name: 'Remove', exact: true })).toBeFocused();
		await queueConfirm.getByRole('button', { name: 'Keep', exact: true }).click();
		await expect(
			host.page.getByRole('button', { name: 'Remove Glass Meridian from the party' })
		).toBeFocused();

		await member.page.getByRole('button', { name: 'Party settings' }).click();
		const leave = member.page.getByRole('button', { name: 'Leave party', exact: true });
		await leave.click();
		const leaveConfirm = member.page.getByRole('group', { name: 'Confirm leaving the party' });
		await expect(leaveConfirm.getByRole('button', { name: 'Leave party', exact: true })).toBeFocused();
		await leaveConfirm.getByRole('button', { name: 'Stay', exact: true }).click();
		await expect(leave).toBeFocused();
	} finally {
		if (roomId) await closeRoom(host, roomId);
		await host.ctx.close();
		await member.ctx.close();
	}
});

test('an invite for another room offers an explicit leave-or-stay choice', async ({
	browser,
	baseURL
}) => {
	const host = await openSession(browser, baseURL, 'demo-a');
	const member = await openSession(browser, baseURL, 'demo-b');
	let firstRoom = '';
	let secondRoom = '';
	try {
		const first = await createRoom(host, 'Kitchen listening');
		firstRoom = first.room.id;
		await joinRoom(member, firstRoom, first.invite);
		const second = await createRoom(host, 'Second room');
		secondRoom = second.room.id;
		await openRoomPage(host, firstRoom, 'Kitchen listening');

		await openRoomPage(member, firstRoom, 'Kitchen listening');
		await expectEveryoneHere(member);
		await member.page.evaluate((href) => {
			const link = document.createElement('a');
			link.id = 'other-invite';
			link.href = href;
			link.textContent = 'Other invite';
			document.body.append(link);
			link.click();
		}, `/party?room=${secondRoom}#${second.invite}`);

		const choice = member.page.getByRole('alert').filter({ hasText: 'Join this party instead' });
		await expect(choice).toContainText('Join this party instead of leaving Kitchen listening?');
		await expect(member.page).toHaveURL(`${member.origin}/party?room=${firstRoom}`);
		await expect(
			choice.getByRole('button', { name: 'Leave & join', exact: true })
		).toBeVisible();

		await choice.getByRole('button', { name: 'Stay', exact: true }).click();
		await expect(choice).toHaveCount(0);
		await expect(member.page.getByRole('heading', { level: 1, name: 'Kitchen listening' })).toBeVisible();
		await expect(member.page).toHaveURL(`${member.origin}/party?room=${firstRoom}`);

		await member.page.evaluate((href) => {
			const link = document.createElement('a');
			link.id = 'other-invite-2';
			link.href = href;
			link.textContent = 'Other invite again';
			document.body.append(link);
			link.click();
		}, `/party?room=${secondRoom}#${second.invite}`);
		await member.page
			.getByRole('alert')
			.filter({ hasText: 'Join this party instead' })
			.getByRole('button', { name: 'Leave & join', exact: true })
			.click();
		await expect(member.page.getByRole('heading', { level: 1, name: 'Second room' })).toBeVisible();
		await expect(member.page.getByRole('heading', { name: 'Queue' })).toBeVisible();
		await expect(member.page).toHaveURL(`${member.origin}/party?room=${secondRoom}`);
		await expect(host.page.locator('.members-section')).toContainText('1 of 8');
	} finally {
		if (firstRoom) await closeRoom(host, firstRoom);
		if (secondRoom) await closeRoom(host, secondRoom);
		await host.ctx.close();
		await member.ctx.close();
	}
});

test('a host round-trip never offers a secret from the previous tenure', async ({
	browser,
	baseURL
}) => {
	const host = await openSession(browser, baseURL, 'demo-a');
	const member = await openSession(browser, baseURL, 'demo-b');
	let roomId = '';
	const extra: Session[] = [];
	try {
		const created = await createRoom(host, 'Tenure room');
		roomId = created.room.id;
		await joinRoom(member, roomId, created.invite);
		await openRoomPage(host, roomId, 'Tenure room');
		await openRoomPage(member, roomId, 'Tenure room');
		await expectEveryoneHere(host);

		await host.page.getByRole('button', { name: 'Invite', exact: true }).click();
		await host.page.getByRole('button', { name: 'Create invite link', exact: true }).click();
		await expect(host.page.getByRole('button', { name: 'New link', exact: true })).toBeVisible();
		await host.page.evaluate(() => {
			Object.defineProperty(navigator, 'clipboard', {
				configurable: true,
				value: { writeText: () => Promise.reject(new Error('denied')) }
			});
		});
		await host.page.getByRole('button', { name: 'Copy link', exact: true }).click();
		const shareField = host.page.getByLabel('Copy this invite link');
		await expect(shareField).toBeVisible();
		const firstLink = await shareField.inputValue();
		const firstInvite = firstLink.slice(firstLink.indexOf('#') + 1);
		await host.page.keyboard.press('Escape');

		// Hand the seat to Demo B, who mints a new secret.
		const memberRow = host.page.locator('.member', { hasText: 'Demo B' });
		await memberRow.getByRole('button', { name: 'Make host', exact: true }).click();
		await host.page
			.getByRole('group', { name: 'Confirm hosting Demo B' })
			.getByRole('button', { name: 'Make host', exact: true })
			.click();
		// The new host mints a secret from the one Invite sheet; the old host has no New link there.
		await host.page.getByRole('button', { name: 'Invite', exact: true }).click();
		await expect(host.page.getByRole('button', { name: 'New link', exact: true })).toHaveCount(0);
		await host.page.keyboard.press('Escape');
		await member.page.getByRole('button', { name: 'Invite', exact: true }).click();
		await member.page.getByRole('button', { name: 'Create invite link', exact: true }).click();
		await expect(member.page.getByRole('button', { name: 'New link', exact: true })).toBeVisible();
		await member.page.keyboard.press('Escape');

		// Return the seat. The old secret must not be offered again.
		const hostRow = member.page.locator('.member', { hasText: 'Demo A' });
		await hostRow.getByRole('button', { name: 'Make host', exact: true }).click();
		await member.page
			.getByRole('group', { name: 'Confirm hosting Demo A' })
			.getByRole('button', { name: 'Make host', exact: true })
			.click();
		await host.page.getByRole('button', { name: 'Invite', exact: true }).click();
		await expect(host.page.getByRole('button', { name: 'Create invite link', exact: true })).toBeVisible();
		await expect(host.page.getByRole('button', { name: 'New link', exact: true })).toHaveCount(0);
		await host.page.getByRole('button', { name: 'Create invite link', exact: true }).click();
		await host.page.getByRole('button', { name: 'Copy link', exact: true }).click();
		await expect(shareField).toBeVisible();
		const secondLink = await shareField.inputValue();
		const secondInvite = secondLink.slice(secondLink.indexOf('#') + 1);
		expect(secondInvite).not.toBe(firstInvite);

		const stale = await openSession(browser, baseURL, 'demo-c');
		extra.push(stale);
		await stale.page.goto(inviteUrl(stale, roomId, firstInvite));
		await stale.page.getByRole('button', { name: 'Join this party' }).click();
		await expect(stale.page.getByRole('heading', { level: 1, name: 'Invite unavailable' })).toBeVisible();

		await stale.page.goto(inviteUrl(stale, roomId, secondInvite));
		await stale.page.getByRole('button', { name: 'Join this party' }).click();
		await expect(stale.page.getByRole('heading', { name: 'Queue' })).toBeVisible();
	} finally {
		if (roomId) await closeRoom(host, roomId);
		await host.ctx.close();
		await member.ctx.close();
		for (const session of extra) await session.ctx.close();
	}
});

test('invite rotation sends the current revision and refreshes a conflict once', async ({
	browser,
	baseURL
}) => {
	const host = await openSession(browser, baseURL, 'demo-a');
	let roomId = '';
	try {
		const created = await createRoom(host, 'Revision room');
		roomId = created.room.id;
		await openRoomPage(host, roomId, 'Revision room');
		await expectEveryoneHere(host);
		const before = await getRoom(host, roomId);

		let rotations = 0;
		let sentRevision: number | null = null;
		await host.page.route('**/api/v1/party/rooms/*/invite', async (route) => {
			rotations += 1;
			sentRevision = (route.request().postDataJSON() as { revision: number }).revision;
			await route.fulfill({
				status: 409,
				contentType: 'application/json',
				body: JSON.stringify({ error: { code: 'conflict', message: 'The party changed.' } })
			});
		});

		await host.page.getByRole('button', { name: 'Invite', exact: true }).click();
		await host.page.getByRole('button', { name: 'Create invite link', exact: true }).click();
		await expect(host.page.getByRole('alert')).toContainText('The party changed.');
		await host.page.waitForTimeout(1_500);
		expect(sentRevision).toBe(before.revision);
		// A conflict refreshes; it never retries the rotation by itself.
		expect(rotations).toBe(1);
		await expect(host.page.getByRole('button', { name: 'Create invite link', exact: true }))
			.toBeVisible();
	} finally {
		if (roomId) await closeRoom(host, roomId);
		await host.ctx.close();
	}
});

test('a dropped event stream shows a reconnect banner and recovers', async ({
	browser,
	baseURL
}) => {
	const host = await openSession(browser, baseURL, 'demo-a');
	let roomId = '';
	try {
		const created = await createRoom(host, 'Kitchen listening');
		roomId = created.room.id;
		await openRoomPage(host, roomId, 'Kitchen listening');
		await expect(host.page.locator('.connection')).toContainText('listening');

		const events = '**/api/v1/party/rooms/*/events';
		await host.page.route(events, (route) => route.abort());
		await host.ctx.setOffline(true);
		await expect(host.page.locator('.connection')).toContainText('Offline');
		await host.ctx.setOffline(false);

		const banner = host.page.getByText('Reconnecting to the party… Changes are paused.');
		await expect(banner).toBeVisible({ timeout: 12_000 });
		await host.page.unroute(events);
		await host.page.getByRole('button', { name: 'Reconnect', exact: true }).click();
		await expect(host.page.locator('.live-word')).toHaveCount(0, { timeout: 12_000 });
		await expect(banner).toHaveCount(0);
	} finally {
		if (roomId) await closeRoom(host, roomId);
		await host.ctx.close();
	}
});

test('a full room refuses the next listener with a clear message', async ({ browser, baseURL }) => {
	const host = await openSession(browser, baseURL, 'demo-a');
	const fillers: Session[] = [];
	let roomId = '';
	try {
		const created = await createRoom(host, 'Packed kitchen');
		roomId = created.room.id;
		for (let index = 0; index < created.room.limits.members - 1; index += 1) {
			const filler = await openSession(browser, baseURL, index % 2 === 0 ? 'demo-b' : 'demo-c');
			await joinRoom(filler, roomId, created.invite);
			fillers.push(filler);
		}
		const late = await openSession(browser, baseURL, 'demo-b');
		try {
			await late.page.goto(inviteUrl(late, roomId, created.invite));
			await late.page.getByRole('button', { name: 'Join this party' }).click();
			await expect(late.page.getByRole('alert')).toHaveText('This party is full.');
			await expect(late.page.getByRole('heading', { level: 1, name: 'Join this party' })).toBeVisible();
			await expect(late.page.getByRole('button', { name: 'Join this party' })).toBeVisible();
		} finally {
			await late.ctx.close();
		}
	} finally {
		if (roomId) await closeRoom(host, roomId);
		await host.ctx.close();
		for (const filler of fillers) await filler.ctx.close();
	}
});

test('a member leaves and can rejoin with the same invite', async ({ browser, baseURL }) => {
	const host = await openSession(browser, baseURL, 'demo-a');
	const member = await openSession(browser, baseURL, 'demo-b');
	let roomId = '';
	try {
		const created = await createRoom(host, 'Kitchen listening');
		roomId = created.room.id;
		await joinRoom(member, roomId, created.invite);
		await openRoomPage(host, roomId, 'Kitchen listening');
		await openRoomPage(member, roomId, 'Kitchen listening');
		await expectEveryoneHere(member);

		await member.page.getByRole('button', { name: 'Party settings' }).click();
		await member.page.getByRole('button', { name: 'Leave party', exact: true }).click();
		const confirm = member.page.getByRole('group', { name: 'Confirm leaving the party' });
		await expect(confirm).toContainText('Leave this party?');
		await confirm.getByRole('button', { name: 'Leave party', exact: true }).click();
		await expect(member.page.getByRole('heading', { level: 1, name: 'Party' })).toBeVisible();
		await expect(member.page.getByRole('status')).toContainText('You left this party.');
		await expect(host.page.locator('.members-section')).toContainText('1 of 8');

		// Leaving does not ban the session: the current invite admits it again.
		await member.page.goto(inviteUrl(member, roomId, created.invite));
		await member.page.getByRole('button', { name: 'Join this party' }).click();
		await expect(member.page.getByRole('heading', { name: 'Queue' })).toBeVisible();
		await expect(host.page.locator('.members-section')).toContainText('2 of 8');
	} finally {
		if (roomId) await closeRoom(host, roomId);
		await host.ctx.close();
		await member.ctx.close();
	}
});
