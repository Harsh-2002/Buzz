import { expect, test, type BrowserContext, type Page } from '@playwright/test';
import {
	e2ePassword,
	e2eSecondPassword,
	e2eSecondUsername,
	e2eUsername,
	isComposed
} from './e2e-env.ts';

// The browser-tab title shows the loaded track as `Title • Artist` and gives
// each route's own title back when nothing is loaded. The fixture library has
// "Glass Meridian" then "Paper Orbit", both by Aster Vale, on album alb-1.
const FIRST = 'Glass Meridian • Aster Vale';
const SECOND = 'Paper Orbit • Aster Vale';

async function signIn(page: Page, username = e2eUsername, password = e2ePassword): Promise<void> {
	await page.goto('/setup');
	const button = page.getByRole('button', { name: 'Sign in' });
	await button.waitFor({ state: 'visible' });
	await page.getByLabel('Username').fill(username);
	await page.getByLabel('Password').fill(password);
	await button.click();
	await page.waitForURL('/');
	await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
}

async function signOut(page: Page): Promise<void> {
	await page.goto('/settings');
	await page.getByRole('button', { name: 'Sign out' }).click();
	await page.waitForURL('/setup');
}

async function playAlbum(page: Page): Promise<void> {
	await page.goto('/album/alb-1');
	await page.locator('.album-hero .button--primary', { hasText: 'Play' }).click();
	await expect
		.poll(() => page.evaluate(() => !document.querySelector('audio')?.paused), { timeout: 10_000 })
		.toBe(true);
}

// Client-side navigation only (a full load would restore, not keep, the song):
// the sidebar's own links, or a Library tab after opening Library.
const LIBRARY_TABS = ['Albums', 'Artists', 'Genres', 'Songs', 'Playlists'];
async function navTo(page: Page, name: string): Promise<void> {
	const main = page.getByRole('navigation', { name: 'Main' });
	if (LIBRARY_TABS.includes(name)) {
		const tab = page.getByRole('link', { name, exact: true });
		if (!(await tab.first().isVisible())) await main.getByRole('link', { name: 'Library', exact: true }).click();
		await tab.first().click();
		await expect(page.getByRole('heading', { level: 1, name })).toBeVisible();
		return;
	}
	await main.getByRole('link', { name, exact: true }).click();
}

test.describe('tab title', () => {
	test.use({ viewport: { width: 1280, height: 860 } });

	test('shows Title • Artist while playing, follows skips, stays on pause and across routes', async ({
		page
	}) => {
		await signIn(page);
		await navTo(page, 'Songs');
		await expect.poll(() => page.title()).toBe('Songs · Buzz');

		await playAlbum(page);
		await expect.poll(() => page.title()).toBe(FIRST);

		// Sample the title at every frame from here on: a route title must never
		// be on screen, even for one frame, while the song is loaded.
		await page.evaluate(() => {
			const seen = new Set<string>();
			(window as unknown as { __titles: Set<string> }).__titles = seen;
			const sample = () => {
				seen.add(document.title);
				requestAnimationFrame(sample);
			};
			requestAnimationFrame(sample);
		});

		// Skip with the player's Next control.
		await page.getByRole('region', { name: 'Player', exact: true }).getByRole('button', { name: 'Next' }).click();
		await expect.poll(() => page.title()).toBe(SECOND);

		// Queue advance when a track ends.
		await page.locator('audio').evaluate((element) => element.dispatchEvent(new Event('ended')));
		await expect.poll(() => page.title()).not.toBe(SECOND);
		const advanced = await page.title();
		expect(advanced).toMatch(/^.+ • Aster Vale$/);

		// Pause keeps the same text.
		await page
			.getByRole('region', { name: 'Player', exact: true })
			.getByRole('button', { name: 'Pause' })
			.click();
		await expect.poll(() => page.evaluate(() => document.querySelector('audio')?.paused)).toBe(true);
		expect(await page.title()).toBe(advanced);

		// Client-side navigation keeps the song over each route's own title.
		for (const link of ['Albums', 'Artists', 'Songs', 'Home']) {
			await navTo(page, link);
			await expect(page.getByRole('heading', { level: 1, name: link })).toBeVisible();
			await expect.poll(() => page.title()).toBe(advanced);
		}
		const titles = await page.evaluate(
			() => Array.from((window as unknown as { __titles: Set<string> }).__titles)
		);
		expect(titles.filter((title) => / · Buzz$/.test(title)), `route titles seen: ${titles.join(' | ')}`)
			.toEqual([]);

		await page.goto('/settings'); // a full load: the queue is restored, paused
		await expect.poll(() => page.title()).toBe(advanced);

		// After the reload, a route change still shows the song.
		await navTo(page, 'Albums');
		await expect.poll(() => page.title()).toBe(advanced);
	});

	test('a reload restores the loaded track paused, titled like a playing one', async ({ page }) => {
		await signIn(page);
		await playAlbum(page);
		await expect.poll(() => page.title()).toBe(FIRST);
		await page.reload();
		await expect(page.locator('#music-boot')).toHaveCount(0);
		await expect(page.locator('audio')).toHaveCount(1);
		await expect.poll(() => page.title()).toBe(FIRST);
		expect(await page.evaluate(() => document.querySelector('audio')?.paused)).toBe(true);
	});

	test('sign-out and an account switch give the route title back', async ({ page }) => {
		await signIn(page);
		await playAlbum(page);
		await expect.poll(() => page.title()).toBe(FIRST);

		await signOut(page);
		await expect.poll(() => page.title()).toBe('Sign in · Buzz');

		// The next account starts with nothing loaded: no leftover song.
		await signIn(page, e2eSecondUsername, e2eSecondPassword);
		await expect.poll(() => page.title()).toBe('Home · Buzz');
		await navTo(page, 'Songs');
		await expect.poll(() => page.title()).toBe('Songs · Buzz');
	});

	test('the Now Playing and Queue routes also keep the song', async ({ page }) => {
		await signIn(page);
		await playAlbum(page);
		await page.goto('/queue');
		await expect(page.getByRole('heading', { level: 1, name: 'Queue' })).toBeVisible();
		await expect.poll(() => page.title()).toBe(FIRST);
		await page.goto('/now-playing');
		await expect.poll(() => page.title()).toBe(FIRST);
	});

	test('a Party guest page keeps its own title', async ({ browser, baseURL }) => {
		test.skip(isComposed, 'Needs the fixture Party rooms; the Go API has its own composed specs.');
		if (!baseURL) throw new Error('Fixture base URL is required.');
		const origin = new URL(baseURL).origin;
		const ctx = await browser.newContext({ baseURL, viewport: { width: 1280, height: 860 } });
		let guestCtx: BrowserContext | undefined;
		try {
			const login = await ctx.request.post('/api/v1/auth/password', {
				headers: { Origin: origin },
				data: { username: e2eUsername, password: e2ePassword, deviceId: `title-${Date.now().toString(36)}` }
			});
			expect(login.ok()).toBe(true);
			const state = (await (await ctx.request.get('/api/v1/auth/state')).json()) as { csrfToken: string };
			const created = await ctx.request.post('/api/v1/party/rooms', {
				headers: { Origin: origin, 'X-CSRF-Token': state.csrfToken },
				data: { name: 'Title room', visibility: 'public', guestLinkMinutes: 15, guestAcknowledgement: true }
			});
			expect(created.status()).toBe(201);
			const room = (await created.json()) as { room: { id: string; revision: number }; guestUrl: string };

			// A member tab with a song loaded, then a guest tab. The guest needs
			// its own context: in the signed-in context a public link hands over
			// to the member app by design, so it is no longer a guest page.
			const member = await ctx.newPage();
			await playAlbum(member);
			await expect.poll(() => member.title()).toBe(FIRST);

			guestCtx = await browser.newContext({ baseURL, viewport: { width: 1280, height: 860 } });
			const guest = await guestCtx.newPage();
			await guest.goto(room.guestUrl);
			await expect(guest.getByRole('heading', { level: 1 })).toBeVisible();
			// The guest page sets its own `<title>` (the room, or the join page).
			await expect.poll(() => guest.title()).toMatch(/ · Buzz$/);
			const guestTitle = await guest.title();
			// Give a would-be title writer time to act, then check again.
			await guest.waitForTimeout(600);
			expect(await guest.title()).toBe(guestTitle);
			expect(guestTitle).not.toContain('•');
			expect(guestTitle).not.toContain('Glass Meridian');
			// The member tab is not affected by the guest tab.
			expect(await member.title()).toBe(FIRST);

			await ctx.request.delete(`/api/v1/party/rooms/${room.room.id}`, {
				headers: { Origin: origin, 'X-CSRF-Token': state.csrfToken },
				data: { revision: room.room.revision }
			});
		} finally {
			await guestCtx?.close().catch(() => undefined);
			await ctx.close().catch(() => undefined);
		}
	});
});
