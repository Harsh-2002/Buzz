import {
	expect,
	test,
	type Browser,
	type BrowserContext,
	type Page
} from '@playwright/test';
import { isComposed } from './e2e-env.ts';

test.skip(isComposed, 'Requires the fixture Party rooms; the Go API has its own composed specs.');

// Layout of the Party room pages: the guest queue's text column, a long
// unbroken room name, and the lobby copy per mode.

interface Session {
	ctx: BrowserContext;
	origin: string;
	csrf: string;
}

interface RoomDto {
	id: string;
	name: string;
	revision: number;
	entries: { id: string }[];
}

// A 40-character name (the maximum) with no break opportunity.
const LONG_NAME = `Party${'x'.repeat(35)}`;

let sequence = 0;

async function openSession(
	browser: Browser,
	baseURL: string | undefined,
	username: string,
	viewport: { width: number; height: number }
): Promise<Session & { page: Page }> {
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
			deviceId: `party-layout-${username}-${sequence}-${Date.now().toString(36)}`
		}
	});
	expect(login.ok(), `sign in ${username}`).toBe(true);
	const state = (await (await ctx.request.get('/api/v1/auth/state')).json()) as {
		csrfToken: string;
	};
	return { ctx, origin, csrf: state.csrfToken, page: await ctx.newPage() };
}

function headers(session: Session): Record<string, string> {
	return { Origin: session.origin, 'X-CSRF-Token': session.csrf };
}

async function getRoom(session: Session, roomId: string): Promise<RoomDto> {
	const response = await session.ctx.request.get(`/api/v1/party/rooms/${roomId}`);
	expect(response.ok()).toBe(true);
	return (await response.json()) as RoomDto;
}

async function createRoom(
	session: Session,
	name: string,
	guests = false
): Promise<{ room: RoomDto; invite: string; guestUrl?: string }> {
	// A guest room is a public room (`visibility`). A server that still has the
	// earlier guest-switch contract (`access`) is tried when that is refused.
	let response = await session.ctx.request.post('/api/v1/party/rooms', {
		headers: headers(session),
		data: guests
			? { name, visibility: 'public', guestLinkMinutes: 120, guestAcknowledgement: true }
			: { name }
	});
	if (guests && response.status() === 400) {
		response = await session.ctx.request.post('/api/v1/party/rooms', {
			headers: headers(session),
			data: { name, visibility: 'public', guestLinkMinutes: 120, guestAcknowledgement: true }
		});
	}
	expect(response.status()).toBe(201);
	const created = (await response.json()) as {
		room: RoomDto;
		invite: string;
		guestUrl?: string;
	};
	if (guests && created.room.name !== name) {
		const renamed = await session.ctx.request.put(
			`/api/v1/party/rooms/${created.room.id}/settings`,
			{ headers: headers(session), data: { name, revision: created.room.revision } }
		);
		expect(renamed.ok()).toBe(true);
		created.room = (await renamed.json()) as RoomDto;
	}
	return created;
}

async function addTracks(session: Session, roomId: string, trackIds: string[]): Promise<RoomDto> {
	let room = await getRoom(session, roomId);
	for (const trackId of trackIds) {
		const response = await session.ctx.request.post(`/api/v1/party/rooms/${roomId}/queue`, {
			headers: headers(session),
			data: { trackId, revision: room.revision }
		});
		expect(response.ok()).toBe(true);
		room = (await response.json()) as RoomDto;
	}
	return room;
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

async function joinGuest(
	browser: Browser,
	baseURL: string | undefined,
	guestUrl: string,
	viewport: { width: number; height: number },
	name: string
): Promise<{ ctx: BrowserContext; page: Page }> {
	const ctx = await browser.newContext({ baseURL, viewport });
	const page = await ctx.newPage();
	await page.goto(guestUrl);
	await page.getByLabel('Your name').fill(name);
	await page.getByRole('button', { name: 'Join this party' }).click();
	await expect(page.getByRole('heading', { level: 2, name: 'Now playing' })).toBeVisible();
	return { ctx, page };
}

function heightFor(width: number): number {
	return width <= 320 ? 568 : width <= 390 ? 844 : width <= 768 ? 1024 : 900;
}

async function overflow(page: Page): Promise<number> {
	return page.evaluate(
		() => document.documentElement.scrollWidth - document.documentElement.clientWidth
	);
}

// ---- R4-01: the guest queue's text column ---------------------------------

for (const width of [320, 390, 768, 1024]) {
	test(`the guest queue's text column fills the row, unbroken (${width}px)`, async ({
		browser,
		baseURL
	}) => {
		const height = heightFor(width);
		const host = await openSession(browser, baseURL, 'demo-a', { width: 1280, height: 900 });
		const created = await createRoom(host, 'Garden party', true);
		const roomId = created.room.id;
		let guest: { ctx: BrowserContext; page: Page } | null = null;
		try {
			await addTracks(host, roomId, ['trk-101', 'trk-102', 'trk-103', 'trk-104']);
			guest = await joinGuest(browser, baseURL, created.guestUrl!, { width, height }, `Mina${width}`);
			const page = guest.page;
			await expect(page.locator('.queue-row')).toHaveCount(4);

			const rem = await page.evaluate(() => parseFloat(getComputedStyle(document.documentElement).fontSize));
			const metrics = await page.evaluate(() => {
				const rows = [...document.querySelectorAll('.queue-row')];
				const brokenWords: string[] = [];
				for (const copy of document.querySelectorAll('.queue-copy')) {
					const walker = document.createTreeWalker(copy, NodeFilter.SHOW_TEXT);
					for (let node = walker.nextNode(); node; node = walker.nextNode()) {
						const text = node.textContent ?? '';
						for (const match of text.matchAll(/\S+/g)) {
							const range = document.createRange();
							range.setStart(node, match.index!);
							range.setEnd(node, match.index! + match[0].length);
							if (range.getClientRects().length > 1) brokenWords.push(match[0]);
						}
					}
				}
				return {
					copyWidths: [...document.querySelectorAll('.queue-copy')].map((c) => c.getBoundingClientRect().width),
					actionWidths: [...document.querySelectorAll('.queue-actions')].map((c) => c.getBoundingClientRect().width),
					rowWidths: rows.map((row) => row.getBoundingClientRect().width),
					rowPadding: rows.map((row) => {
						const style = getComputedStyle(row);
						return parseFloat(style.paddingLeft) + parseFloat(style.paddingRight);
					}),
					rowHeights: rows.map((row) => row.getBoundingClientRect().height),
					indexShown: [...document.querySelectorAll('.queue-index')].some(
						(item) => getComputedStyle(item).display !== 'none'
					),
					columns: getComputedStyle(rows[0]).gridTemplateColumns,
					brokenWords
				};
			});

			for (const [index, copyWidth] of metrics.copyWidths.entries()) {
				// The text column is at least 8rem, and with the row number hidden
				// it fills the row beside the row's own action buttons (pick, and
				// remove for a song this guest added): nothing is squeezed out.
				expect(copyWidth, `row ${index} text column`).toBeGreaterThanOrEqual(8 * rem);
				if (!metrics.indexShown) {
					expect(copyWidth, `row ${index} fills the row`).toBeGreaterThanOrEqual(
						metrics.rowWidths[index] -
							metrics.rowPadding[index] -
							(metrics.actionWidths[index] ?? 0) -
							32
					);
				}
			}
			expect(metrics.brokenWords, 'a word is split across lines').toEqual([]);
			// No row grows tall from a squeezed column: one or two short lines.
			for (const rowHeight of metrics.rowHeights) expect(rowHeight).toBeLessThanOrEqual(110);
			// Below 34rem of queue width the number is dropped (text + actions
			// remain); above it the number returns beside them.
			if (width <= 390) expect(metrics.columns.split(' ')).toHaveLength(2);
			expect(await overflow(page)).toBeLessThanOrEqual(0);
		} finally {
			await guest?.ctx.close();
			await closeRoom(host, roomId);
			await host.ctx.close();
		}
	});
}

// ---- R4-04: a long unbroken room name -------------------------------------

async function expectContained(page: Page, label: string, controls: string[] = []): Promise<void> {
	expect(await overflow(page), `${label}: page overflow`).toBeLessThanOrEqual(0);
	const width = await page.evaluate(() => document.documentElement.clientWidth);
	const title = page.locator('h1.page-header__title').first();
	const box = await title.boundingBox();
	expect(box, `${label}: title`).not.toBeNull();
	expect(box!.x + box!.width, `${label}: title right edge`).toBeLessThanOrEqual(width + 0.5);
	for (const selector of controls) {
		const control = page.locator(selector).first();
		await expect(control, `${label}: ${selector}`).toBeVisible();
		const controlBox = await control.boundingBox();
		expect(controlBox!.x + controlBox!.width, `${label}: ${selector} right edge`).toBeLessThanOrEqual(
			width + 0.5
		);
	}
}

for (const width of [320, 390, 1024, 1440]) {
	test(`a 40-character room name stays inside the page (${width}px)`, async ({
		browser,
		baseURL
	}) => {
		test.setTimeout(90_000);
		const height = heightFor(width);
		const host = await openSession(browser, baseURL, 'demo-a', { width, height });
		const member = await openSession(browser, baseURL, 'demo-b', { width, height });
		let created: Awaited<ReturnType<typeof createRoom>> | null = null;
		let guestRoom: Awaited<ReturnType<typeof createRoom>> | null = null;
		let guest: { ctx: BrowserContext; page: Page } | null = null;
		try {
			created = await createRoom(host, LONG_NAME);
			guestRoom = await createRoom(host, LONG_NAME, true);
			expect(created.room.name).toBe(LONG_NAME);
			expect(guestRoom.room.name).toBe(LONG_NAME);

			// Member room, host view: header, status line, settings card.
			await host.page.goto(`/party?room=${created.room.id}`);
			await expect(host.page.locator('.party-hub')).toBeVisible();
			await expect(host.page.getByRole('heading', { level: 1, name: LONG_NAME })).toBeVisible();
			await expect(host.page.locator('.hub-head .page-header__meta')).toContainText('You’re in');
			await expectContained(host.page, 'member room (host)', ['.hub-head .page-header__meta']);
			await expect(host.page.locator('.setting-name', { hasText: 'Party name' })).toBeVisible();
			await expect(host.page.locator('.hub-card', { hasText: LONG_NAME })).toBeVisible();
			expect(await overflow(host.page), 'member room settings row').toBeLessThanOrEqual(0);

			// Member room, member view.
			const join = await member.ctx.request.post(`/api/v1/party/rooms/${created.room.id}/join`, {
				headers: headers(member),
				data: { invite: created.invite }
			});
			expect(join.ok()).toBe(true);
			await member.page.goto(`/party?room=${created.room.id}`);
			await expect(member.page.locator('.party-hub')).toBeVisible();
			await expect(member.page.getByRole('heading', { level: 1, name: LONG_NAME })).toBeVisible();
			await expectContained(member.page, 'member room (member)');

			// The room chip on another page ellipsizes the name in one line.
			// Client-side navigation keeps the room session, which the chip needs.
			await member.page
				.getByRole('navigation', { name: 'Main' })
				.getByRole('link', { name: 'Home', exact: true })
				.click();
			await expect(member.page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
			const chip = member.page.locator('.party-chip');
			await expect(chip).toBeVisible();
			const chipBox = await chip.boundingBox();
			expect(chipBox!.x + chipBox!.width).toBeLessThanOrEqual(width + 0.5);
			expect(await overflow(member.page), 'chip page overflow').toBeLessThanOrEqual(0);

			// Another room's invite arrives while in this one: the prompt names the
			// room being left.
			const other = await createRoom(host, 'Other room');
			try {
				// An in-page link keeps this tab's room session, like the real flow.
				await chip.click();
				await expect(member.page.locator('.party-hub')).toBeVisible();
				await member.page.evaluate((href) => {
					const link = document.createElement('a');
					link.href = href;
					link.textContent = 'Other invite';
					document.body.append(link);
					link.click();
				}, `/party?room=${other.room.id}#${other.invite}`);
				await expect(member.page.locator('.invite-choice')).toBeVisible();
				await expect(member.page.locator('.invite-choice bdi')).toHaveText(LONG_NAME);
				expect(await overflow(member.page), 'invite prompt').toBeLessThanOrEqual(0);
			} finally {
				await closeRoom(host, other.room.id);
			}

			// Guest room, host view: header and the guest-link panel.
			await host.page.goto(`/party?room=${guestRoom.room.id}`);
			await expect(host.page.locator('.party-hub')).toBeVisible();
			await expect(host.page.locator('.hub-head .page-header__meta')).toContainText('You’re in');
			await expectContained(host.page, 'guest room (host)');

			// Guest room, guest view.
			guest = await joinGuest(browser, baseURL, guestRoom.guestUrl!, { width, height }, 'Mina');
			await expectContained(guest.page, 'guest room (guest)');
			await expect(guest.page.locator('h1.page-header__title')).toHaveText(LONG_NAME);
		} finally {
			await guest?.ctx.close();
			if (created) await closeRoom(host, created.room.id);
			if (guestRoom) await closeRoom(host, guestRoom.room.id);
			await host.ctx.close();
			await member.ctx.close();
		}
	});
}

// ---- The lobby starts or joins without a visibility choice -----------------

test('the lobby offers Start and Join with no private or public choice', async ({ browser, baseURL }) => {
	const host = await openSession(browser, baseURL, 'demo-a', { width: 1280, height: 900 });
	try {
		await host.page.goto('/party');
		await expect(host.page.locator('.party-lobby .lead')).toHaveText(
			'Invite people into your player and listen together.'
		);
		await expect(host.page.getByLabel('Party name (optional)')).toBeVisible();
		await expect(host.page.getByLabel('Invite link')).toBeVisible();
		await expect(host.page.getByRole('radio')).toHaveCount(0);
		await expect(host.page.getByRole('checkbox')).toHaveCount(0);
		await expect(host.page.getByRole('button', { name: 'Start a party', exact: true })).toBeEnabled();
	} finally {
		await host.ctx.close();
	}
});
