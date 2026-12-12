import {
	expect,
	test,
	type Browser,
	type BrowserContext,
	type Page
} from '@playwright/test';
import { isComposed } from './e2e-env.ts';

test.skip(isComposed, 'Requires the fixture Party rooms and the long-name fixture listener.');

// Overflow, artwork widths, search layout and keyboard focus in the Party room.

interface Session {
	ctx: BrowserContext;
	page: Page;
	origin: string;
	csrf: string;
}

interface Room {
	id: string;
	revision: number;
	entries: { id: string }[];
}

let sequence = 0;

async function openSession(
	browser: Browser,
	baseURL: string | undefined,
	username: string,
	viewport: { width: number; height: number }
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
			deviceId: `party-polish-${username}-${sequence}-${Date.now().toString(36)}`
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

async function getRoom(session: Session, roomId: string): Promise<Room> {
	const response = await session.ctx.request.get(`/api/v1/party/rooms/${roomId}`);
	expect(response.ok()).toBe(true);
	return (await response.json()) as Room;
}

async function createRoom(
	session: Session,
	name: string
): Promise<{ room: Room; invite: string }> {
	const response = await session.ctx.request.post('/api/v1/party/rooms', {
		headers: headers(session),
		data: { name }
	});
	expect(response.status()).toBe(201);
	return (await response.json()) as { room: Room; invite: string };
}

async function join(session: Session, roomId: string, invite: string): Promise<void> {
	const response = await session.ctx.request.post(`/api/v1/party/rooms/${roomId}/join`, {
		headers: headers(session),
		data: { invite }
	});
	expect(response.ok()).toBe(true);
}

async function addTrack(session: Session, roomId: string, trackId: string): Promise<Room> {
	const room = await getRoom(session, roomId);
	const response = await session.ctx.request.post(`/api/v1/party/rooms/${roomId}/queue`, {
		headers: headers(session),
		data: { trackId, revision: room.revision }
	});
	expect(response.ok()).toBe(true);
	return (await response.json()) as Room;
}

async function setPlayback(session: Session, roomId: string, entryId: string): Promise<void> {
	const room = await getRoom(session, roomId);
	const response = await session.ctx.request.put(`/api/v1/party/rooms/${roomId}/playback`, {
		headers: headers(session),
		data: { entryId, playing: false, positionMs: 0, revision: room.revision }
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

async function openRoom(session: Session, roomId: string, settle = false): Promise<void> {
	await session.page.goto(`/party?room=${roomId}`);
	await expect(session.page.getByRole('heading', { name: 'Queue' })).toBeVisible();
	await expect(session.page.locator('.connection')).toContainText('listening');
	// A member going online bumps the room revision; write only once the page
	// has seen it, or the write trips the server's conflict path.
	if (settle) await expect(session.page.locator('.member .presence.away')).toHaveCount(0);
}

async function overflow(page: Page): Promise<number> {
	return page.evaluate(
		() => document.documentElement.scrollWidth - document.documentElement.clientWidth
	);
}

for (const width of [320, 390, 1024]) {
	test(`a long unbroken member name never widens the room (${width}px)`, async ({
		browser,
		baseURL
	}) => {
		const height = width >= 1024 ? 768 : 844;
		const host = await openSession(browser, baseURL, 'demo-a', { width, height });
		const long = await openSession(browser, baseURL, 'demo-long', { width, height });
		let roomId = '';
		try {
			const created = await createRoom(host, 'Long names');
			roomId = created.room.id;
			await join(long, roomId, created.invite);
			await addTrack(host, roomId, 'trk-101');
			const withLong = await addTrack(long, roomId, 'trk-102');
			await setPlayback(host, roomId, withLong.entries[1].id);

			// Host view: the long name is a member, an "Added by" line, and the
			// "now playing" added-by line; the host also sees member actions.
			await openRoom(host, roomId);
			await expect(host.page.locator('.member-name', { hasText: 'a.very.long' })).toBeVisible();
			await expect(host.page.locator('.added-line')).toContainText('a.very.long');
			expect(await overflow(host.page), 'host view').toBeLessThanOrEqual(0);

			// Host actions confirm with the name in the sentence.
			await host.page
				.locator('.member', { hasText: 'a.very.long' })
				.getByRole('button', { name: 'Remove' })
				.click();
			await expect(host.page.locator('.confirm', { hasText: 'a.very.long' })).toBeVisible();
			expect(await overflow(host.page), 'host confirm').toBeLessThanOrEqual(0);

			// The long-named listener's own view: "You" tag, queue meta.
			await openRoom(long, roomId);
			expect(await overflow(long.page), 'member view').toBeLessThanOrEqual(0);

			// And as host of their own room, with the name on the page and in the notice.
			const own = await createRoom(long, 'Own room');
			try {
				await long.page.goto(`/party?room=${own.room.id}`);
				await expect(long.page.getByRole('heading', { name: 'Queue' })).toBeVisible();
				expect(await overflow(long.page), 'host of own room').toBeLessThanOrEqual(0);
			} finally {
				await closeRoom(long, own.room.id);
			}
		} finally {
			if (roomId) await closeRoom(host, roomId);
			await host.ctx.close();
			await long.ctx.close();
		}
	});
}

test('room artwork only requests widths the server serves', async ({ browser, baseURL }) => {
	const host = await openSession(browser, baseURL, 'demo-a', { width: 1280, height: 800 });
	let roomId = '';
	try {
		const created = await createRoom(host, 'Cover art');
		roomId = created.room.id;
		await addTrack(host, roomId, 'trk-101');
		const room = await addTrack(host, roomId, 'trk-105');
		await setPlayback(host, roomId, room.entries[0].id);

		const art: { url: string; status: number }[] = [];
		host.page.on('response', (response) => {
			const url = new URL(response.url());
			if (url.pathname.startsWith('/api/v1/art/')) {
				art.push({ url: `${url.pathname}${url.search}`, status: response.status() });
			}
		});
		await openRoom(host, roomId);
		await expect(host.page.locator('.now-art img')).toBeVisible();
		await expect(host.page.locator('.queue-art img').first()).toBeVisible();

		expect(art.length).toBeGreaterThan(0);
		expect(art.filter((entry) => entry.status >= 400)).toEqual([]);
		for (const entry of art) {
			expect(entry.url).toMatch(/[?&]w=(160|320|640|1024)(&|$)/);
		}
	} finally {
		if (roomId) await closeRoom(host, roomId);
		await host.ctx.close();
	}
});

for (const viewport of [
	{ name: 'desktop', width: 1280, height: 800 },
	{ name: 'phone', width: 390, height: 844 }
]) {
	test(`searching for songs does not shift the queue or people (${viewport.name})`, async ({
		browser,
		baseURL
	}) => {
		const host = await openSession(browser, baseURL, 'demo-a', viewport);
		let roomId = '';
		try {
			const created = await createRoom(host, 'Stable search');
			roomId = created.room.id;
			await openRoom(host, roomId);
			const page = host.page;
			await page.getByRole('button', { name: 'Add songs' }).first().click();
			const search = page.getByPlaceholder('Search your library');
			await expect(search).toBeVisible();

			const probe = async () =>
				page.evaluate(() => {
					const top = (selector: string) =>
						Math.round(document.querySelector(selector)?.getBoundingClientRect().top ?? -1) +
						window.scrollY;
					return {
						queue: top('.queue-section .empty-state'),
						people: top('[data-people-list]')
					};
				});
			const before = await probe();
			expect(before.queue).toBeGreaterThan(0);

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
				}).observe({ type: 'layout-shift', buffered: false });
			});

			await search.fill('er');
			await expect(page.locator('.result-row').first()).toBeVisible();
			expect(await page.locator('.result-row').count()).toBeGreaterThan(3);
			await page.waitForTimeout(500);

			expect(await probe()).toEqual(before);
			const cls = await page.evaluate(() => (window as unknown as { __cls: number }).__cls);
			expect(cls).toBeLessThanOrEqual(0.001);
		} finally {
			if (roomId) await closeRoom(host, roomId);
			await host.ctx.close();
		}
	});
}

test('row controls keep keyboard focus after Select and Move', async ({ browser, baseURL }) => {
	const host = await openSession(browser, baseURL, 'demo-a', { width: 390, height: 844 });
	let roomId = '';
	try {
		const created = await createRoom(host, 'Keyboard focus');
		roomId = created.room.id;
		await addTrack(host, roomId, 'trk-101');
		await addTrack(host, roomId, 'trk-102');
		await addTrack(host, roomId, 'trk-105');
		const page = host.page;
		await openRoom(host, roomId, true);

		const rowTitles = () => page.locator('.queue-row .queue-title').allInnerTexts();
		const first = (await rowTitles())[0].replace(/Now playing/i, '').trim();
		const second = (await rowTitles())[1].replace(/Now playing/i, '').trim();

		const activeRow = () =>
			page.evaluate(() => {
				const active = document.activeElement;
				const row = active?.closest('.queue-row');
				return {
					tag: active?.tagName ?? '',
					label: active?.getAttribute('aria-label') ?? '',
					rowTitle: row?.querySelector('.queue-title')?.textContent?.trim() ?? ''
				};
			});

		// Move down, activated from the keyboard.
		await page.getByRole('button', { name: `More actions for ${first}` }).focus();
		await page.keyboard.press('Enter');
		const down = page.getByRole('button', { name: `Move ${first} down` });
		await expect(down).toBeVisible();
		await down.focus();
		await page.keyboard.press('Enter');
		await expect(page.locator('.queue-row .queue-title').nth(1)).toContainText(first);
		await expect.poll(async () => (await activeRow()).tag).toBe('BUTTON');
		let active = await activeRow();
		expect(active.rowTitle).toContain(first);
		expect(active.label).toBe(`Move ${first} down`);

		// Move down again, past the end: focus stays on the row, on a live control.
		await page.keyboard.press('Enter');
		await expect(page.locator('.queue-row .queue-title').nth(2)).toContainText(first);
		await expect.poll(async () => (await activeRow()).tag).toBe('BUTTON');
		active = await activeRow();
		expect(active.rowTitle).toContain(first);
		expect(active.label).not.toBe('');

		// Select (play this song), from the keyboard.
		const select = page.getByRole('button', { name: `Select ${second}` });
		await select.focus();
		await page.keyboard.press('Enter');
		await expect(page.locator('.queue-row.is-current .queue-title')).toContainText(second);
		await expect.poll(async () => (await activeRow()).tag).toBe('BUTTON');
		active = await activeRow();
		expect(active.rowTitle).toContain(second);
	} finally {
		if (roomId) await closeRoom(host, roomId);
		await host.ctx.close();
	}
});

test('Party cards are quiet outlines with no eyebrow, from 1024 to mobile', async ({ browser, baseURL }) => {
	for (const viewport of [
		{ width: 1440, height: 900 },
		{ width: 1280, height: 800 },
		{ width: 1024, height: 768 },
		{ width: 390, height: 844 }
	]) {
		const host = await openSession(browser, baseURL, 'demo-a', viewport);
		let roomId = '';
		try {
			// The lobby, then a guest room with its guest panel.
			await host.page.goto('/party');
			await expect(host.page.getByRole('heading', { level: 1, name: 'Party' })).toBeVisible();
			await expect(host.page.locator('.page-header__eyebrow')).toHaveCount(0);

			const created = await host.ctx.request.post('/api/v1/party/rooms', {
				headers: headers(host),
				data: { name: 'Quiet room', visibility: 'public', guestAcknowledgement: true }
			});
			expect(created.status()).toBe(201);
			roomId = (await created.json()).room.id as string;
			await host.page.goto(`/party?room=${roomId}`);
			await expect(host.page.getByRole('heading', { level: 1, name: 'Quiet room' })).toBeVisible();
			await expect(host.page.locator('.page-header__eyebrow')).toHaveCount(0);

			const cards = host.page.locator('.now-card, [data-guest-panel] .link-card, [data-guest-panel] .confirm');
			await expect(host.page.locator('.now-card')).toBeVisible();
			const styles = await host.page.locator('.now-card').evaluate((node) => {
				const style = getComputedStyle(node);
				return {
					shadow: style.boxShadow,
					image: style.backgroundImage,
					border: style.borderTopWidth,
					radius: style.borderTopLeftRadius
				};
			});
			// An outlined surface: a hairline border, no shadow, no gradient fill.
			expect(styles.shadow, `${viewport.width}px shadow`).toBe('none');
			expect(styles.image, `${viewport.width}px gradient`).toBe('none');
			expect(styles.border).toBe('1px');
			for (const node of await cards.all()) {
				expect(await node.evaluate((n) => getComputedStyle(n).boxShadow)).toBe('none');
			}
			// The section labels inside the card are sentence case, not shouting.
			expect(
				await host.page.locator('.now-card .label').first().evaluate((n) => getComputedStyle(n).textTransform)
			).toBe('none');
			// Nothing overflows and the card keeps its room to breathe.
			const overflow = await host.page.evaluate(() => ({
				scroll: document.documentElement.scrollWidth,
				client: document.documentElement.clientWidth
			}));
			expect(overflow.scroll).toBeLessThanOrEqual(overflow.client);
		} finally {
			if (roomId) {
				const room = await getRoom(host, roomId).catch(() => null);
				if (room) {
					await host.ctx.request
						.delete(`/api/v1/party/rooms/${roomId}`, {
							headers: headers(host),
							data: { revision: room.revision }
						})
						.catch(() => undefined);
				}
			}
			await host.ctx.close();
		}
	}
});
