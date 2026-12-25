import {
	expect,
	test,
	type Browser,
	type BrowserContext,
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
	settings: { membersCanAdd: boolean; membersCanControl: boolean; guestAudio: boolean };
	limits: { members: number; entries: number };
	entries: PartyEntry[];
	playback: { entryId: string | null; playing: boolean; positionMs: number };
	context: { title?: string } | null;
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
	return (await response.json()) as { room: PartySnapshot; invite: string };
}
async function joinRoom(session: Session, roomId: string, invite: string): Promise<PartySnapshot> {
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
		const room = await getRoom(session, roomId);
		await session.ctx.request.delete(`/api/v1/party/rooms/${roomId}`, {
			headers: writeHeaders(session),
			data: { revision: room.revision }
		});
	} catch {
		// Already gone.
	}
}
function player(page: Page) {
	return page.getByRole('region', { name: 'Player', exact: true });
}
async function joinThroughInvite(session: Session, roomId: string, invite: string): Promise<void> {
	await session.page.goto(inviteUrl(session, roomId, invite));
	await expect(session.page.getByRole('button', { name: 'Join this party' })).toBeVisible();
	await session.page.getByRole('button', { name: 'Join this party' }).click();
}
test('creates a named room from the lobby and shows the hub', async ({ browser, baseURL }) => {
	const host = await openSession(browser, baseURL, 'demo-a');
	try {
		await host.page.goto('/party');
		await expect(host.page.getByRole('heading', { level: 1, name: 'Party' })).toBeVisible();
		await host.page.getByLabel('Party name').fill('Sunday kitchen');
		await host.page.getByRole('button', { name: 'Start a party', exact: true }).click();
		await expect(host.page.locator('.party-hub')).toBeVisible();
		await expect(host.page.getByRole('heading', { level: 1, name: 'Sunday kitchen' })).toBeVisible();
		await expect(host.page).toHaveURL(/\/party\?room=/);
		await expect(host.page.locator('.hub-head .page-header__meta')).toContainText('You’re in');
		await expect(host.page.locator('.hub-head .page-header__meta')).toContainText('1 person here');
		const people = host.page.locator('[data-people-list]');
		await expect(people.locator('.member')).toHaveCount(1);
		await expect(people).toContainText('Demo A');
		await expect(people).toContainText('You');
		await expect(people).toContainText('Host');
		await expect(host.page.getByRole('heading', { level: 2, name: 'Invite' })).toBeVisible();
		await expect(host.page.getByRole('button', { name: 'New link', exact: true })).toBeVisible();
		await host.page.locator('.hub-head').getByRole('link', { name: 'Queue', exact: true }).click();
		await expect(host.page.getByRole('heading', { level: 1, name: 'Queue' })).toBeVisible();
		await expect(host.page.getByText('Queue is empty')).toBeVisible();
	} finally {
		const roomId = new URL(host.page.url()).searchParams.get('room');
		if (roomId) await closeRoom(host, roomId);
		await host.ctx.close();
	}
});
test('members join into the shared player and a member can only remove their own song', async ({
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
		let seeded = await addTrack(host, roomId, 'trk-101');
		seeded = await addTrack(host, roomId, 'trk-102');
		await addTrack(host, roomId, 'trk-105');
		await setPlayback(host, roomId, seeded.entries[0].id, true);
		await host.page.goto(`/party?room=${roomId}`);
		await expect(host.page.locator('.party-hub')).toBeVisible();
		await expect(host.page.locator('.hub-head .page-header__meta')).toContainText('1 person here');
		await member.page.goto(inviteUrl(member, roomId, created.invite));
		await expect(member.page.getByText('Join this party as Demo B.')).toBeVisible();
		await member.page.getByRole('button', { name: 'Join this party' }).click();
		await member.page.waitForURL('**/now-playing');
		await expect(member.page.locator('.title-frame h2')).toHaveText('Glass Meridian');
		await member.page.evaluate(() => {
			const link = document.createElement('a');
			link.href = '/queue';
			document.body.append(link);
			link.click();
		});
		await member.page.waitForURL('**/queue');
		await expect(member.page.getByRole('heading', { level: 1, name: 'Queue' })).toBeVisible();
		await expect(member.page.locator('.current h2')).toHaveText('Glass Meridian');
		await expect(member.page.locator('.queue-list > li')).toHaveCount(2);
		await third.page.goto(inviteUrl(third, roomId, created.invite));
		await third.page.getByRole('button', { name: 'Join this party' }).click();
		await third.page.waitForURL('**/now-playing');
		await expect(host.page.locator('.hub-head .page-header__meta')).toContainText('3 people here');
		const people = host.page.locator('[data-people-list]');
		await expect(people.locator('.member')).toHaveCount(3);
		await expect(people.locator('.member', { hasText: 'Demo A' })).toContainText('Host');
		await expect(people.locator('.member', { hasText: 'Demo B' })).not.toContainText('Host');
		// A member sees the same in-room details but no host switches.
		await member.page.locator('.player .meta').click();
		await member.page.waitForURL('**/now-playing');
		await member.page.evaluate(() => {
			const link = document.createElement('a');
			link.href = '/party';
			document.body.append(link);
			link.click();
		});
		await expect(member.page.locator('.party-hub')).toBeVisible();
		await expect(member.page.getByRole('switch', { name: 'Members can control playback' })).toHaveCount(0);
		await expect(member.page.getByRole('switch', { name: 'Members can add songs' })).toHaveCount(0);
		await expect(member.page.getByRole('button', { name: 'Leave party' })).toBeVisible();
		// The host's song has no remove control for this member in the queue.
		await member.page.evaluate(() => {
			const link = document.createElement('a');
			link.href = '/queue';
			document.body.append(link);
			link.click();
		});
		await member.page.waitForURL('**/queue');
		const paper = member.page.locator('.queue-list > li', { hasText: 'Paper Orbit' });
		await expect(paper).toBeVisible();
		await expect(paper.getByRole('button', { name: 'Remove Paper Orbit from queue' })).toBeDisabled();
		// The host can remove it.
		await host.page.goto(`/party?room=${roomId}`);
		await expect(host.page.locator('.party-hub')).toBeVisible();
		await host.page.locator('.hub-head').getByRole('link', { name: 'Queue', exact: true }).click();
		await expect(host.page.locator('.queue-list > li')).toHaveCount(2);
		const hostRow = host.page.locator('.queue-list > li', { hasText: 'Paper Orbit' });
		await hostRow.getByRole('button', { name: 'Remove Paper Orbit from queue' }).click();
		await expect(host.page.locator('.queue-list > li', { hasText: 'Paper Orbit' })).toHaveCount(0);
		await expect.poll(async () => (await getRoom(host, roomId)).entries.length).toBe(2);
	} finally {
		if (roomId) await closeRoom(host, roomId);
		await host.ctx.close();
		await member.ctx.close();
		await third.ctx.close();
	}
});
test('host renames, toggles member permissions, and controls shared playback', async ({
	browser,
	baseURL
}) => {
	const host = await openSession(browser, baseURL, 'demo-a');
	const member = await openSession(browser, baseURL, 'demo-b');
	let roomId = '';
	try {
		const created = await createRoom(host, 'Kitchen listening');
		roomId = created.room.id;
		await addTrack(host, roomId, 'trk-101');
		const second = await addTrack(host, roomId, 'trk-102');
		await joinRoom(member, roomId, created.invite);
		await host.page.goto(`/party?room=${roomId}`);
		await expect(host.page.locator('.party-hub')).toBeVisible();
		await member.page.goto(`/party?room=${roomId}`);
		await expect(member.page.locator('.party-hub')).toBeVisible();
		// Rename is host-only and follows the event stream.
		await host.page.getByRole('button', { name: 'Rename', exact: true }).click();
		await host.page.getByLabel('Party name').fill('Sunday session');
		await host.page.getByRole('button', { name: 'Save name', exact: true }).click();
		await expect(host.page.getByRole('heading', { level: 1, name: 'Sunday session' })).toBeVisible();
		await expect(member.page.getByRole('heading', { level: 1, name: 'Sunday session' })).toBeVisible({
			timeout: 15_000
		});
		// Only the host can turn member adding off.
		const addSwitch = host.page.getByRole('switch', { name: 'Members can add songs' });
		await expect(addSwitch).toHaveAttribute('aria-checked', 'true');
		await addSwitch.click();
		await expect(addSwitch).toHaveAttribute('aria-checked', 'false');
		await expect.poll(async () => (await getRoom(host, roomId)).settings.membersCanAdd).toBe(false);
		await addSwitch.click();
		await expect(addSwitch).toHaveAttribute('aria-checked', 'true');
		const controlSwitch = host.page.getByRole('switch', { name: 'Members can control playback' });
		await controlSwitch.click();
		await expect.poll(async () => (await getRoom(host, roomId)).settings.membersCanControl).toBe(false);
		// The member's shared transport becomes read-only live.
		await member.page.goto(`/party?room=${roomId}`);
		await expect(member.page.locator('.party-hub')).toBeVisible();
		await expect(member.page.locator('.hub-card', { hasText: 'What everyone can do' })).toContainText(
			'Only the host controls playback.'
		);
		await controlSwitch.click();
		await expect.poll(async () => (await getRoom(host, roomId)).settings.membersCanControl).toBe(true);
		// Host selects and starts the shared anchor through the normal queue.
		await host.page.locator('.hub-head').getByRole('link', { name: 'Queue', exact: true }).click();
		await expect(host.page.getByRole('heading', { level: 1, name: 'Queue' })).toBeVisible();
		await host.page.getByRole('button', { name: 'Play Paper Orbit', exact: true }).click();
		await expect(host.page.locator('.current h2')).toHaveText('Paper Orbit');
		await expect.poll(async () => (await getRoom(host, roomId)).playback.entryId).toBe(
			second.entries[1].id
		);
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
	try {
		const created = await createRoom(host, 'Kitchen listening');
		roomId = created.room.id;
		await addTrack(host, roomId, 'trk-101');
		await joinRoom(member, roomId, created.invite);
		await joinRoom(third, roomId, created.invite);
		await host.page.goto(`/party?room=${roomId}`);
		await expect(host.page.locator('.party-hub')).toBeVisible();
		// The API-created room has no invite in this page yet. Create one,
		// then rotate it through the confirmation.
		await host.page.getByRole('button', { name: 'Create invite link', exact: true }).click();
		await expect(host.page.getByRole('button', { name: 'New link', exact: true })).toBeVisible();
		await host.page.getByRole('button', { name: 'New link', exact: true }).click();
		await host.page.getByRole('button', { name: 'Create new link', exact: true }).click();
		await expect(host.page.getByRole('button', { name: 'Copy link', exact: true })).toBeVisible();
		// Hand host control to Demo C.
		const people = host.page.locator('[data-people-list]');
		const thirdRow = people.locator('.member', { hasText: 'Demo C' });
		await thirdRow.getByRole('button', { name: 'Make host' }).click();
		await host.page
			.getByRole('group', { name: 'Confirm hosting Demo C' })
			.getByRole('button', { name: 'Make host', exact: true })
			.click();
		await expect.poll(async () => (await getRoom(third, roomId)).host).toBe(true);
		// Demo C now hosts; Demo A can leave.
		await host.page.goto(`/party?room=${roomId}`);
		await expect(host.page.locator('.party-hub')).toBeVisible();
		await host.page.getByRole('button', { name: 'Leave party' }).click();
		await host.page.getByRole('button', { name: 'Leave party', exact: true }).last().click();
		await expect(host.page).toHaveURL(/\/$/);
		await expect(host.page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
		// The new host removes Demo B; Demo B's chip disappears.
		await third.page.goto(`/party?room=${roomId}`);
		await expect(third.page.locator('.party-hub')).toBeVisible();
		await member.page.goto(`/party?room=${roomId}`);
		await expect(member.page.locator('.party-hub')).toBeVisible();
		const memberRow = third.page.locator('[data-people-list] .member', { hasText: 'Demo B' });
		await memberRow.getByRole('button', { name: 'Remove' }).click();
		await third.page
			.getByRole('group', { name: 'Confirm removing Demo B' })
			.getByRole('button', { name: 'Remove', exact: true })
			.click();
		await expect(member.page.locator('.state-card')).toBeVisible({ timeout: 15_000 });
		await expect(member.page.locator('.state-card')).toContainText('Party ended');
		// Ending the room reaches the remaining host and members.
		await third.page.goto(`/party?room=${roomId}`);
		await third.page.getByRole('button', { name: 'End party', exact: true }).click();
		await third.page.getByRole('button', { name: 'End party for everyone', exact: true }).click();
		await expect(third.page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
		const ended = await host.ctx.request.get(`/api/v1/party/rooms/${roomId}`);
		expect(ended.status()).toBe(404);
	} finally {
		if (roomId) await closeRoom(third, roomId).catch(() => undefined);
		if (roomId) await closeRoom(host, roomId).catch(() => undefined);
		await host.ctx.close();
		await member.ctx.close();
		await third.ctx.close();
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
		await member.page.goto(`/party?room=${roomId}`);
		await expect(member.page.locator('.party-hub')).toBeVisible();
		await member.page.getByRole('button', { name: 'Leave party' }).click();
		await member.page.getByRole('button', { name: 'Leave party', exact: true }).last().click();
		await expect(member.page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
		await host.page.goto(`/party?room=${roomId}`);
		await expect(host.page.locator('.party-hub')).toBeVisible();
		await expect(host.page.locator('.hub-head .page-header__meta')).toContainText('1 person here');
		// Leaving does not ban the session: the current invite admits it again.
		await joinThroughInvite(member, roomId, created.invite);
		await expect(member.page.locator('.party-hub')).toBeVisible();
		await expect(host.page.locator('.hub-head .page-header__meta')).toContainText('2 people here');
	} finally {
		if (roomId) await closeRoom(host, roomId);
		await host.ctx.close();
		await member.ctx.close();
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
			await expect(late.page.getByRole('alert')).toContainText('This party is full.');
			await expect(late.page.getByRole('heading', { level: 1, name: 'Join this party' })).toBeVisible();
		} finally {
			await late.ctx.close();
		}
	} finally {
		if (roomId) await closeRoom(host, roomId);
		await host.ctx.close();
		for (const filler of fillers) await filler.ctx.close();
	}
});
test('a dropped event stream shows a reconnect banner and recovers', async ({ browser, baseURL }) => {
	const host = await openSession(browser, baseURL, 'demo-a');
	let roomId = '';
	try {
		const created = await createRoom(host, 'Reconnect room');
		roomId = created.room.id;
		await host.page.goto(`/party?room=${roomId}`);
		await expect(host.page.locator('.party-hub')).toBeVisible();
		const events = '**/api/v1/party/rooms/*/events';
		await host.page.route(events, (route) => route.abort());
		await host.ctx.setOffline(true);
		await expect(host.page.locator('.hub-head .page-header__meta')).toContainText('Offline');
		await host.ctx.setOffline(false);
		await expect(host.page.getByRole('button', { name: 'Reconnect', exact: true })).toBeVisible({
			timeout: 12_000
		});
		await host.page.unroute(events);
		await host.page.getByRole('button', { name: 'Reconnect', exact: true }).click();
		await expect(host.page.getByText(/Reconnecting to the party/)).toHaveCount(0, {
			timeout: 12_000
		});
		await expect(host.page.locator('.hub-head .page-header__meta')).not.toContainText(
			'Reconnecting'
		);
	} finally {
		if (roomId) await closeRoom(host, roomId);
		await host.ctx.close();
	}
});
