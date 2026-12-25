import { expect, test, type Browser, type BrowserContext, type Page } from '@playwright/test';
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
	username = 'demo-a',
	viewport = { width: 1280, height: 800 },
	options: { reducedMotion?: 'reduce' } = {}
): Promise<Session> {
	if (!baseURL) throw new Error('Fixture base URL is required.');
	const origin = new URL(baseURL).origin;
	const ctx = await browser.newContext({ baseURL, viewport, ...options });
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
): Promise<{ roomId: string; invite: string; guestUrl?: string }> {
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
	const body = (await response.json()) as {
		room: { id: string };
		invite: string;
		guestUrl?: string;
	};
	return { roomId: body.room.id, invite: body.invite, guestUrl: body.guestUrl };
}
async function closeRoom(session: Session, roomId: string): Promise<void> {
	try {
		const current = (await (
			await session.ctx.request.get(`/api/v1/party/rooms/${roomId}`)
		).json()) as { revision: number };
		await session.ctx.request.delete(`/api/v1/party/rooms/${roomId}`, {
			headers: headers(session),
			data: { revision: current.revision }
		});
	} catch {
		// Cleanup only.
	}
}
function overflow(page: Page): Promise<number> {
	return page.evaluate(
		() => document.documentElement.scrollWidth - document.documentElement.clientWidth
	);
}
test('the hub holds Invite, permissions, people and settings without a second player', async ({
	browser,
	baseURL
}) => {
	const host = await openSession(browser, baseURL, 'demo-a');
	let roomId = '';
	try {
		const created = await createRoom(host, 'Hub room');
		roomId = created.roomId;
		await host.page.goto(`/party?room=${roomId}`);
		await expect(host.page.locator('.party-hub')).toBeVisible();
		await expect(host.page.getByRole('heading', { level: 1, name: 'Hub room' })).toBeVisible();
		await expect(host.page.getByRole('heading', { level: 2, name: 'Invite' })).toHaveCount(1);
		await expect(host.page.getByRole('heading', { level: 2, name: 'What everyone can do' })).toBeVisible();
		await expect(host.page.getByRole('heading', { level: 2, name: 'People', exact: true })).toHaveCount(1);
		await expect(host.page.getByRole('heading', { level: 2, name: 'Party settings' })).toBeVisible();
		await expect(host.page.getByRole('link', { name: 'Shared player' })).toBeVisible();
		await expect(
			host.page.locator('.hub-head').getByRole('link', { name: 'Queue', exact: true })
		).toBeVisible();
		// There is no separate Party now-playing card, party queue list, or
		// second transport/seek surface.
		await expect(
			host.page.locator(
				'.room-layout, .now-card, .queue-section, .room-controls, .party-seek, [data-room-queue]'
			)
		).toHaveCount(0);
		await expect(host.page.getByRole('button', { name: /Play party|Pause party|Listen on this device/ })).toHaveCount(0);
		await expect(host.page.locator('dialog[open]')).toHaveCount(0);
		// One people list; the host appears once with Host and You tags.
		const people = host.page.locator('[data-people-list]');
		await expect(people).toContainText('Demo A');
		await expect(people.locator('.member', { hasText: 'Demo A' })).toContainText('Host');
		await expect(people.locator('.member', { hasText: 'Demo A' })).toContainText('You');
		await expect(host.page.getByRole('switch', { name: 'Members can control playback' })).toHaveAttribute(
			'aria-checked',
			'true'
		);
		await expect(host.page.getByRole('switch', { name: 'Members can add songs' })).toHaveAttribute(
			'aria-checked',
			'true'
		);
	} finally {
		if (roomId) await closeRoom(host, roomId);
		await host.ctx.close();
	}
});
test('320px at 200% text, 44px targets, reduced motion, RTL', async ({ browser, baseURL }) => {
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
		roomId = created.roomId;
		await still.page.goto(`/party?room=${roomId}`);
		await expect(still.page.locator('.party-hub')).toBeVisible();
		const page = still.page;
		await page.evaluate(() => {
			document.documentElement.style.fontSize = '32px';
		});
		await page.waitForTimeout(150);
		expect(await overflow(page)).toBeLessThanOrEqual(0);
		await page.evaluate(() => {
			document.documentElement.style.fontSize = '';
		});
		// The hub's primary actions keep a 44px target.
		for (const name of ['Create invite link', 'Shared player']) {
			const box = await page
				.getByRole('link', { name, exact: true })
				.or(page.getByRole('button', { name, exact: true }))
				.first()
				.boundingBox();
			expect(box?.height ?? 0, `${name} height`).toBeGreaterThanOrEqual(44);
		}
		const queueBox = await page
			.locator('.hub-head')
			.getByRole('link', { name: 'Queue', exact: true })
			.boundingBox();
		expect(queueBox?.height ?? 0, 'Queue height').toBeGreaterThanOrEqual(44);
		// Reduced motion: no page-level transition on the hub.
		const animation = await page.locator('.party-hub').evaluate((node) => {
			const style = getComputedStyle(node);
			return style.animationName;
		});
		expect(animation).toBe('none');
		// RTL: logical layout keeps everything inside the page.
		await page.evaluate(() => {
			document.documentElement.dir = 'rtl';
		});
		await page.waitForTimeout(150);
		expect(await overflow(page)).toBeLessThanOrEqual(0);
		await expect(page.getByRole('heading', { level: 1, name: 'Small text room' })).toBeVisible();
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
		roomId = created.roomId;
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
		await expect(page.locator('.party-hub')).toBeVisible();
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
		roomId = created.roomId;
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
		await expect(guest.locator('[data-guest-now]')).not.toContainText('Waiting');
	} finally {
		if (roomId) await closeRoom(host, roomId);
		await host.ctx.close();
		await guestCtx.close();
	}
});
test('duplicate queue entries stay separate rows', async ({ browser, baseURL }) => {
	const host = await openSession(browser, baseURL, 'demo-a');
	let roomId = '';
	try {
		const created = await createRoom(host, 'Duplicate room');
		roomId = created.roomId;
		await host.page.goto(`/party?room=${roomId}`);
		await expect(host.page.locator('.party-hub')).toBeVisible();
		await host.page.evaluate(() => {
			const link = document.createElement('a');
			link.href = '/album/alb-1';
			document.body.append(link);
			link.click();
		});
		await host.page.waitForURL('**/album/alb-1');
		for (let copy = 0; copy < 2; copy += 1) {
			await host.page.getByLabel('More options for Glass Meridian').click();
			await host.page.getByRole('menuitem', { name: 'Add to queue' }).click();
			await expect(host.page.getByRole('menuitem', { name: 'Add to queue' })).toHaveCount(0);
		}
		await host.page.locator('.player .queue-link').click();
		await expect(host.page.getByRole('heading', { level: 1, name: 'Queue' })).toBeVisible();
		await expect(host.page.locator('.queue-list > li')).toHaveCount(2);
		await expect(host.page.locator('.queue-list > li')).toHaveText([
			/Glass Meridian/,
			/Glass Meridian/
		]);
	} finally {
		if (roomId) await closeRoom(host, roomId);
		await host.ctx.close();
	}
});
