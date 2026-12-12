import { expect, test, type Browser, type BrowserContext, type Page } from '@playwright/test';
import { e2ePassword, e2eUsername, isComposed } from './e2e-env.ts';

/**
 * Geometry for the Party, Settings, Setup and Downloads screens: generous,
 * even spacing, 44 px targets, and a Party room that stays readable at the
 * 1024 px breakpoint. Fixture API only (it creates its own rooms).
 */
test.skip(isComposed, 'Requires the fixture Party rooms.');

interface Room {
	id: string;
	revision: number;
	entries: Array<{ id: string }>;
}

interface Signed {
	ctx: BrowserContext;
	page: Page;
	csrf: string;
	origin: string;
}

async function signedInContext(
	browser: Browser,
	baseURL: string | undefined,
	viewport: { width: number; height: number }
): Promise<Signed> {
	if (!baseURL) throw new Error('Fixture base URL is required.');
	const origin = new URL(baseURL).origin;
	const ctx = await browser.newContext({ baseURL, viewport });
	const login = await ctx.request.post('/api/v1/auth/password', {
		headers: { Origin: origin },
		data: {
			username: e2eUsername,
			password: e2ePassword,
			deviceId: `spacing-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 8)}`
		}
	});
	expect(login.ok()).toBe(true);
	const state = (await (await ctx.request.get('/api/v1/auth/state')).json()) as {
		csrfToken: string;
	};
	return { ctx, page: await ctx.newPage(), csrf: state.csrfToken, origin };
}

async function makeRoom(session: Signed, trackIds: string[]): Promise<string> {
	const headers = { Origin: session.origin, 'X-CSRF-Token': session.csrf };
	const created = (await (
		await session.ctx.request.post('/api/v1/party/rooms', {
			headers,
			data: { name: 'Spacing room' }
		})
	).json()) as { room: Room };
	const id = created.room.id;
	for (const trackId of trackIds) {
		const room = (await (
			await session.ctx.request.get(`/api/v1/party/rooms/${id}`)
		).json()) as Room;
		const added = await session.ctx.request.post(`/api/v1/party/rooms/${id}/queue`, {
			headers,
			data: { trackId, revision: room.revision }
		});
		expect(added.ok()).toBe(true);
	}
	return id;
}

async function endRoom(session: Signed, id: string): Promise<void> {
	await session.ctx.request
		.delete(`/api/v1/party/rooms/${id}`, {
			headers: { Origin: session.origin, 'X-CSRF-Token': session.csrf }
		})
		.catch(() => undefined);
}

test('the Party room keeps a readable room card at 1024 and clears the player bar', async ({
	browser,
	baseURL
}) => {
	for (const viewport of [
		{ width: 1024, height: 768 },
		{ width: 1024, height: 600 }
	]) {
		const host = await signedInContext(browser, baseURL, viewport);
		const id = await makeRoom(host, []);
		try {
			await host.page.goto(`/party?room=${id}`);
			await expect(host.page.getByRole('heading', { level: 1, name: 'Spacing room' })).toBeVisible();
			const title = host.page.locator('.current .track-title');
			await expect(title).toHaveText('Nothing playing');

			// The card keeps at least 24rem, and the heading wraps only between
			// words: two lines at most, and never wider than its box.
			const card = await host.page.locator('.now-card').boundingBox();
			expect(card!.width, `${viewport.height}px room card`).toBeGreaterThanOrEqual(383);
			const measured = await title.evaluate((node) => {
				const style = getComputedStyle(node);
				const lines = Math.round(
					node.getBoundingClientRect().height / parseFloat(style.lineHeight)
				);
				return { lines, fits: node.scrollWidth <= node.clientWidth + 1 };
			});
			expect(measured.lines).toBeLessThanOrEqual(2);
			expect(measured.fits).toBe(true);

			// Scrolled to the end, nothing hides under the fixed player bar.
			await host.page.evaluate(() => window.scrollTo(0, document.documentElement.scrollHeight));
			const player = await host.page.locator('.player').boundingBox();
			const last = await host.page.locator('.room-layout > :last-child').boundingBox();
			expect(player).not.toBeNull();
			expect(last!.y + last!.height).toBeLessThanOrEqual(player!.y);
		} finally {
			await endRoom(host, id);
			await host.ctx.close();
		}
	}
});

test('Party queue rows stay one line with spaced meta and 44 px controls', async ({
	browser,
	baseURL
}) => {
	const host = await signedInContext(browser, baseURL, { width: 390, height: 844 });
	const id = await makeRoom(host, ['trk-101', 'trk-102']);
	try {
		await host.page.goto(`/party?room=${id}`);
		const rows = host.page.locator('.queue-row');
		await expect(rows).toHaveCount(2);
		for (const row of await rows.all()) {
			const box = await row.boundingBox();
			expect(box!.height, 'row height').toBeGreaterThanOrEqual(64);
			expect(box!.height, 'row is one line, not a second action row').toBeLessThan(90);
			for (const button of await row.getByRole('button').all()) {
				const target = await button.boundingBox();
				expect(target!.height).toBeGreaterThanOrEqual(44);
				expect(target!.width).toBeGreaterThanOrEqual(44);
			}
		}
		// The middot keeps a space on both sides.
		await expect(host.page.locator('.queue-meta').first()).toContainText(
			/Added by .+ · \d+:\d{2}/
		);

		// Move and Remove live behind More; the strip keeps 8 px gaps.
		const second = rows.nth(1);
		const title = (await second.locator('.queue-title').innerText()).trim();
		const more = second.getByRole('button', { name: `More actions for ${title}` });
		await expect(more).toHaveAttribute('aria-expanded', 'false');
		await more.click();
		await expect(more).toHaveAttribute('aria-expanded', 'true');
		const strip = second.getByRole('group', { name: `Actions for ${title}` });
		const buttons = await strip.getByRole('button').all();
		expect(buttons.length).toBeGreaterThanOrEqual(2);
		const boxes = await Promise.all(buttons.map((button) => button.boundingBox()));
		for (let index = 1; index < boxes.length; index += 1) {
			const gap = boxes[index]!.x - (boxes[index - 1]!.x + boxes[index - 1]!.width);
			expect(gap).toBeGreaterThanOrEqual(8);
		}
		await more.focus();
		await host.page.keyboard.press('Escape');
		await expect(more).toHaveAttribute('aria-expanded', 'false');
		await expect(more).toBeFocused();
	} finally {
		await endRoom(host, id);
		await host.ctx.close();
	}
});

test('Settings #account lands on Account, with a 44 px switch and a clear palette state', async ({
	browser,
	baseURL
}) => {
	const user = await signedInContext(browser, baseURL, { width: 390, height: 844 });
	try {
		await user.page.goto('/settings#account');
		const account = user.page.locator('#account');
		await expect(account).toBeVisible();
		await expect(account.getByRole('heading', { level: 2, name: 'Account' })).toBeVisible();
		const accountBox = await account.boundingBox();
		expect(accountBox!.y).toBeGreaterThanOrEqual(0);
		expect(accountBox!.y).toBeLessThan(160);

		const heading = await user.page
			.getByRole('heading', { level: 1, name: 'Settings' })
			.evaluate((node) => parseFloat(getComputedStyle(node).fontSize));
		expect(heading).toBe(28);

		const toggle = user.page.getByRole('switch', { name: /Keep playing similar tracks/ });
		const row = await user.page.locator('.switch-row').boundingBox();
		expect(row!.height).toBeGreaterThanOrEqual(56);
		const target = await toggle.boundingBox();
		expect(target!.height).toBeGreaterThanOrEqual(44);
		expect(target!.width).toBeGreaterThanOrEqual(44);

		// One selected palette per slot: a ring plus a 24 px badge.
		await expect(user.page.locator('.palette-check')).toHaveCount(2);
		const badge = await user.page.locator('.palette-check').first().boundingBox();
		expect(badge!.width).toBeGreaterThanOrEqual(24);
		const ring = await user.page
			.locator('.palette-options label.selected .palette-preview')
			.first()
			.evaluate((node) => getComputedStyle(node).outlineWidth);
		expect(ring).toBe('2px');
	} finally {
		await user.ctx.close();
	}
});

test('Sign-in has no mode pill or server line, with 44 px targets and 16 px inputs', async ({
	browser,
	baseURL
}) => {
	if (!baseURL) throw new Error('Fixture base URL is required.');
	for (const width of [320, 390]) {
		const ctx = await browser.newContext({ baseURL, viewport: { width, height: 700 } });
		const page = await ctx.newPage();
		try {
			await page.goto('/setup');
			await expect(page.getByRole('heading', { name: 'Sign in with Jellyfin' })).toBeVisible();
			// The segmented mode pill and the "Server: …" line are gone in
			// every state; Quick Connect is one quiet secondary instead.
			await expect(page.locator('.modes')).toHaveCount(0);
			await expect(page.locator('.setup')).not.toContainText('Server:');
			const secondary = page.getByRole('button', { name: 'Use Quick Connect' });
			await expect(secondary).toBeVisible();
			expect((await secondary.boundingBox())!.height).toBeGreaterThanOrEqual(44);
			const toggle = page.getByRole('button', { name: 'Show' });
			await expect(toggle).toBeVisible();
			const toggleBox = await toggle.boundingBox();
			expect(toggleBox!.height).toBeGreaterThanOrEqual(44);
			expect(toggleBox!.width).toBeGreaterThanOrEqual(44);
			for (const label of ['Username', 'Password']) {
				const size = await page
					.getByLabel(label)
					.evaluate((node) => parseFloat(getComputedStyle(node).fontSize));
				expect(size).toBeGreaterThanOrEqual(16);
			}
			expect(
				await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)
			).toBeLessThanOrEqual(0);
			// The header block is left-aligned as one: once the boot FLIP glide
			// lands the 56px mark, its left edge shares the title's and the
			// subtitle's left edge at both widths (within 0.5px).
			await expect
				.poll(async () => {
					const box = await page.locator('[data-signin-mark]').boundingBox();
					return box ? Math.abs(box.width - 56) : Number.POSITIVE_INFINITY;
				})
				.toBeLessThanOrEqual(1);
			// …and poll the last pixel of glide travel against the heading.
			await expect
				.poll(async () => {
					const [markBox, titleBox] = await Promise.all([
						page.locator('[data-signin-mark]').boundingBox(),
						page.getByRole('heading', { name: 'Sign in with Jellyfin' }).boundingBox()
					]);
					return markBox && titleBox
						? Math.abs(markBox.x - titleBox.x)
						: Number.POSITIVE_INFINITY;
				})
				.toBeLessThanOrEqual(0.5);
			const left = async (locator: ReturnType<typeof page.locator>) => {
				const box = await locator.boundingBox();
				expect(box).not.toBeNull();
				return box!.x;
			};
			const markLeft = await left(page.locator('[data-signin-mark]'));
			expect(
				Math.abs(
					(await left(page.getByRole('heading', { name: 'Sign in with Jellyfin' }))) - markLeft
				)
			).toBeLessThanOrEqual(0.5);
			expect(Math.abs((await left(page.locator('.intro p'))) - markLeft)).toBeLessThanOrEqual(0.5);
		} finally {
			await ctx.close();
		}
	}
});

test('Downloads uses the shared header and empty state with a 44 px disclosure', async ({
	browser,
	baseURL
}) => {
	const user = await signedInContext(browser, baseURL, { width: 390, height: 844 });
	try {
		await user.page.goto('/library/downloads');
		const header = user.page.locator('header.page-header');
		await expect(header.getByRole('heading', { level: 1, name: 'Downloads' })).toBeVisible();
		await expect(user.page.locator('.empty-state')).toContainText('No downloads yet');

		await user.page.goto('/album/alb-1');
		await user.page.getByRole('button', { name: /Download album/ }).click();
		// Leaving the album page mid-transfer would pause it: wait for the manifest.
		await expect
			.poll(
				() =>
					user.page.evaluate(
						() =>
							new Promise<number>((resolve) => {
								const open = indexedDB.open('music-cache');
								open.onerror = () => resolve(0);
								open.onsuccess = () => {
									const db = open.result;
									if (!db.objectStoreNames.contains('downloadManifests')) {
										db.close();
										resolve(0);
										return;
									}
									const all = db
										.transaction('downloadManifests', 'readonly')
										.objectStore('downloadManifests')
										.getAll();
									all.onsuccess = () => {
										db.close();
										resolve(all.result.length);
									};
									all.onerror = () => {
										db.close();
										resolve(0);
									};
								};
							})
					),
				{ timeout: 30_000 }
			)
			.toBeGreaterThan(0);
		await user.page.goto('/library/downloads');
		await expect(user.page.locator('.download-album')).toBeVisible();
		const summary = await user.page.locator('.tracks summary').first().boundingBox();
		expect(summary!.height).toBeGreaterThanOrEqual(44);
	} finally {
		await user.ctx.close();
	}
});
