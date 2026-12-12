import {
	expect,
	test,
	type Browser,
	type BrowserContext,
	type Page
} from '@playwright/test';
import { isComposed } from './e2e-env.ts';

test.skip(isComposed, 'Requires the fixture Party rooms.');

// QR codes in the Invite sheet: generated on the device from the exact
// Copy/Share string, shown only while the link itself is on screen, dark
// modules on a light tile in both themes, and never a network request to
// anywhere but this origin.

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
	options: { viewport?: { width: number; height: number }; colorScheme?: 'light' | 'dark' } = {}
): Promise<Session> {
	if (!baseURL) throw new Error('Fixture base URL is required.');
	const origin = new URL(baseURL).origin;
	const ctx = await browser.newContext({
		baseURL,
		viewport: options.viewport ?? { width: 1280, height: 800 },
		colorScheme: options.colorScheme
	});
	sequence += 1;
	const login = await ctx.request.post('/api/v1/auth/password', {
		headers: { Origin: origin },
		data: {
			username,
			password: 'fixture',
			deviceId: `party-qr-${username}-${sequence}-${Date.now().toString(36)}`
		}
	});
	expect(login.ok(), `sign in ${username}`).toBe(true);
	const state = (await (await ctx.request.get('/api/v1/auth/state')).json()) as {
		csrfToken: string;
	};
	return { ctx, page: await ctx.newPage(), origin, csrf: state.csrfToken };
}

/** Start a party the way a person does: the Invite sheet opens by itself
 * holding the new party link, which is what carries a QR toggle. */
async function createParty(session: Session, name: string): Promise<string> {
	await session.page.goto('/party');
	await expect(session.page.getByRole('heading', { level: 1, name: 'Party' })).toBeVisible();
	await session.page.getByLabel('Party name').fill(name);
	await session.page.getByRole('button', { name: 'Start a party', exact: true }).click();
	await expect(session.page.getByRole('heading', { level: 1, name })).toBeVisible();
	await expect(session.page.getByRole('dialog').getByRole('heading', { name: 'Invite' })).toBeVisible();
	const roomId = new URL(session.page.url()).searchParams.get('room') ?? '';
	expect(roomId, 'room id in the address').not.toBe('');
	return roomId;
}

async function closeParty(session: Session, roomId: string): Promise<void> {
	try {
		const current = (await (
			await session.ctx.request.get(`/api/v1/party/rooms/${roomId}`)
		).json()) as { revision: number };
		await session.ctx.request.delete(`/api/v1/party/rooms/${roomId}`, {
			headers: { Origin: session.origin, 'X-CSRF-Token': session.csrf },
			data: { revision: current.revision }
		});
	} catch {
		// Cleanup only.
	}
}

test('the party link QR shows and hides inline, encoded locally with no external request', async ({
	browser,
	baseURL
}) => {
	const host = await openSession(browser, baseURL, 'demo-a');
	let roomId = '';
	const external: string[] = [];
	host.page.on('request', (request) => {
		if (!request.url().startsWith(host.origin)) external.push(request.url());
	});
	try {
		roomId = await createParty(host, 'QR room');
		const sheet = host.page.getByRole('dialog');
		await expect(sheet.getByRole('img', { name: 'QR code to join this party' })).toHaveCount(0);

		await sheet.getByRole('button', { name: 'Show QR code' }).click();
		const qr = sheet.locator('#party-room-qr svg[data-qr-code]');
		await expect(qr).toBeVisible();
		await expect
			.poll(async () => qr.locator('path').getAttribute('d'))
			.toMatch(/^M\d+ \d+h\d+v1h-\d+Z/);
		await expect(qr).toHaveAttribute('role', 'img');
		await expect(qr).toHaveAttribute('aria-label', 'QR code to join this party');
		const fills = await qr.evaluate((svg) => ({
			tile: svg.querySelector('rect')?.getAttribute('fill'),
			modules: svg.querySelector('path')?.getAttribute('fill'),
			viewBox: svg.getAttribute('viewBox')
		}));
		expect(fills.tile).toBe('#ffffff');
		expect(fills.modules).toBe('#111111');
		const [w, h] = (fills.viewBox ?? '0 0 0').split(' ').slice(2).map(Number);
		expect(w).toBe(h);
		expect(w).toBeGreaterThan(8);

		await sheet.getByRole('button', { name: 'Hide QR code' }).click();
		await expect(sheet.locator('#party-room-qr')).toHaveCount(0);
		await expect(sheet.getByRole('button', { name: 'Show QR code' })).toBeVisible();
		expect(external, 'no request leaves this origin').toEqual([]);
	} finally {
		if (roomId) await closeParty(host, roomId);
		await host.ctx.close();
	}
});

test('the guest link QR exists only while the one-time link is on screen', async ({
	browser,
	baseURL
}) => {
	const host = await openSession(browser, baseURL, 'demo-a');
	let roomId = '';
	try {
		roomId = await createParty(host, 'QR guest room');
		const panel = host.page.locator('[data-guest-panel]');
		await expect(panel.getByRole('button', { name: 'Show QR code' })).toHaveCount(0);

		await panel.getByRole('button', { name: 'Create link' }).first().click();
		await panel.getByRole('checkbox').check();
		await panel.getByRole('button', { name: 'Create link', exact: true }).click();
		const card = panel.locator('[data-guest-link-card]');
		await expect(card).toBeVisible();

		await card.getByRole('button', { name: 'Show QR code' }).click();
		const qr = card.locator('#party-guest-qr svg[data-qr-code]');
		await expect(qr).toBeVisible();
		await expect
			.poll(async () => qr.locator('path').getAttribute('d'))
			.toMatch(/^M\d+ \d+h\d+v1h-\d+Z/);

		await card.getByRole('button', { name: 'Done' }).click();
		await expect(card).toHaveCount(0);
		await expect(panel.getByRole('button', { name: 'Show QR code' })).toHaveCount(0);
	} finally {
		if (roomId) await closeParty(host, roomId);
		await host.ctx.close();
	}
});

test('the QR tile stays dark-on-light in Day and Night and fits 320px at 200% text', async ({
	browser,
	baseURL
}) => {
	for (const scheme of ['light', 'dark'] as const) {
		const host = await openSession(browser, baseURL, 'demo-a', {
			colorScheme: scheme,
			viewport: { width: 320, height: 568 }
		});
		let roomId = '';
		try {
			roomId = await createParty(host, `QR ${scheme} room`);
			const sheet = host.page.getByRole('dialog');
			await sheet.getByRole('button', { name: 'Show QR code' }).click();
			const qr = sheet.locator('#party-room-qr svg[data-qr-code]');
			await expect(qr).toBeVisible();
			await expect
				.poll(async () => qr.locator('path').getAttribute('d'))
				.toMatch(/^M\d+ \d+h\d+v1h-\d+Z/);
			const fills = await qr.evaluate((svg) => ({
				tile: svg.querySelector('rect')?.getAttribute('fill'),
				modules: svg.querySelector('path')?.getAttribute('fill')
			}));
			expect(fills, scheme).toEqual({ tile: '#ffffff', modules: '#111111' });

			await host.page.evaluate(() => {
				document.documentElement.style.fontSize = '32px';
			});
			await host.page.waitForTimeout(200);
			const metrics = {
				scrollWidth: await host.page.evaluate(() => document.documentElement.scrollWidth),
				qrWidth: (await qr.boundingBox())?.width ?? 0,
				sheetWidth: (await sheet.boundingBox())?.width ?? 0
			};
			expect(metrics.scrollWidth, `${scheme} page overflow`).toBeLessThanOrEqual(320);
			expect(metrics.qrWidth, `${scheme} QR width`).toBeGreaterThan(0);
			expect(metrics.qrWidth, `${scheme} QR inside the sheet`).toBeLessThanOrEqual(
				metrics.sheetWidth
			);
		} finally {
			if (roomId) await closeParty(host, roomId);
			await host.ctx.close();
		}
	}
});

test('a Show QR code button on its own row lines its label up with the text above', async ({
	browser,
	baseURL
}) => {
	const host = await openSession(browser, baseURL, 'demo-a', {
		viewport: { width: 390, height: 844 }
	});
	let roomId = '';
	try {
		roomId = await createParty(host, 'QR align room');
		const sheet = host.page.getByRole('dialog');
		const toggle = sheet.getByRole('button', { name: 'Show QR code' });
		const metrics = await toggle.evaluate((button) => {
			const range = document.createRange();
			range.selectNodeContents(button);
			const label = range.getBoundingClientRect();
			const root = button.closest('dialog, [role="dialog"]') ?? document.body;
			const heading = [...root.querySelectorAll<HTMLElement>('h1,h2,h3,h4')].find(
				(node) => node.textContent?.trim() === 'Party link'
			);
			const share = [...button.parentElement!.querySelectorAll('button')].find((b) => b !== button);
			return {
				label: label.left,
				heading: heading?.getBoundingClientRect().left ?? -1,
				ownRow: share ? button.getBoundingClientRect().top >= share.getBoundingClientRect().bottom - 1 : false
			};
		});
		expect(metrics.ownRow, 'the toggle wraps onto its own row at 390 px').toBe(true);
		expect(Math.abs(metrics.label - metrics.heading)).toBeLessThanOrEqual(1);
	} finally {
		if (roomId) await closeParty(host, roomId);
		await host.ctx.close();
	}
});
