import {
	expect,
	test,
	type Browser,
	type BrowserContext,
	type Page
} from '@playwright/test';
import { isComposed } from './e2e-env.ts';
test.skip(isComposed, 'Requires the fixture Party rooms.');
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
	viewport: { width: number; height: number }
): Promise<Session> {
	if (!baseURL) throw new Error('Fixture base URL is required.');
	const origin = new URL(baseURL).origin;
	const ctx = await browser.newContext({ baseURL, viewport });
	await ctx.addInitScript(() => {
		Object.defineProperty(navigator, 'share', { configurable: true, value: undefined });
	});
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
async function getRoom(
	session: Session,
	roomId: string
): Promise<{ revision: number; entries: { id: string }[] }> {
	const response = await session.ctx.request.get(`/api/v1/party/rooms/${roomId}`);
	expect(response.ok()).toBe(true);
	return (await response.json()) as { revision: number; entries: { id: string }[] };
}
async function playEntry(session: Session, roomId: string, entryId: string): Promise<void> {
	const current = await getRoom(session, roomId);
	const response = await session.ctx.request.put(`/api/v1/party/rooms/${roomId}/playback`, {
		headers: headers(session),
		data: { entryId, playing: true, positionMs: 0, revision: current.revision }
	});
	expect(response.ok()).toBe(true);
}
async function createRoom(
	session: Session,
	name: string,
	publicRoom = false
): Promise<string> {
	const data: Record<string, unknown> = { name };
	if (publicRoom) {
		data.visibility = 'public';
		data.guestLinkMinutes = 120;
		data.guestAcknowledgement = true;
	}
	const response = await session.ctx.request.post('/api/v1/party/rooms', {
		headers: headers(session),
		data
	});
	expect(response.status()).toBe(201);
	return ((await response.json()) as { room: { id: string } }).room.id;
}
async function addTracks(session: Session, roomId: string, trackIds: string[]): Promise<void> {
	for (const trackId of trackIds) {
		const current = await getRoom(session, roomId);
		const response = await session.ctx.request.post(`/api/v1/party/rooms/${roomId}/queue`, {
			headers: headers(session),
			data: { trackId, revision: current.revision }
		});
		expect(response.ok()).toBe(true);
	}
}
async function closeRoom(session: Session, roomId: string): Promise<void> {
	try {
		const current = await getRoom(session, roomId);
		await session.ctx.request.delete(`/api/v1/party/rooms/${roomId}`, {
			headers: headers(session),
			data: { revision: current.revision }
		});
	} catch {
		// Cleanup only.
	}
}
test('Party hub cards are quiet outlines with no eyebrow, from 1024 to mobile', async ({
	browser,
	baseURL
}) => {
	for (const viewport of [
		{ width: 1440, height: 900 },
		{ width: 1280, height: 800 },
		{ width: 1024, height: 768 },
		{ width: 390, height: 844 }
	]) {
		const host = await openSession(browser, baseURL, 'demo-a', viewport);
		let roomId = '';
		try {
			await host.page.goto('/party');
			await expect(host.page.getByRole('heading', { level: 1, name: 'Party' })).toBeVisible();
			await expect(host.page.locator('.page-header__eyebrow')).toHaveCount(0);
			roomId = await createRoom(host, 'Quiet room', true);
			await host.page.goto(`/party?room=${roomId}`);
			await expect(host.page.locator('.party-hub')).toBeVisible();
			await expect(host.page.getByRole('heading', { level: 1, name: 'Quiet room' })).toBeVisible();
			await expect(host.page.locator('.page-header__eyebrow')).toHaveCount(0);
			const cards = host.page.locator('.hub-card, [data-guest-panel] .link-card, [data-guest-panel] .confirm');
			const count = await cards.count();
			expect(count).toBeGreaterThan(2);
			for (let index = 0; index < count; index += 1) {
				const node = cards.nth(index);
				if (!(await node.isVisible())) continue;
				const styles = await node.evaluate((element) => {
					const style = getComputedStyle(element);
					return {
						shadow: style.boxShadow,
						image: style.backgroundImage,
						border: style.borderTopWidth
					};
				});
				expect(styles.shadow, `${viewport.width}px shadow`).toBe('none');
				expect(styles.image, `${viewport.width}px gradient`).toBe('none');
				if (!(await node.evaluate((e) => e.matches('.link-card, .confirm')))) {
					expect(styles.border, `${viewport.width}px border`).toBe('1px');
				}
			}
			const overflow = await host.page.evaluate(() => ({
				scroll: document.documentElement.scrollWidth,
				client: document.documentElement.clientWidth
			}));
			expect(overflow.scroll).toBeLessThanOrEqual(overflow.client);
		} finally {
			if (roomId) await closeRoom(host, roomId);
			await host.ctx.close();
		}
	}
});
test('shared queue rows keep keyboard focus after moving a song', async ({ browser, baseURL }) => {
	const host = await openSession(browser, baseURL, 'demo-a', { width: 1280, height: 900 });
	let roomId = '';
	try {
		roomId = await createRoom(host, 'Queue order');
		await addTracks(host, roomId, ['trk-101', 'trk-102', 'trk-105']);
		const seeded = await getRoom(host, roomId);
		await playEntry(host, roomId, seeded.entries[0].id);
		await host.page.goto(`/party?room=${roomId}`);
		await expect(host.page.locator('.party-hub')).toBeVisible();
		await host.page.evaluate(() => {
			const link = document.createElement('a');
			link.href = '/queue';
			document.body.append(link);
			link.click();
		});
		await host.page.waitForURL('**/queue');
		await expect(host.page.getByRole('heading', { level: 1, name: 'Queue' })).toBeVisible();
		// The current song is the first entry; the next two are editable rows.
		const rows = host.page.locator('.queue-list > li');
		await expect(rows).toHaveCount(2);
		await expect(rows.nth(0)).toContainText('Paper Orbit');
		await expect(rows.nth(1)).toContainText('Tidal Notions');
		const down = host.page.getByRole('button', { name: 'Move Paper Orbit down' });
		await down.focus();
		await host.page.keyboard.press('Enter');
		await expect(rows.nth(0)).toContainText('Tidal Notions');
		await expect(rows.nth(1)).toContainText('Paper Orbit');
		// No separate Party transport or seek lives on the queue page.
		await expect(host.page.locator('.room-controls, .party-seek')).toHaveCount(0);
	} finally {
		if (roomId) await closeRoom(host, roomId);
		await host.ctx.close();
	}
});
test('shared queue artwork only requests widths the server serves', async ({ browser, baseURL }) => {
	const host = await openSession(browser, baseURL, 'demo-a', { width: 1280, height: 900 });
	let roomId = '';
	const art: { url: string; status: number }[] = [];
	host.page.on('response', (response) => {
		const url = new URL(response.url());
		if (url.pathname.startsWith('/api/v1/art/')) {
			art.push({ url: `${url.pathname}${url.search}`, status: response.status() });
		}
	});
	try {
		roomId = await createRoom(host, 'Art room');
		await addTracks(host, roomId, ['trk-101', 'trk-102']);
		const seeded = await getRoom(host, roomId);
		await playEntry(host, roomId, seeded.entries[0].id);
		await host.page.goto(`/party?room=${roomId}`);
		await expect(host.page.locator('.party-hub')).toBeVisible();
		await host.page.evaluate(() => {
			const link = document.createElement('a');
			link.href = '/queue';
			document.body.append(link);
			link.click();
		});
		await host.page.waitForURL('**/queue');
		await expect(host.page.locator('.queue-list img').first()).toBeVisible();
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
