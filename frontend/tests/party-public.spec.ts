import {
	expect,
	test,
	type Browser,
	type BrowserContext,
	type Page
} from '@playwright/test';
import { isComposed } from './e2e-env.ts';

test.skip(isComposed, 'Requires the fixture Party rooms; party-guest-composed.spec.ts covers the Go API.');

// Public rooms: Jellyfin members and remembered guests in one room, the
// host's joined list with bans, and the guest's remembered-name flows.

interface Host {
	ctx: BrowserContext;
	page: Page;
	origin: string;
	csrf: string;
	rooms: string[];
}

interface Created {
	roomId: string;
	guestUrl: string;
	invite: string;
}

let sequence = 0;

async function openHost(
	browser: Browser,
	baseURL: string | undefined,
	username = 'demo-a',
	viewport = { width: 1280, height: 900 }
): Promise<Host> {
	if (!baseURL) throw new Error('Fixture base URL is required.');
	const origin = new URL(baseURL).origin;
	const ctx = await browser.newContext({ baseURL, viewport });
	await ctx.addInitScript(() => {
		Object.defineProperty(navigator, 'share', { configurable: true, value: undefined });
	});
	await ctx.grantPermissions(['clipboard-read', 'clipboard-write'], { origin });
	sequence += 1;
	const login = await ctx.request.post('/api/v1/auth/password', {
		headers: { Origin: origin },
		data: {
			username,
			password: 'fixture',
			deviceId: `party-public-${username}-${sequence}-${Date.now().toString(36)}`
		}
	});
	expect(login.ok(), `sign in ${username}`).toBe(true);
	const state = (await (await ctx.request.get('/api/v1/auth/state')).json()) as { csrfToken: string };
	return { ctx, page: await ctx.newPage(), origin, csrf: state.csrfToken, rooms: [] };
}

function writeHeaders(host: Host): Record<string, string> {
	return { Origin: host.origin, 'X-CSRF-Token': host.csrf };
}

async function createPublicRoom(host: Host, name = 'Public room'): Promise<Created> {
	const response = await host.ctx.request.post('/api/v1/party/rooms', {
		headers: writeHeaders(host),
		data: { name, visibility: 'public', guestAcknowledgement: true }
	});
	expect(response.status()).toBe(201);
	const created = await response.json();
	host.rooms.push(created.room.id);
	return { roomId: created.room.id, guestUrl: created.guestUrl, invite: created.invite };
}

async function newGuest(
	browser: Browser,
	baseURL: string | undefined,
	viewport = { width: 390, height: 844 }
): Promise<{ ctx: BrowserContext; page: Page }> {
	const ctx = await browser.newContext({ baseURL, viewport });
	return { ctx, page: await ctx.newPage() };
}

/** Open the guest link afresh, as a tapped link would. A hash-only goto to
 * the same address is a same-document navigation: whether it reloads (and
 * whether the page's hashchange handling runs) is the browser's business,
 * which made the remembered-name reopening flaky. */
async function reopenGuestLink(page: Page, url: string): Promise<void> {
	await page.goto('about:blank');
	await page.goto(url);
}

/** What a landing shows, structurally: headings, visible inputs and buttons,
 * and the end-state text. A banned browser's landing must be indistinguishable
 * from a bogus link's, so these are compared directly. */
async function landingStructure(page: Page): Promise<{
	headings: string[];
	inputs: number;
	buttons: string[];
	endText: string;
}> {
	return page.evaluate(() => {
		const visible = (el: Element): boolean => {
			const rect = el.getBoundingClientRect();
			const style = getComputedStyle(el);
			return rect.width > 0 && rect.height > 0 && style.display !== 'none' && style.visibility !== 'hidden';
		};
		return {
			headings: [...document.querySelectorAll('h1')].filter(visible).map((el) => el.textContent?.trim() ?? ''),
			inputs: [...document.querySelectorAll('input')].filter(visible).length,
			buttons: [...document.querySelectorAll('button')]
				.filter(visible)
				.map((el) => (el.textContent ?? '').trim().replace(/\s+/g, ' ')),
			endText: (document.querySelector('[data-guest-end]')?.textContent ?? '').trim().replace(/\s+/g, ' ')
		};
	});
}

async function expectNoOverflow(page: Page, label: string): Promise<void> {
	const overflow = await page.evaluate(() => ({
		scroll: document.documentElement.scrollWidth,
		client: document.documentElement.clientWidth
	}));
	expect(overflow.scroll, `${label}: horizontal overflow`).toBeLessThanOrEqual(overflow.client);
}

async function closeAll(...parties: Array<BrowserContext | Host>): Promise<void> {
	for (const party of parties) {
		if ('ctx' in party) {
			for (const id of new Set(party.rooms)) {
				try {
					const snapshot = await party.ctx.request.get(`/api/v1/party/rooms/${id}`);
					if (!snapshot.ok()) continue;
					const { revision } = await snapshot.json();
					await party.ctx.request.delete(`/api/v1/party/rooms/${id}`, {
						headers: writeHeaders(party),
						data: { revision }
					});
				} catch {
					// Already gone.
				}
			}
			await party.ctx.close().catch(() => undefined);
		} else {
			await party.close().catch(() => undefined);
		}
	}
}

test('a returning guest is remembered: one-tap join, then change name', async ({ browser, baseURL }) => {
	const host = await openHost(browser, baseURL);
	const guest = await newGuest(browser, baseURL);
	try {
		const created = await createPublicRoom(host, 'Remembered room');
		await guest.page.goto(created.guestUrl);
		await guest.page.getByLabel('Your name').fill('Sam');
		await guest.page.getByRole('button', { name: 'Join this party' }).click();
		await expect(guest.page.getByRole('heading', { level: 1, name: 'Remembered room' })).toBeVisible();

		// Leave, then open the link again: the identity cookie brings the name back.
		await guest.page.getByRole('button', { name: 'Leave party' }).click();
		await guest.page.getByRole('button', { name: 'Leave party' }).last().click();
		await expect(guest.page.getByRole('heading', { level: 1, name: 'You left this party' })).toBeVisible();

		await reopenGuestLink(guest.page, created.guestUrl);
		await expect(guest.page.getByRole('button', { name: /Join as Sam/ })).toBeVisible();
		await expect(guest.page.getByLabel('Your name')).toHaveCount(0);

		// A new context carrying the same storage (the identity cookie) agrees.
		const state = await guest.ctx.storageState();
		const againCtx = await browser.newContext({ baseURL, storageState: state });
		const again = await againCtx.newPage();
		await again.goto(created.guestUrl);
		await expect(again.getByRole('button', { name: /Join as Sam/ })).toBeVisible();
		await again.getByRole('button', { name: /Join as Sam/ }).click();
		await expect(again.getByRole('heading', { level: 1, name: 'Remembered room' })).toBeVisible();
		await againCtx.close();

		// “Not you? Change name” reveals the field, prefilled, and that name joins.
		await reopenGuestLink(guest.page, created.guestUrl);
		await guest.page.getByRole('button', { name: /Not you\? Change name/ }).click();
		const field = guest.page.getByLabel('Your name');
		await expect(field).toBeVisible();
		await expect(field).toHaveValue('Sam');
		await field.fill('Samantha');
		await guest.page.getByRole('button', { name: 'Join this party' }).click();
		await expect(guest.page.getByRole('heading', { level: 1, name: 'Remembered room' })).toBeVisible();

		// The remembered name followed the change.
		await guest.page.getByRole('button', { name: 'Leave party' }).click();
		await guest.page.getByRole('button', { name: 'Leave party' }).last().click();
		await reopenGuestLink(guest.page, created.guestUrl);
		await expect(guest.page.getByRole('button', { name: /Join as Samantha/ })).toBeVisible();
	} finally {
		await closeAll(host, guest.ctx);
	}
});

test('a guest can change their name in the room and forget this device', async ({ browser, baseURL }) => {
	const host = await openHost(browser, baseURL);
	const guest = await newGuest(browser, baseURL);
	try {
		const created = await createPublicRoom(host, 'Rename room');
		await host.page.goto(`/party?room=${created.roomId}`);
		await guest.page.goto(created.guestUrl);
		await guest.page.getByLabel('Your name').fill('Jo');
		await guest.page.getByRole('button', { name: 'Join this party' }).click();
		await expect(guest.page.getByRole('heading', { level: 1, name: 'Rename room' })).toBeVisible();

		// Change name in the room; the host sees the new name.
		await guest.page.getByRole('button', { name: 'Change name' }).click();
		await guest.page.getByLabel('Your name').fill('Joanna');
		await guest.page.getByRole('button', { name: 'Save name' }).click();
		await expect(guest.page.locator('.person', { hasText: 'Joanna' })).toBeVisible();
		await expect(host.page.locator('.member', { hasText: 'Joanna' })).toBeVisible();

		// Forget me: the landing returns with a first-time name field, and the
		// server no longer remembers this device.
		await guest.page.getByRole('button', { name: 'Forget me on this device' }).click();
		await expect(guest.page.getByText(/won’t remember your name/)).toBeVisible();
		await guest.page.getByRole('button', { name: 'Forget me', exact: true }).click();
		await expect(guest.page.getByRole('heading', { level: 1, name: 'Join this party' })).toBeVisible();
		await expect(guest.page.getByLabel('Your name')).toBeVisible();
		await expect(guest.page.getByRole('button', { name: /Join as/ })).toHaveCount(0);
		const identity = await guest.ctx.request.get('/api/v1/party/guest/identity');
		expect(identity.status()).toBe(404);

		// And the forgotten guest can join again under a new name.
		await guest.page.getByLabel('Your name').fill('Joanna');
		await guest.page.getByRole('button', { name: 'Join this party' }).click();
		await expect(guest.page.getByRole('heading', { level: 1, name: 'Rename room' })).toBeVisible();
	} finally {
		await closeAll(host, guest.ctx);
	}
});

test('the host sees who joined, bans by identity, and lets them back in', async ({ browser, baseURL }) => {
	const host = await openHost(browser, baseURL);
	const guest = await newGuest(browser, baseURL);
	try {
		const created = await createPublicRoom(host, 'Moderated room');
		await host.page.goto(`/party?room=${created.roomId}`);
		const joined = host.page.locator('[data-joined-list]');
		await expect(joined).toBeVisible();

		await guest.page.goto(created.guestUrl);
		await guest.page.getByLabel('Your name').fill('Pia');
		await guest.page.getByRole('button', { name: 'Join this party' }).click();
		await expect(guest.page.getByRole('heading', { level: 1, name: 'Moderated room' })).toBeVisible();

		// The one people list names everyone: the host badged Host, Pia as a
		// Guest, with first-joined and last-seen times under the presence line.
		const row = joined.locator('.person', { hasText: 'Pia' });
		await expect(row).toContainText('Guest');
		await expect(row).toContainText('Joined just now');
		await expect(row).toContainText('Last seen just now');
		await expect(joined.locator('.person', { hasText: 'Demo A' })).toContainText('Host');

		// Remove (ban) from the joined list.
		await row.getByRole('button', { name: 'Remove', exact: true }).click();
		await expect(joined.getByText(/can’t rejoin until you let them back/)).toBeVisible();
		await joined.getByRole('button', { name: 'Remove', exact: true }).last().click();
		await expect(guest.page.getByRole('heading', { level: 1, name: 'You were removed' })).toBeVisible();

		// The banned landing is indistinguishable from a bogus link's: same
		// remembered-name offer, same structure, and after joining, the same
		// generic dead-link screen. Nothing is cleared from this browser: the
		// identity cookie and the original room cookie both stay.
		const bogusUrl = `/party?room=${`room_${'x'.repeat(22)}`}&guest=1#pg_${'y'.repeat(43)}`;
		await reopenGuestLink(guest.page, created.guestUrl);
		await expect(guest.page.getByRole('button', { name: /Join as Pia/ })).toBeVisible();
		const bannedLanding = await landingStructure(guest.page);
		await reopenGuestLink(guest.page, bogusUrl);
		await expect(guest.page.getByRole('button', { name: /Join as Pia/ })).toBeVisible();
		expect(await landingStructure(guest.page), 'bogus landing matches the banned landing').toEqual(
			bannedLanding
		);
		await guest.page.getByRole('button', { name: /Join as Pia/ }).click();
		await expect(guest.page.getByRole('heading', { level: 1, name: 'This link isn’t working' })).toBeVisible();
		const bogusDead = await landingStructure(guest.page);
		expect(bogusDead.inputs).toBe(0);

		await reopenGuestLink(guest.page, created.guestUrl);
		await guest.page.getByRole('button', { name: /Join as Pia/ }).click();
		await expect(guest.page.getByRole('heading', { level: 1, name: 'This link isn’t working' })).toBeVisible();
		expect(await landingStructure(guest.page), 'banned dead screen matches the bogus one').toEqual(bogusDead);

		// A new name does not help either: the ban is on the identity.
		await reopenGuestLink(guest.page, created.guestUrl);
		await guest.page.getByRole('button', { name: /Not you\? Change name/ }).click();
		await guest.page.getByLabel('Your name').fill('Other');
		await guest.page.getByRole('button', { name: 'Join this party' }).click();
		await expect(guest.page.getByRole('heading', { level: 1, name: 'This link isn’t working' })).toBeVisible();

		// The removed list offers the way back.
		await joined.locator('summary').click();
		await expect(joined.locator('.person', { hasText: 'Pia' })).toContainText('Removed');
		await joined.getByRole('button', { name: 'Let back in' }).click();

		// The same browser context — same identity cookie, same room cookie
		// jar, nothing cleared — is offered the one-tap join again and gets in.
		await reopenGuestLink(guest.page, created.guestUrl);
		await expect(guest.page.getByRole('button', { name: /Join as Pia/ })).toBeVisible();
		await guest.page.getByRole('button', { name: /Join as Pia/ }).click();
		await expect(guest.page.getByRole('heading', { level: 1, name: 'Moderated room' })).toBeVisible();
	} finally {
		await closeAll(host, guest.ctx);
	}
});

test('ending the room reaches its guests as ended, not private', async ({ browser, baseURL }) => {
	const host = await openHost(browser, baseURL);
	const guest = await newGuest(browser, baseURL);
	try {
		const created = await createPublicRoom(host, 'Ending room');
		await guest.page.goto(created.guestUrl);
		await guest.page.getByLabel('Your name').fill('Nia');
		await guest.page.getByRole('button', { name: 'Join this party' }).click();
		await expect(guest.page.getByRole('heading', { level: 1, name: 'Ending room' })).toBeVisible();

		// The host ends the room while the guest is still in it. The server
		// names that end itself, so the guest hears "ended", never the
		// private-switch wording.
		const snapshot = await (await host.ctx.request.get(`/api/v1/party/rooms/${created.roomId}`)).json();
		const ended = await host.ctx.request.delete(`/api/v1/party/rooms/${created.roomId}`, {
			headers: writeHeaders(host),
			data: { revision: snapshot.revision }
		});
		expect(ended.ok()).toBe(true);
		await expect(guest.page.getByRole('heading', { level: 1, name: 'The party has ended' })).toBeVisible();
		await expect(guest.page.locator('[data-guest-end="ended"]')).toBeVisible();
	} finally {
		await closeAll(host, guest.ctx);
	}
});

test('host panel, joined list and guest room fit every width', async ({ browser, baseURL }) => {
	for (const width of [320, 390, 768, 1024, 1440]) {
		const host = await openHost(browser, baseURL, 'demo-a', { width, height: 900 });
		const guest = await newGuest(browser, baseURL, { width, height: 844 });
		try {
			const created = await createPublicRoom(host, `Width ${width} room`);
			await host.page.goto(`/party?room=${created.roomId}`);
			await host.page.getByRole('button', { name: 'Invite', exact: true }).click();
			await expect(host.page.locator('[data-guest-panel]')).toBeVisible();
			await expect(host.page.locator('[data-joined-list]')).toBeVisible();
			await expectNoOverflow(host.page, `${width}px host`);

			await guest.page.goto(created.guestUrl);
			await guest.page.getByLabel('Your name').fill('Wid');
			await guest.page.getByRole('button', { name: 'Join this party' }).click();
			await expect(guest.page.getByRole('heading', { level: 1, name: `Width ${width} room` })).toBeVisible();
			await expectNoOverflow(guest.page, `${width}px guest`);
			await expect(host.page.locator('[data-joined-list]')).toContainText('Wid');
		} finally {
			await closeAll(host, guest.ctx);
		}
	}
});
