import {
	expect,
	test,
	type Browser,
	type BrowserContext,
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
		// Keep link copying deterministic and observable without a real clipboard.
		(window as unknown as { __copied?: string }).__copied = undefined;
		Object.defineProperty(navigator, 'clipboard', {
			configurable: true,
			value: {
				writeText: async (text: string) => {
					(window as unknown as { __copied?: string }).__copied = text;
				}
			}
		});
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
		// Cleanup only.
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
/** Copy the host's party link through the hub's Invite card. */
async function revealInvite(page: Page): Promise<string> {
	const copy = page.getByRole('button', { name: 'Copy link', exact: true });
	await expect(copy).toBeVisible();
	await copy.click();
	const copied = await page.evaluate(
		() => (window as unknown as { __copied?: string }).__copied ?? ''
	);
	const url = new URL(copied);
	expect(url.pathname).toBe('/party');
	const invite = decodeURIComponent(url.hash.slice(1));
	expect(invite).not.toBe('');
	return invite;
}
async function openHub(page: Page, roomId: string, name: string): Promise<void> {
	await page.goto(`/party?room=${roomId}`);
	await expect(page.locator('.party-hub')).toBeVisible();
	await expect(page.getByRole('heading', { level: 1, name })).toBeVisible();
	await expect(page.locator('.hub-head .page-header__meta')).toContainText('You’re in');
}
async function audioState(page: Page): Promise<{ src: string | null; paused: boolean }> {
	return page.evaluate(() => {
		const audio = document.querySelector('audio');
		if (!audio) throw new Error('audio element missing');
		return { src: audio.getAttribute('src'), paused: audio.paused };
	});
}
async function clientGo(page: Page, href: string): Promise<void> {
	await page.evaluate((target) => {
		const link = document.createElement('a');
		link.href = target;
		document.body.append(link);
		link.click();
	}, href);
	await page.waitForURL(`**${href}`);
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
		await expect(host.page.locator('.party-hub')).toBeVisible();
		await expect(host.page.getByRole('heading', { level: 1, name: 'Composed kitchen' })).toBeVisible();
		await expect(host.page).toHaveURL(/\/party\?room=/);
		roomId = roomIdFromUrl(host.page);
		await expect(host.page.locator('dialog[open]')).toHaveCount(0);
		const created = await getRoom(host, roomId);
		expect(created.name).toBe('Composed kitchen');
		expect(created.host).toBe(true);
		expect(created.members).toHaveLength(1);
		expect(created.members[0]).toMatchObject({ name: e2eUsername, host: true });
		const members = host.page.locator('.members-section');
		await expect(members.locator('.member')).toHaveCount(1);
		await expect(members).toContainText(e2eUsername);
		await expect(members).toContainText('You');
		await expect(members).toContainText('Host');
		const invite = await revealInvite(host.page);
		await member.page.goto(inviteUrl(member, roomId, invite));
		await expect(member.page.getByText(`Join this party as ${e2eSecondUsername}.`)).toBeVisible();
		await member.page.getByRole('button', { name: 'Join this party' }).click();
		// An empty party lands on its hub.
		await expect(member.page.locator('.party-hub')).toBeVisible();
		await expect(member.page).toHaveURL(`${member.origin}/party?room=${roomId}`);
		await expect(member.page.getByRole('heading', { level: 1, name: 'Composed kitchen' })).toBeVisible();
		await expect(members.locator('.member')).toHaveCount(2);
		await expect(members).toContainText(e2eSecondUsername);
		// The host adds a track hidden from Demo B, then a visible one.
		await addTrack(host, roomId, 'trk-121');
		await addTrack(host, roomId, 'trk-101');
		await addTrack(member, roomId, 'trk-102');
		const memberView = await getRoom(member, roomId);
		const hidden = memberView.entries.find((entry) => entry.addedByName === e2eUsername);
		expect(hidden?.track).toBeNull();
		const hostView = await getRoom(host, roomId);
		expect(hostView.entries.find((entry) => entry.id === hidden?.id)?.track?.id).toBe('trk-121');
		// The shared Queue page redacts the hidden title for Demo B.
		await clientGo(member.page, '/queue');
		await expect(member.page.getByRole('heading', { level: 1, name: 'Queue' })).toBeVisible();
		await expect(member.page.locator('.queue-root')).toContainText('Unavailable song');
		await expect(member.page.locator('.queue-root')).not.toContainText('Circuit Bloom');
		await expect(member.page.locator('.queue-root')).toContainText('Paper Orbit');
		// Only the host can stop members adding; the API enforces it too.
		const addSwitch = host.page.getByRole('switch', { name: 'Members can add songs' });
		await expect(addSwitch).toHaveAttribute('aria-checked', 'true');
		await addSwitch.click();
		await expect(addSwitch).toHaveAttribute('aria-checked', 'false');
		const before = await getRoom(member, roomId);
		const refused = await member.ctx.request.post(`/api/v1/party/rooms/${roomId}/queue`, {
			headers: writeHeaders(member),
			data: { trackId: 'trk-102', revision: before.revision }
		});
		expect(refused.status()).toBe(403);
		const addControl = host.page.getByRole('switch', { name: 'Members can control playback' });
		await addControl.click();
		await expect(addControl).toHaveAttribute('aria-checked', 'false');
		const gated = await getRoom(member, roomId);
		const deniedPlay = await member.ctx.request.put(`/api/v1/party/rooms/${roomId}/playback`, {
			headers: writeHeaders(member),
			data: {
				entryId: memberView.entries[1].id,
				playing: true,
				positionMs: 0,
				revision: gated.revision
			}
		});
		expect(deniedPlay.status()).toBe(403);
		await addControl.click();
		await expect(addControl).toHaveAttribute('aria-checked', 'true');
		await addSwitch.click();
		await expect(addSwitch).toHaveAttribute('aria-checked', 'true');
		// A member removes their own entry; the host follows.
		const memberPaper = member.page.locator('.queue-list > li', { hasText: 'Paper Orbit' });
		await expect(memberPaper).toBeVisible();
		await memberPaper.getByRole('button', { name: 'Remove Paper Orbit from queue' }).click();
		await expect(
			member.page.locator('.queue-list > li', { hasText: 'Paper Orbit' })
		).toHaveCount(0);
		// The host removes the hidden entry and reorders the rest.
		await addTrack(member, roomId, 'trk-102');
		await addTrack(host, roomId, 'trk-105');
		await clientGo(host.page, '/queue');
		await expect(host.page.locator('.queue-root')).toContainText('Paper Orbit');
		const hiddenRow = host.page.locator('.queue-list > li', { hasText: 'Circuit Bloom' });
		await hiddenRow.getByRole('button', { name: 'Remove Circuit Bloom from queue' }).click();
		await expect(host.page.locator('.queue-root')).not.toContainText('Circuit Bloom');
		const paperRow = host.page.locator('.queue-list > li', { hasText: 'Paper Orbit' });
		await paperRow.getByRole('button', { name: 'Move Paper Orbit down' }).click();
		await expect(host.page.locator('.queue-list > li').nth(1)).toContainText('Tidal Notions');
		await expect(host.page.locator('.queue-list > li').nth(2)).toContainText('Paper Orbit');
		// Rename reaches every member through the event stream.
		await clientGo(host.page, '/party');
		await clientGo(member.page, '/party');
		await expect(member.page.locator('.party-hub')).toBeVisible();
		await host.page.getByRole('button', { name: 'Rename', exact: true }).click();
		await host.page.getByLabel('Party name').fill('Composed session');
		await host.page.getByRole('button', { name: 'Save name', exact: true }).click();
		await expect(host.page.getByRole('heading', { level: 1, name: 'Composed session' })).toBeVisible();
		await expect(member.page.getByRole('heading', { level: 1, name: 'Composed session' })).toBeVisible();
	} finally {
		if (roomId) await closeRoom(host, roomId);
		await host.ctx.close();
		await member.ctx.close();
	}
});
test('composed: shared playback, member join listening, chip, hidden current track, offline recovery, room end', async ({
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
		const first = await addTrack(host, roomId, 'trk-101');
		let room = await addTrack(host, roomId, 'trk-102');
		room = await addTrack(host, roomId, 'trk-121');
		await selectEntry(host, roomId, first.entries[0].id, true, 0);
		await openHub(host.page, roomId, 'Composed audio');
		await expect(host.page.locator('.player .title')).toHaveText('Glass Meridian');
		await host.page.locator('.player .play').click();
		await expect.poll(async () => (await audioState(host.page)).paused).toBe(false);
		await member.page.goto(inviteUrl(member, roomId, created.invite));
		await member.page.getByRole('button', { name: 'Join this party' }).click();
		await member.page.waitForURL('**/now-playing');
		await expect(member.page.locator('.title-frame h2')).toHaveText('Glass Meridian');
		// The join gesture starts the member's own dedicated room stream.
		await expect.poll(async () => (await audioState(member.page)).paused).toBe(false);
		await expect
			.poll(async () => (await audioState(member.page)).src ?? '')
			.toContain(`/api/v1/party/rooms/${roomId}/entries/`);
		await expect
			.poll(() =>
				member.page.locator('audio').evaluate((audio: HTMLAudioElement) => audio.currentTime)
			)
			.toBeGreaterThan(0);
		// The chip keeps the room session and audio across SPA navigation.
		await member.page.evaluate(() => {
			const link = document.createElement('a');
			link.href = '/';
			document.body.append(link);
			link.click();
		});
		await expect(member.page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
		const chip = member.page.getByRole('link', { name: /^In a party/ });
		await expect(chip).toBeVisible();
		await expect(chip).toContainText('Composed audio');
		await expect(chip).toContainText('Listening');
		await expect.poll(async () => (await audioState(member.page)).paused).toBe(false);
		await chip.click();
		await expect(member.page.locator('.party-hub')).toBeVisible();
		await expect(chip).toHaveCount(0);
		await expect.poll(async () => (await audioState(member.page)).paused).toBe(false);
		// Host pause and resume reach the listener through the shared anchor.
		const hostPlayer = host.page.getByRole('region', { name: 'Player', exact: true });
		await hostPlayer.locator('.play').click();
		await expect.poll(async () => (await audioState(member.page)).paused).toBe(true);
		await hostPlayer.locator('.play').click();
		await expect.poll(async () => (await audioState(member.page)).paused).toBe(false);
		// Next advances the shared anchor.
		await hostPlayer.getByRole('button', { name: 'Next', exact: true }).click();
		await expect(member.page.locator('.player .title')).toHaveText('Paper Orbit');
		await expect(host.page.locator('.player .title')).toHaveText('Paper Orbit');
		// A track hidden from Demo B stays redacted in the shared player.
		await selectEntry(host, roomId, room.entries[2].id, true, 0);
		await expect(host.page.locator('.player .title')).toHaveText('Circuit Bloom');
		await expect(member.page.locator('.player .title')).toHaveText('Unavailable song');
		await expect(member.page.locator('.player .title')).not.toContainText('Circuit Bloom');
		// Return to a visible anchor for the reconnect pass.
		await selectEntry(host, roomId, room.entries[1].id, true, 1000);
		await expect(member.page.locator('.player .title')).toHaveText('Paper Orbit');
		// Offline pauses and releases room audio; reconnecting keeps the room.
		await member.ctx.setOffline(true);
		await expect(member.page.locator('.hub-head .page-header__meta')).toContainText('Offline');
		await expect(
			member.page.getByText('You’re offline. Playback and edits are paused until you reconnect.')
		).toBeVisible();
		await expect.poll(async () => (await audioState(member.page)).paused).toBe(true);
		expect((await audioState(member.page)).src).toBeNull();
		await member.ctx.setOffline(false);
		await expect(member.page.locator('.hub-head .page-header__meta')).not.toContainText(
			'Offline',
			{ timeout: 15_000 }
		);
		// Writes work again after the event stream reconnects.
		await addTrack(member, roomId, 'trk-105');
		await clientGo(member.page, '/queue');
		await expect(member.page.locator('.queue-root')).toContainText('Tidal Notions');
		await clientGo(member.page, '/party');
		// Ending the room clears the member and returns the host home.
		await host.page.getByRole('button', { name: 'End party', exact: true }).click();
		await host.page.getByRole('button', { name: 'End party for everyone', exact: true }).click();
		await expect(host.page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
		await expect(member.page.getByRole('heading', { level: 1, name: 'Party ended' })).toBeVisible();
		await expect.poll(async () => (await audioState(member.page)).paused).toBe(true);
		await member.page.evaluate(() => {
			const link = document.createElement('a');
			link.href = '/';
			document.body.append(link);
			link.click();
		});
		await expect(member.page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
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
		await openHub(host.page, roomId, 'Composed control');
		await openHub(member.page, roomId, 'Composed control');
		// Rotate the invite through the hub; the API-created link is now stale.
		await host.page.getByRole('button', { name: 'Create invite link', exact: true }).click();
		await host.page.getByRole('button', { name: 'New link', exact: true }).click();
		await host.page.getByRole('button', { name: 'Create new link', exact: true }).click();
		const currentInvite = await revealInvite(host.page);
		expect(currentInvite).not.toBe(created.invite);
		// A member can leave and rejoin with the current invite.
		await member.page.getByRole('button', { name: 'Leave party' }).click();
		await member.page.getByRole('button', { name: 'Leave party', exact: true }).last().click();
		await expect(member.page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
		await expect(host.page.locator('.hub-head .page-header__meta')).toContainText('1 person here');
		// The rotated link no longer admits anyone.
		await member.page.goto(inviteUrl(member, roomId, created.invite));
		await member.page.getByRole('button', { name: 'Join this party' }).click();
		await expect(member.page.getByRole('heading', { level: 1, name: 'Invite unavailable' })).toBeVisible();
		await expect(member.page.getByRole('alert')).toContainText(
			'This invite is invalid or has expired.'
		);
		await member.page.goto(inviteUrl(member, roomId, currentInvite));
		await expect(member.page.getByRole('button', { name: 'Join this party' })).toBeVisible();
		await member.page.getByRole('button', { name: 'Join this party' }).click();
		await expect(member.page.locator('.party-hub')).toBeVisible();
		await expect(host.page.locator('.hub-head .page-header__meta')).toContainText('2 people here');
		// Transfer the host seat to Demo B and back; controls follow the seat.
		const memberRow = host.page.locator('[data-people-list] .member', { hasText: e2eSecondUsername });
		await memberRow.getByRole('button', { name: 'Make host', exact: true }).click();
		await host.page
			.getByRole('group', { name: `Confirm hosting ${e2eSecondUsername}` })
			.getByRole('button', { name: 'Make host', exact: true })
			.click();
		await expect(member.page.getByRole('switch', { name: 'Members can add songs' })).toBeVisible({
			timeout: 15_000
		});
		await expect(host.page.getByRole('switch', { name: 'Members can add songs' })).toHaveCount(0);
		await expect(host.page.getByRole('button', { name: 'Leave party' })).toBeVisible();
		const hostRow = member.page.locator('[data-people-list] .member', { hasText: e2eUsername });
		await hostRow.getByRole('button', { name: 'Make host', exact: true }).click();
		await member.page
			.getByRole('group', { name: `Confirm hosting ${e2eUsername}` })
			.getByRole('button', { name: 'Make host', exact: true })
			.click();
		await expect(host.page.getByRole('switch', { name: 'Members can add songs' })).toBeVisible({
			timeout: 15_000
		});
		// A removed session cannot use the current invite to return.
		await host.page
			.locator('[data-people-list] .member', { hasText: e2eSecondUsername })
			.getByRole('button', { name: 'Remove', exact: true })
			.click();
		await host.page
			.getByRole('group', { name: `Confirm removing ${e2eSecondUsername}` })
			.getByRole('button', { name: 'Remove', exact: true })
			.click();
		await expect(member.page.getByRole('heading', { level: 1, name: 'Party ended' })).toBeVisible({
			timeout: 15_000
		});
		await expect(member.page.getByRole('alert')).toContainText('no longer a member');
		await member.page.goto(inviteUrl(member, roomId, currentInvite));
		await member.page.getByRole('button', { name: 'Join this party' }).click();
		await expect(member.page.getByRole('heading', { level: 1, name: 'Invite unavailable' })).toBeVisible();
		// Ending the room returns the host home.
		await host.page.getByRole('button', { name: 'End party', exact: true }).click();
		await host.page.getByRole('button', { name: 'End party for everyone', exact: true }).click();
		await expect(host.page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
		// An unknown room id reaches the terminal state.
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
		await openHub(host.page, roomId, 'Composed conversion');
		await member.page.goto(inviteUrl(member, roomId, created.invite));
		const planResponse = member.page.waitForResponse(
			(response) => new URL(response.url()).pathname.endsWith('/audio')
		);
		const streamResponse = member.page.waitForResponse(
			(response) => new URL(response.url()).pathname.endsWith('/stream')
		);
		await member.page.getByRole('button', { name: 'Join this party' }).click();
		await member.page.waitForURL('**/now-playing');
		const plan = (await (await planResponse).json()) as {
			mode: string;
			basePositionMs: number;
		};
		expect(plan.mode).toBe('progressive');
		const headers = (await streamResponse).headers();
		expect(headers['x-party-playback-mode']).toBe('progressive');
		expect(headers['accept-ranges']).toBe('none');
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
