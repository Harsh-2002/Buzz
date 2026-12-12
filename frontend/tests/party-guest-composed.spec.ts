import { startParty } from './party-start.ts';
import {
	expect,
	test,
	type Browser,
	type BrowserContext,
	type Page,
	type Request as PwRequest
} from '@playwright/test';
import { e2ePassword, e2eUsername, isComposed } from './e2e-env.ts';

test.skip(
	!isComposed,
	'Requires the composed Go service (MUSIC_FIXTURES=1) and its fixture Jellyfin.'
);

// Start the Go service with an http MUSIC_PUBLIC_ORIGIN, or with
// MUSIC_TRUSTED_PROXIES set (it refuses guests on https without it).
//
// The Go service limits joins to 10 a minute per address and counts invalid
// attempts too, so these tests join sparingly (about six times in all).

interface Host {
	ctx: BrowserContext;
	page: Page;
	origin: string;
	csrf: string;
	rooms: string[];
}

let sequence = 0;

async function openHost(browser: Browser, baseURL: string | undefined): Promise<Host> {
	if (!baseURL) throw new Error('Composed base URL is required.');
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
			username: e2eUsername,
			password: e2ePassword,
			deviceId: `party-guest-composed-${sequence}-${Date.now().toString(36)}`
		}
	});
	expect(login.ok(), 'sign in').toBe(true);
	const state = (await (await ctx.request.get('/api/v1/auth/state')).json()) as { csrfToken: string };
	return { ctx, page: await ctx.newPage(), origin, csrf: state.csrfToken, rooms: [] };
}

function writeHeaders(host: Host): Record<string, string> {
	return { Origin: host.origin, 'X-CSRF-Token': host.csrf };
}

async function getRoom(host: Host, roomId: string) {
	const response = await host.ctx.request.get(`/api/v1/party/rooms/${roomId}`);
	expect(response.ok()).toBe(true);
	return response.json();
}

async function addTrack(host: Host, roomId: string, trackId: string) {
	const room = await getRoom(host, roomId);
	const response = await host.ctx.request.post(`/api/v1/party/rooms/${roomId}/queue`, {
		headers: writeHeaders(host),
		data: { trackId, revision: room.revision }
	});
	expect(response.ok()).toBe(true);
	return response.json();
}

async function setPlayback(host: Host, roomId: string, entryId: string, playing: boolean) {
	const room = await getRoom(host, roomId);
	const response = await host.ctx.request.put(`/api/v1/party/rooms/${roomId}/playback`, {
		headers: writeHeaders(host),
		data: { entryId, playing, positionMs: 0, revision: room.revision }
	});
	expect(response.ok()).toBe(true);
	return response.json();
}

async function cleanup(host: Host, ...others: BrowserContext[]): Promise<void> {
	const open = new URL(host.page.url(), 'http://x').searchParams.get('room');
	const rooms = new Set([...host.rooms, ...(open ? [open] : [])]);
	for (const id of rooms) {
		await host.ctx.request
			.delete(`/api/v1/party/rooms/${id}`, { headers: writeHeaders(host) })
			.catch(() => undefined);
	}
	for (const ctx of [host.ctx, ...others]) await ctx.close().catch(() => undefined);
}

/** The guest URL as the host copied it, on this origin so the test needs no public-origin config. */
function guestUrlFor(origin: string, copied: string): string {
	const link = new URL(copied);
	expect(link.pathname).toBe('/party');
	expect(link.searchParams.get('guest')).toBe('1');
	expect(link.hash).toMatch(/^#pg_[A-Za-z0-9_-]+$/);
	return `${origin}${link.pathname}${link.search}${link.hash}`;
}

async function createGuestRoomInUi(host: Host, name: string): Promise<{ roomId: string; copied: string }> {
	await startParty(host.page, name, { guest: true });
	const copied = await host.page.getByLabel('Link to share').inputValue();
	const roomId = new URL(host.page.url()).searchParams.get('room') ?? '';
	expect(roomId).not.toBe('');
	host.rooms.push(roomId);
	return { roomId, copied };
}

test('composed: a guest joins from a shared link, follows the room, and is removed', async ({
	browser,
	baseURL
}) => {
	const host = await openHost(browser, baseURL);
	const guestCtx = await browser.newContext({ baseURL, viewport: { width: 390, height: 844 } });
	try {
		const { roomId, copied } = await createGuestRoomInUi(host, 'Composed guests');
		const guestUrl = guestUrlFor(host.origin, copied);
		const panel = host.page.locator('[data-guest-panel]');
		// createGuestRoomInUi already opened the Invite sheet to read the link.
		await expect(panel.locator('[data-guest-count]')).toHaveText('0 of 6 guests');

		const guest = await guestCtx.newPage();
		await guest.goto(guestUrl);
		await expect(guest.getByRole('heading', { level: 1, name: 'Join this party' })).toBeVisible();
		await expect.poll(() => new URL(guest.url()).hash).toBe('');
		await guest.getByLabel('Your name').fill('Sam');
		await guest.getByRole('button', { name: 'Join this party' }).click();
		await expect(guest.getByRole('heading', { level: 1, name: 'Composed guests' })).toBeVisible();
		await expect(guest.locator('.connection')).toContainText('listening');
		// Phone listening is on from the link's creation: no speaker line,
		// and the guest's own audio element is already mounted.
		await expect(guest.locator('[data-guest-now]')).not.toContainText("Playing on the host's speaker.");
		await expect(guest.locator('[data-guest-audio]')).toHaveCount(1);

		await expect(panel.locator('[data-guest-count]')).toHaveText('1 of 6 guests');
		const member = host.page.locator('.member', { hasText: 'Sam' });
		await expect(member.locator('.tag--guest')).toHaveText('Guest');

		// The real server carries only display strings to the guest.
		const first = (await addTrack(host, roomId, 'trk-101')).entries[0];
		await expect(guest.getByRole('listitem').filter({ hasText: first.track.title })).toBeVisible();
		await setPlayback(host, roomId, first.id, true);
		await expect(guest.locator('[data-guest-title]')).toHaveText(first.track.title);
		const guestRead = await guestCtx.request.get(`/api/v1/party/rooms/${roomId}/guest`);
		expect(guestRead.ok()).toBe(true);
		const text = JSON.stringify(await guestRead.json());
		expect(text).not.toContain('trk-101');
		expect(text).not.toContain(e2eUsername);

		// A guest page reload has no fragment; the cookie brings the seat back.
		await guest.reload();
		await expect(guest.getByRole('heading', { level: 1, name: 'Composed guests' })).toBeVisible();

		await host.page.keyboard.press('Escape');
		await member.getByRole('button', { name: 'Remove', exact: true }).click();
		await member.getByRole('button', { name: 'Remove', exact: true }).last().click();
		await expect(guest.getByRole('heading', { level: 1, name: 'You were removed' })).toBeVisible();
		await host.page.getByRole('button', { name: 'Invite', exact: true }).click();
		await expect(panel.locator('[data-guest-count]')).toHaveText('0 of 6 guests');
		await host.page.keyboard.press('Escape');

		// Let back in: the same guest context (identity cookie and the
		// original room cookie, nothing cleared) is offered the one-tap
		// join on a fresh landing and rejoins.
		const joined = host.page.locator('[data-joined-list]');
		await joined.locator('summary').click();
		await joined.getByRole('button', { name: 'Let back in' }).click();
		await guest.goto('about:blank');
		await guest.goto(guestUrl);
		await expect(guest.getByRole('button', { name: /Join as Sam/ })).toBeVisible();
		await guest.getByRole('button', { name: /Join as Sam/ }).click();
		await expect(guest.getByRole('heading', { level: 1, name: 'Composed guests' })).toBeVisible();
	} finally {
		await cleanup(host, guestCtx);
	}
});

test('composed: the invite stays out of the URL, storage and every request but the join body', async ({
	browser,
	baseURL
}) => {
	const host = await openHost(browser, baseURL);
	const guestCtx = await browser.newContext({ baseURL, viewport: { width: 390, height: 844 } });
	try {
		const { roomId, copied } = await createGuestRoomInUi(host, 'Composed secret');
		const guestUrl = guestUrlFor(host.origin, copied);
		const secret = new URL(guestUrl).hash.slice(1);
		const guest = await guestCtx.newPage();
		const requests: PwRequest[] = [];
		guest.on('request', (request) => requests.push(request));

		await guest.goto(guestUrl);
		await expect(guest.getByRole('heading', { level: 1, name: 'Join this party' })).toBeVisible();
		await expect.poll(() => new URL(guest.url()).hash).toBe('');
		await guest.getByLabel('Your name').fill('Ivy');
		await guest.getByRole('button', { name: 'Join this party' }).click();
		await expect(guest.getByRole('heading', { level: 1, name: 'Composed secret' })).toBeVisible();

		const joins = requests.filter((request) => request.url().endsWith('/guest/join'));
		expect(joins).toHaveLength(1);
		expect(JSON.parse(joins[0].postData() ?? '{}')).toEqual({ invite: secret, name: 'Ivy' });
		for (const request of requests) {
			expect(request.url()).not.toContain(secret);
			if (request !== joins[0]) expect(request.postData() ?? '').not.toContain(secret);
			expect((await request.allHeaders()).referer ?? '').not.toContain('pg_');
		}
		const base = `/api/v1/party/rooms/${roomId}/guest`;
		const allowed = new Set([
			'GET /api/v1/auth/state',
			'GET /api/v1/party/guest/identity',
			`GET ${base}/session`,
			`GET ${base}`,
			`POST ${base}/join`,
			`GET ${base}/events`
		]);
		for (const request of requests) {
			const url = new URL(request.url());
			if (!url.pathname.startsWith('/api/')) continue;
			expect(allowed, `${request.method()} ${url.pathname}`).toContain(`${request.method()} ${url.pathname}`);
		}

		const stored = await guest.evaluate(() => ({
			local: JSON.stringify(Object.fromEntries(Object.entries(localStorage))),
			session: JSON.stringify(Object.fromEntries(Object.entries(sessionStorage))),
			html: document.documentElement.outerHTML
		}));
		expect(stored.local).not.toContain(secret);
		expect(stored.session).not.toContain(secret);
		expect(stored.html).not.toContain(secret);

		// The guest cookie opens guest routes only: the member API stays closed to it.
		for (const path of ['/api/v1/auth/state', '/api/v1/library/albums', `/api/v1/party/rooms/${roomId}`]) {
			const response = await guestCtx.request.get(path);
			const body = await response.text();
			expect(body, path).not.toContain('Composed secret');
			if (path === '/api/v1/auth/state') expect(JSON.parse(body).authenticated).toBe(false);
			else expect([401, 404], path).toContain(response.status());
		}
	} finally {
		await cleanup(host, guestCtx);
	}
});

test('composed: rotating the link ends the old one with one generic message, and turning guests off ends sessions', async ({
	browser,
	baseURL
}) => {
	const host = await openHost(browser, baseURL);
	const oldCtx = await browser.newContext({ baseURL, viewport: { width: 390, height: 844 } });
	const insideCtx = await browser.newContext({ baseURL, viewport: { width: 390, height: 844 } });
	try {
		const { copied } = await createGuestRoomInUi(host, 'Composed rotate');
		const guestUrl = guestUrlFor(host.origin, copied);
		const panel = host.page.locator('[data-guest-panel]');

		const inside = await insideCtx.newPage();
		await inside.goto(guestUrl);
		await inside.getByLabel('Your name').fill('Ines');
		await inside.getByRole('button', { name: 'Join this party' }).click();
		await expect(inside.getByRole('heading', { level: 1, name: 'Composed rotate' })).toBeVisible();

		await panel.getByRole('button', { name: 'Done' }).click();
		await panel.getByRole('button', { name: 'New link' }).click();
		await panel.getByRole('button', { name: 'Make new link' }).click();
		const fresh = await panel.getByLabel('Link to share').inputValue();
		expect(fresh).not.toBe(copied);

		const old = await oldCtx.newPage();
		await old.goto(guestUrl);
		await old.getByLabel('Your name').fill('Late');
		await old.getByRole('button', { name: 'Join this party' }).click();
		await expect(old.getByRole('heading', { level: 1, name: 'This link isn’t working' })).toBeVisible();
		await expect(inside.getByRole('heading', { level: 1, name: 'Composed rotate' })).toBeVisible();

		await panel.getByRole('button', { name: 'Done' }).click();
		await panel.getByRole('button', { name: 'Turn off link' }).click();
		await panel.getByRole('button', { name: 'Turn off link', exact: true }).click();
		await expect(panel.locator('[data-guest-status]')).toContainText('Only the party link works right now');
		await expect(inside.getByRole('heading', { level: 1, name: 'The host made this party private' })).toBeVisible();
	} finally {
		await cleanup(host, oldCtx, insideCtx);
	}
});

test('composed: ending the room reaches an active guest as ended, not private', async ({
	browser,
	baseURL
}) => {
	const host = await openHost(browser, baseURL);
	const guestCtx = await browser.newContext({ baseURL, viewport: { width: 390, height: 844 } });
	try {
		const { roomId, copied } = await createGuestRoomInUi(host, 'Composed ending');
		const guestUrl = guestUrlFor(host.origin, copied);
		const guest = await guestCtx.newPage();
		await guest.goto(guestUrl);
		await guest.getByLabel('Your name').fill('Ines');
		await guest.getByRole('button', { name: 'Join this party' }).click();
		await expect(guest.getByRole('heading', { level: 1, name: 'Composed ending' })).toBeVisible();

		// The Go service ends the guest stream with its own reason and the
		// following 401 carries it too: the guest must read "ended" here,
		// not the private-switch wording a minute ago would have guessed.
		const room = await getRoom(host, roomId);
		const ended = await host.ctx.request.delete(`/api/v1/party/rooms/${roomId}`, {
			headers: writeHeaders(host),
			data: { revision: room.revision }
		});
		expect(ended.ok()).toBe(true);
		await expect(guest.getByRole('heading', { level: 1, name: 'The party has ended' })).toBeVisible();
		await expect(guest.locator('[data-guest-end="ended"]')).toBeVisible();
		await expect(guest.getByRole('heading', { level: 1, name: 'private' })).toHaveCount(0);
	} finally {
		await cleanup(host, guestCtx);
	}
});

test('composed: a remembered guest rejoins with one tap, and the host list follows', async ({
	browser,
	baseURL
}) => {
	const host = await openHost(browser, baseURL);
	const guestCtx = await browser.newContext({ baseURL, viewport: { width: 390, height: 844 } });
	try {
		const { roomId, copied } = await createGuestRoomInUi(host, 'Composed remembered');
		const guestUrl = guestUrlFor(host.origin, copied);
		const guest = await guestCtx.newPage();
		await guest.goto(guestUrl);
		await guest.getByLabel('Your name').fill('Rae');
		await guest.getByRole('button', { name: 'Join this party' }).click();
		await expect(guest.getByRole('heading', { level: 1, name: 'Composed remembered' })).toBeVisible();

		// The Go joined list carries the guest to the host.
		const joined = host.page.locator('[data-joined-list]');
		await expect(joined.locator('.person', { hasText: 'Rae' })).toContainText('Guest');

		// Leave and return: the identity cookie brings a one-tap join.
		await guest.getByRole('button', { name: 'Leave party' }).click();
		await guest.getByRole('button', { name: 'Leave party' }).last().click();
		await expect(guest.getByRole('heading', { level: 1, name: 'You left this party' })).toBeVisible();
		await guest.goto(guestUrl);
		await expect(guest.getByRole('button', { name: /Join as Rae/ })).toBeVisible();
		await guest.getByRole('button', { name: /Join as Rae/ }).click();
		await expect(guest.getByRole('heading', { level: 1, name: 'Composed remembered' })).toBeVisible();

		// Renaming in the room reaches the host's lists.
		await guest.getByRole('button', { name: 'Change name' }).click();
		await guest.getByLabel('Your name').fill('Rae Two');
		await guest.getByRole('button', { name: 'Save name' }).click();
		await expect(host.page.locator('.member', { hasText: 'Rae Two' })).toBeVisible();
		expect(roomId).not.toBe('');
	} finally {
		await cleanup(host, guestCtx);
	}
});

test('composed: the guest page shell is private, unindexed and runs only hashed inline scripts', async ({
	request
}) => {
	const shell = await request.get('/party?room=room_x&guest=1');
	expect(shell.status()).toBe(200);
	const headers = shell.headers();
	expect(headers['cache-control']).toBe('no-store');
	expect(headers['referrer-policy']).toBe('no-referrer');
	expect(headers['x-robots-tag']).toBe('noindex, nofollow');
	const script = /(?:^|;\s*)script-src ([^;]*)/.exec(headers['content-security-policy'] ?? '')?.[1] ?? '';
	expect(script).toContain("'self'");
	expect(script).not.toContain("'unsafe-inline'");
	const inline = [...(await shell.text()).matchAll(/<script(\s[^>]*)?>([\s\S]*?)<\/script>/gi)].filter(
		(match) => !/\ssrc\s*=/i.test(match[1] ?? '')
	);
	expect(inline.length).toBeGreaterThanOrEqual(3);
	const { createHash } = await import('node:crypto');
	for (const match of inline) {
		expect(script).toContain(`'sha256-${createHash('sha256').update(match[2]).digest('base64')}'`);
	}

	// The member shell keeps the ordinary cache policy and is not marked noindex.
	const home = await request.get('/library/albums');
	expect(home.headers()['cache-control']).toBe('no-cache');
	expect(home.headers()['x-robots-tag']).toBeUndefined();
});

test('composed: a guest listens on this phone from the join, and the host switch controls it live', async ({ browser, baseURL }) => {
	const host = await openHost(browser, baseURL);
	const guestCtx = await browser.newContext({ baseURL, viewport: { width: 390, height: 844 } });
	try {
		const { roomId, copied } = await createGuestRoomInUi(host, 'Composed listening');
		const guestUrl = guestUrlFor(host.origin, copied);
		const panel = host.page.locator('[data-guest-panel]');
		const toggle = panel.getByRole('switch', { name: 'Listen on their phones' });
		// On from the moment the link was created.
		await expect(toggle).toHaveAttribute('aria-checked', 'true');

		const guest = await guestCtx.newPage();
		await guest.goto(guestUrl);
		await guest.getByLabel('Your name').fill('Sam');
		await guest.getByRole('button', { name: 'Join this party' }).click();
		await expect(guest.getByRole('heading', { level: 1, name: 'Composed listening' })).toBeVisible();
		// Already listening on this phone: no tap needed.
		await expect(guest.locator('[data-guest-audio]')).toHaveCount(1);

		const first = (await addTrack(host, roomId, 'trk-101')).entries[0];
		await setPlayback(host, roomId, first.id, true);
		await expect(guest.locator('[data-guest-title]')).toHaveText(first.track.title);
		await expect.poll(async () => {
			return guest.evaluate(() => {
				const audio = document.querySelector<HTMLAudioElement>('[data-guest-audio]');
				return audio ? { paused: audio.paused, currentTime: audio.currentTime } : null;
			});
		}).toMatchObject({ paused: false });
		await expect.poll(async () => {
			const state = await guest.evaluate(() => {
				const audio = document.querySelector<HTMLAudioElement>('[data-guest-audio]');
				return audio?.currentTime ?? 0;
			});
			return state;
		}).toBeGreaterThan(0.5);
		await expect(guest.locator('[data-guest-listen]')).toContainText('Listening');

		// Turning it off stops the guest's audio and shows the speaker line;
		// turning it back on starts it again without a tap on the guest side.
		await toggle.click();
		await expect(toggle).toHaveAttribute('aria-checked', 'false');
		await expect(guest.locator('[data-guest-audio]')).toHaveCount(0);
		await expect(guest.locator('[data-guest-now]')).toContainText("Playing on the host's speaker.");
		await toggle.click();
		await expect(toggle).toHaveAttribute('aria-checked', 'true');
		await expect.poll(async () => {
			return guest.evaluate(() => {
				const audio = document.querySelector<HTMLAudioElement>('[data-guest-audio]');
				return audio ? audio.paused : null;
			});
		}).toBe(false);
	} finally {
		await cleanup(host, guestCtx);
	}
});
