import {
	expect,
	test,
	type Browser,
	type BrowserContext,
	type Page
} from '@playwright/test';
import { isComposed } from './e2e-env.ts';

test.skip(isComposed, 'Requires the fixture Party rooms.');

// The redesigned Party room: one Invite entry, one people list, one queue
// section with its add-search, and a Now playing card whose Listen choice
// reads in one short line. No duplicated counters or stacked audio blocks.

interface Session {
	ctx: BrowserContext;
	page: Page;
	origin: string;
	csrf: string;
}

interface RoomDto {
	id: string;
	name: string;
	revision: number;
	entries: Array<{ id: string; track: { id: string; title: string } | null }>;
	playback: { entryId: string | null; playing: boolean };
	guestUrl?: string;
}

let sequence = 0;

async function openSession(
	browser: Browser,
	baseURL: string | undefined,
	username: string,
	viewport = { width: 1280, height: 800 },
	contextOptions: { reducedMotion?: 'reduce' | 'no-preference' } = {}
): Promise<Session> {
	if (!baseURL) throw new Error('Fixture base URL is required.');
	const origin = new URL(baseURL).origin;
	const ctx = await browser.newContext({ baseURL, viewport, ...contextOptions });
	await ctx.addInitScript(() => {
		Object.defineProperty(navigator, 'share', { configurable: true, value: undefined });
	});
	sequence += 1;
	const login = await ctx.request.post('/api/v1/auth/password', {
		headers: { Origin: origin },
		data: {
			username,
			password: 'fixture',
			deviceId: `party-redesign-${username}-${sequence}-${Date.now().toString(36)}`
		}
	});
	expect(login.ok(), `sign in ${username}`).toBe(true);
	const state = (await (await ctx.request.get('/api/v1/auth/state')).json()) as {
		csrfToken: string;
	};
	return { ctx, page: await ctx.newPage(), origin, csrf: state.csrfToken };
}

function headers(session: Session): Record<string, string> {
	return { Origin: session.origin, 'X-CSRF-Token': session.csrf };
}

async function createRoom(
	session: Session,
	name: string,
	publicRoom = false
): Promise<{ room: RoomDto; invite: string; guestUrl?: string }> {
	const response = await session.ctx.request.post('/api/v1/party/rooms', {
		headers: headers(session),
		data: publicRoom
			? { name, visibility: 'public', guestLinkMinutes: 120, guestAcknowledgement: true }
			: { name }
	});
	expect(response.status(), 'create room').toBe(201);
	return (await response.json()) as { room: RoomDto; invite: string; guestUrl?: string };
}

async function getRoom(session: Session, roomId: string): Promise<RoomDto> {
	const response = await session.ctx.request.get(`/api/v1/party/rooms/${roomId}`);
	expect(response.ok()).toBe(true);
	return (await response.json()) as RoomDto;
}

async function addTrack(session: Session, roomId: string, trackId: string): Promise<RoomDto> {
	const room = await getRoom(session, roomId);
	const response = await session.ctx.request.post(`/api/v1/party/rooms/${roomId}/queue`, {
		headers: headers(session),
		data: { trackId, revision: room.revision }
	});
	expect(response.ok()).toBe(true);
	return (await response.json()) as RoomDto;
}

async function setPlaying(session: Session, roomId: string, entryId: string): Promise<void> {
	const room = await getRoom(session, roomId);
	const response = await session.ctx.request.put(`/api/v1/party/rooms/${roomId}/playback`, {
		headers: headers(session),
		data: { entryId, playing: true, positionMs: 0, revision: room.revision }
	});
	expect(response.ok()).toBe(true);
}

async function closeRoom(session: Session, roomId: string): Promise<void> {
	try {
		await session.ctx.request.delete(`/api/v1/party/rooms/${roomId}`, {
			headers: headers(session)
		});
	} catch {
		// Cleanup only.
	}
}

async function openRoom(session: Session, roomId: string): Promise<void> {
	await session.page.goto(`/party?room=${roomId}`);
	await expect(session.page.getByRole('heading', { name: 'Queue' })).toBeVisible();
}

const OLD_COPY = [
	'Share invite',
	'Room queue',
	'Who joined',
	'In the room',
	'Invite people',
	'Your audio',
	'Room speaker',
	'Room playback',
	'Everyone follows this.',
	'Room audio is off.',
	'Waiting for the host.'
];

test('one Invite entry, one people list, and no repeated counters', async ({ browser, baseURL }) => {
	const host = await openSession(browser, baseURL, 'demo-a');
	let roomId = '';
	try {
		const created = await createRoom(host, 'Redesign room');
		roomId = created.room.id;
		await openRoom(host, roomId);
		const page = host.page;

		for (const copy of OLD_COPY) {
			await expect(page.getByText(copy, { exact: true }), copy).toHaveCount(0);
		}
		await expect(page.getByText(/spots open/)).toHaveCount(0);

		// Header: the room name, one quiet meta line, exactly one Invite button.
		await expect(page.locator('.connection')).toContainText('listening');
		await expect(page.locator('.connection')).not.toContainText('Online');
		await expect(page.getByRole('button', { name: 'Invite', exact: true })).toHaveCount(1);
		await expect(page.getByRole('button', { name: 'Party settings' })).toBeVisible();

		// The Invite sheet holds the one share surface.
		await page.getByRole('button', { name: 'Invite', exact: true }).click();
		await expect(page.getByRole('dialog')).toBeVisible();
		await expect(page.getByRole('heading', { name: 'Invite' })).toBeVisible();
		await expect(page.getByText('Share invite')).toHaveCount(0);
		await page.keyboard.press('Escape');
		await expect(page.getByRole('dialog')).toBeHidden();

		// One people list; the host appears once; the count is said once, quietly.
		await expect(page.getByRole('heading', { level: 2, name: 'People' })).toHaveCount(1);
		const people = page.locator('[data-people-list]');
		await expect(people.getByText('Demo A', { exact: true })).toHaveCount(1);
		await expect(people).toContainText('1 of 8');
		await expect(page.getByText('1 here')).toHaveCount(0);
	} finally {
		if (roomId) await closeRoom(host, roomId);
		await host.ctx.close();
	}
});

test('there is no host listen hint: the room advances on the server', async ({
	browser,
	baseURL
}) => {
	const host = await openSession(browser, baseURL, 'demo-a');
	const member = await openSession(browser, baseURL, 'demo-b');
	let roomId = '';
	try {
		const created = await createRoom(host, 'Listen hint room');
		roomId = created.room.id;
		const queued = await addTrack(host, roomId, 'trk-101');
		await setPlaying(host, roomId, queued.entries[0].id);
		const join = await member.ctx.request.post(`/api/v1/party/rooms/${roomId}/join`, {
			headers: headers(member),
			data: { invite: created.invite }
		});
		expect(join.ok()).toBe(true);

		await openRoom(host, roomId);
		await openRoom(member, roomId);
		const hint = 'Songs advance while you listen on this device.';

		// Nobody is told the host's device advances the room: the server does.
		await expect(host.page.getByText(hint)).toHaveCount(0);
		await expect(host.page.locator('.listen [role="status"]')).toHaveText('Not listening');
		await expect(host.page.getByRole('button', { name: 'Listen on this device' })).toBeVisible();

		// A member sees the same plain state, and no hint either.
		await expect(member.page.getByText(hint)).toHaveCount(0);
		await expect(member.page.locator('.listen [role="status"]')).toHaveText('Not listening');

		// Listening clears it.
		await host.page.getByRole('button', { name: 'Listen on this device' }).click();
		await expect(host.page.getByText(hint)).toHaveCount(0);
		await expect(host.page.locator('.listen [role="status"]')).toHaveText('Listening', {
			timeout: 15_000
		});
	} finally {
		if (roomId) await closeRoom(host, roomId);
		await host.ctx.close();
		await member.ctx.close();
	}
});

test('add songs expands inline above the queue list', async ({ browser, baseURL }) => {
	const host = await openSession(browser, baseURL, 'demo-a');
	let roomId = '';
	try {
		const created = await createRoom(host, 'Add inline room');
		roomId = created.room.id;
		await openRoom(host, roomId);
		const page = host.page;

		await expect(page.getByPlaceholder('Search your library')).toHaveCount(0);
		await page.getByRole('button', { name: 'Add songs' }).first().click();
		const search = page.getByPlaceholder('Search your library');
		await expect(search).toBeVisible();

		// The search sits inside the Queue section, above its list area.
		const boxes = await page.evaluate(() => {
			const searchBox = document.querySelector('[data-add-search]')?.getBoundingClientRect();
			const emptyBox = document.querySelector('.queue-section .empty-state')?.getBoundingClientRect();
			return { searchY: searchBox?.y ?? -1, emptyY: emptyBox?.y ?? -1 };
		});
		expect(boxes.searchY).toBeLessThan(boxes.emptyY);
		await expect(page.locator('.queue-section')).toContainText('0 of 50 songs');

		await search.fill('Glass Meridian');
		await page.getByRole('button', { name: 'Search', exact: true }).click();
		await page.getByRole('button', { name: 'Add Glass Meridian to the party' }).click();
		await expect(page.locator('.queue-row', { hasText: 'Glass Meridian' })).toBeVisible();
	} finally {
		if (roomId) await closeRoom(host, roomId);
		await host.ctx.close();
	}
});

for (const viewport of [
	{ name: 'phone', width: 390, height: 844 },
	{ name: 'tablet', width: 768, height: 1024 },
	{ name: 'desktop', width: 1024, height: 900 },
	{ name: 'wide', width: 1440, height: 900 }
]) {
	test(`sections stack without voids (${viewport.name})`, async ({ browser, baseURL }) => {
		const host = await openSession(browser, baseURL, 'demo-a', viewport);
		let roomId = '';
		try {
			const created = await createRoom(
				host,
				`Geometry ${viewport.name}`,
				viewport.width >= 1024
			);
			roomId = created.room.id;
			await openRoom(host, roomId);
			const page = host.page;

			const gaps = await page.evaluate(() => {
				const box = (selector: string) => document.querySelector(selector)?.getBoundingClientRect();
				const now = box('.now-card');
				const queue = box('.queue-section');
				const people = box('[data-people-list]');
				return {
					nowToQueue: now && queue ? queue.top - now.bottom : -1,
					queueToPeople: queue && people ? people.top - queue.bottom : -1,
					nowTop: now?.top ?? -1,
					peopleTop: people?.top ?? -1
				};
			});
			expect(gaps.nowToQueue, 'now to queue gap').toBeGreaterThanOrEqual(0);
			expect(gaps.nowToQueue, 'now to queue gap').toBeLessThanOrEqual(48);
			if (viewport.width >= 1024) {
				// Two columns, top-aligned: no stretched row under Now playing.
				expect(Math.abs(gaps.nowTop - gaps.peopleTop), 'columns top-aligned').toBeLessThanOrEqual(1);
			} else {
				expect(gaps.queueToPeople, 'queue to people gap').toBeGreaterThanOrEqual(0);
				expect(gaps.queueToPeople, 'queue to people gap').toBeLessThanOrEqual(48);
			}
			expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(
				viewport.width
			);
		} finally {
			if (roomId) await closeRoom(host, roomId);
			await host.ctx.close();
		}
	});
}

test('320px at 200% text, 44px targets, no input ring, reduced motion, RTL', async ({
	browser,
	baseURL
}) => {
	const still = await openSession(
		browser,
		baseURL,
		'demo-a',
		{ width: 320, height: 568 },
		{ reducedMotion: 'reduce' }
	);
	let roomId = '';
	try {
		const created = await createRoom(still, 'Small text room');
		roomId = created.room.id;
		await openRoom(still, roomId);
		const page = still.page;

		// 200% root text: the room still fits one column with no sideways scroll.
		await page.evaluate(() => {
			document.documentElement.style.fontSize = '32px';
		});
		await page.waitForTimeout(150);
		expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(320);
		await page.evaluate(() => {
			document.documentElement.style.fontSize = '';
		});

		// Header targets are at least 44px tall.
		for (const name of ['Invite', 'Party settings']) {
			const box = await page.getByRole('button', { name }).boundingBox();
			expect(box?.height ?? 0, `${name} height`).toBeGreaterThanOrEqual(44);
		}

		// The search input shows no focus ring.
		await page.getByRole('button', { name: 'Add songs' }).first().click();
		const ring = await page.getByPlaceholder('Search your library').evaluate((input) => {
			input.focus();
			const style = getComputedStyle(input);
			return { outline: style.outlineStyle, width: style.outlineWidth, shadow: style.boxShadow };
		});
		expect(ring.shadow).toBe('none');
		expect(ring.outline === 'none' || ring.width === '0px').toBe(true);

		// Reduced motion: the sheet does not animate.
		await page.getByRole('button', { name: 'Invite', exact: true }).click();
		const animation = await page.getByRole('dialog').evaluate((dialog) => {
			const style = getComputedStyle(dialog);
			return style.animationName;
		});
		expect(animation).toBe('none');
		await page.keyboard.press('Escape');

		// RTL: logical layout keeps everything inside the page.
		await page.evaluate(() => {
			document.documentElement.dir = 'rtl';
		});
		await page.waitForTimeout(150);
		expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(320);
		await expect(page.getByRole('button', { name: 'Invite', exact: true })).toBeVisible();
	} finally {
		if (roomId) await closeRoom(still, roomId);
		await still.ctx.close();
	}
});

test('the room load shifts nothing (CLS 0)', async ({ browser, baseURL }) => {
	const host = await openSession(browser, baseURL, 'demo-a');
	let roomId = '';
	try {
		const created = await createRoom(host, 'CLS room');
		roomId = created.room.id;
		const page = host.page;
		await page.goto(`/party?room=${roomId}`);
		await page.evaluate(() => {
			const w = window as unknown as { __cls: number };
			w.__cls = 0;
			new PerformanceObserver((list) => {
				for (const entry of list.getEntries() as unknown as {
					hadRecentInput: boolean;
					value: number;
				}[]) {
					if (!entry.hadRecentInput) w.__cls += entry.value;
				}
			}).observe({ type: 'layout-shift', buffered: true });
		});
		await expect(page.getByRole('heading', { name: 'Queue' })).toBeVisible();
		await page.waitForTimeout(800);
		const cls = await page.evaluate(
			() => (window as unknown as { __cls: number }).__cls
		);
		expect(cls).toBeLessThanOrEqual(0.001);
	} finally {
		if (roomId) await closeRoom(host, roomId);
		await host.ctx.close();
	}
});

test('the guest page uses the same words', async ({ browser, baseURL }) => {
	const host = await openSession(browser, baseURL, 'demo-a');
	const guestCtx = await browser.newContext({
		baseURL,
		viewport: { width: 390, height: 844 }
	});
	let roomId = '';
	try {
		const created = await createRoom(host, 'Guest words room', true);
		roomId = created.room.id;
		expect(created.guestUrl, 'fixture public room has a guest link').toBeTruthy();
		const guest = await guestCtx.newPage();
		await guest.goto(created.guestUrl!);
		await guest.getByLabel('Your name').fill('Sam');
		await guest.getByRole('button', { name: 'Join this party' }).click();
		await expect(guest.getByRole('heading', { name: 'Guest words room' })).toBeVisible();
		await expect(guest.getByRole('heading', { level: 2, name: 'Now playing' })).toBeVisible();
		await expect(guest.getByRole('heading', { level: 2, name: 'Queue' })).toBeVisible();
		await expect(guest.getByRole('heading', { level: 2, name: 'People' })).toBeVisible();
		await expect(guest.locator('.connection')).toContainText('listening');
		await expect(guest.locator('[data-guest-now]')).toContainText('Nothing playing');
		await expect(guest.getByText('In the room')).toHaveCount(0);
		await expect(guest.locator('[data-guest-now]')).not.toContainText('Waiting');
	} finally {
		if (roomId) await closeRoom(host, roomId);
		await host.ctx.close();
		await guestCtx.close();
	}
});

test('a song that is already queued says so and is never queued twice', async ({ browser, baseURL }) => {
	const host = await openSession(browser, baseURL, 'demo-a');
	let roomId = '';
	try {
		const created = await createRoom(host, 'Once only');
		roomId = created.room.id;
		await openRoom(host, roomId);
		const page = host.page;
		await page.getByRole('button', { name: 'Add songs' }).first().click();
		await page.getByPlaceholder('Search your library').fill('Glass Meridian');
		await page.getByRole('button', { name: 'Search', exact: true }).click();
		await page.getByRole('button', { name: 'Add Glass Meridian to the party' }).click();

		// The result now reads "In queue" and stays that way; tapping it adds nothing.
		const queued = page.getByRole('button', { name: 'Glass Meridian is in the queue' });
		await expect(queued).toBeVisible();
		await expect(queued).toHaveText(/In queue/);
		await expect(queued).toHaveAttribute('aria-disabled', 'true');
		await expect(page.locator('.queue-row', { hasText: 'Glass Meridian' })).toHaveCount(1);

		// The server refuses a second copy whoever sends it.
		let room = await getRoom(host, roomId);
		const trackId = room.entries[0].track!.id;
		const again = await host.ctx.request.post(`/api/v1/party/rooms/${roomId}/queue`, {
			headers: headers(host),
			data: { trackId, revision: room.revision }
		});
		expect(again.status()).toBe(409);
		expect(((await again.json()) as { error: { code: string } }).error.code).toBe('already_queued');
		room = await getRoom(host, roomId);
		expect(room.entries).toHaveLength(1);

		// Once the room has moved past it, the song can be queued again.
		room = await addTrack(host, roomId, 'trk-102');
		await setPlaying(host, roomId, room.entries[1].id);
		await expect(page.getByRole('button', { name: 'Add Glass Meridian to the party' })).toBeVisible();
	} finally {
		if (roomId) await closeRoom(host, roomId);
		await host.ctx.close();
	}
});
