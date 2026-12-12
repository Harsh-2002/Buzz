import { expect, test, type Page } from '@playwright/test';
import { e2ePassword, e2eSecondPassword, e2eSecondUsername, e2eUsername, isComposed } from './e2e-env.ts';

let sequence = 0;

function unique(prefix: string): string {
	sequence += 1;
	return `${prefix} ${sequence}`;
}

async function signIn(page: Page, username = e2eUsername, password = e2ePassword): Promise<void> {
	await page.goto('/setup');
	await page.getByLabel('Username').fill(username);
	await page.getByLabel('Password').fill(password);
	await page.getByRole('button', { name: 'Sign in' }).click();
	await page.waitForURL('/');
	await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
}

async function createPlaylist(
	page: Page,
	name: string,
	trackIds: string[],
	isPublic = false
): Promise<string> {
	const result = await page.evaluate(
		async ({ name, trackIds, isPublic }) => {
			const state = await (await fetch('/api/v1/auth/state')).json();
			const response = await fetch('/api/v1/playlists', {
				method: 'POST',
				headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': state.csrfToken },
				body: JSON.stringify({ name, trackIds, isPublic })
			});
			return { status: response.status, body: await response.json().catch(() => null) };
		},
		{ name, trackIds, isPublic }
	);
	expect(result.status, JSON.stringify(result.body)).toBe(201);
	return (result.body as { id: string }).id;
}

const SUGGESTIONS = /\/api\/v1\/playlists\/pl-[0-9a-f]{12}\/suggestions/;

function section(page: Page) {
	return page.locator('#main-content section.suggestions');
}

async function openPlaylist(page: Page, id: string, name: string): Promise<void> {
	await page.goto(`/playlist/${id}`);
	await expect(page.getByRole('heading', { level: 1, name })).toBeVisible();
	await expect(page.locator('.playlist-row').first()).toBeVisible();
}

test.describe('playlist suggestions', () => {
	test.skip(isComposed, 'Playlist tests write through the fixture app, not a real Jellyfin.');

	test.beforeEach(async ({ page }) => {
		await signIn(page);
	});

	for (const viewport of [
		{ name: 'desktop', width: 1440, height: 900 },
		{ name: 'phone', width: 390, height: 844 }
	]) {
		test(`stays collapsed, loads once on expand, and adds optimistically (${viewport.name})`, async ({
			page
		}) => {
			await page.setViewportSize({ width: viewport.width, height: viewport.height });
			const name = unique('Suggest Me');
			const id = await createPlaylist(page, name, ['trk-101', 'trk-102']);
			const requests: string[] = [];
			page.on('request', (request) => {
				if (SUGGESTIONS.test(request.url())) requests.push(request.url());
			});
			await openPlaylist(page, id, name);

			const toggle = section(page).getByRole('button', { name: 'Suggested songs' });
			await expect(toggle).toHaveAttribute('aria-expanded', 'false');
			await expect(section(page).locator('.item')).toHaveCount(0);
			await page.waitForTimeout(400);
			expect(requests, 'a collapsed section must not request anything').toHaveLength(0);

			await toggle.click();
			await expect(toggle).toHaveAttribute('aria-expanded', 'true');
			const rows = section(page).locator('.item');
			await expect(rows.first()).toBeVisible();
			expect(requests).toHaveLength(1);
			expect(await rows.count()).toBeGreaterThan(0);
			// Collapsing and re-opening reuses what is loaded.
			await toggle.click();
			await toggle.click();
			await expect(rows.first()).toBeVisible();
			expect(requests).toHaveLength(1);

			// Every row explains itself, never repeats a playlist song, and has a
			// 44 px Add target.
			const titles = await rows.locator('.title').allTextContents();
			expect(titles).not.toContain('Glass Meridian');
			expect(titles).not.toContain('Paper Orbit');
			await expect(rows.first().locator('.reason')).not.toHaveText('');
			const add = rows.first().getByRole('button', { name: /^Add / });
			const box = await add.boundingBox();
			expect(box?.width).toBeGreaterThanOrEqual(44);
			expect(box?.height).toBeGreaterThanOrEqual(44);
			expect(
				await page.evaluate(
					() => document.documentElement.scrollWidth - document.documentElement.clientWidth
				)
			).toBeLessThanOrEqual(0);

			// Adding reads Added at once, nothing in the list moves, and the song
			// appears in the playlist.
			const firstTitle = (await rows.first().locator('.title').textContent())?.trim() ?? '';
			const before = await rows.evaluateAll((nodes) =>
				nodes.map((node) => Math.round(node.getBoundingClientRect().top + window.scrollY))
			);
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
			const trackCount = await page.locator('.playlist-row').count();
			// Hold the add on the server: the optimistic Added state must not
			// shift anything. (Once released, the new playlist row above the
			// section legitimately moves every suggestion down by one row;
			// the uniform-shift check below is what covers that, not raw CLS,
			// whose input-exclusion window would depend on server latency.)
			let releaseAdd: () => void = () => {};
			const addGate = new Promise<void>((resolve) => {
				releaseAdd = resolve;
			});
			await page.route(/\/api\/v1\/playlists\/pl-[0-9a-f]{12}\/tracks$/, async (route) => {
				if (route.request().method() !== 'POST') return route.continue();
				await addGate;
				return route.continue();
			});
			await add.click();
			await expect(rows.first().getByRole('button', { name: `${firstTitle} added` })).toBeDisabled();
			await expect(page.locator('.playlist-row')).toHaveCount(trackCount);
			expect(await page.evaluate(() => (window as unknown as { __cls: number }).__cls)).toBeLessThanOrEqual(
				0.001
			);
			releaseAdd();
			await expect(page.locator('.playlist-row')).toHaveCount(trackCount + 1);
			await expect(page.locator('.playlist-row', { hasText: firstTitle })).toHaveCount(1);
			const after = await rows.evaluateAll((nodes) =>
				nodes.map((node) => Math.round(node.getBoundingClientRect().top + window.scrollY))
			);
			// The playlist grew by a row above the section, so every suggestion
			// moved by the same amount and none moved relative to the others.
			const shift = after[0] - before[0];
			expect(shift).toBeGreaterThan(0);
			expect(after.map((top, index) => top - before[index])).toEqual(after.map(() => shift));
		});
	}

	test('Refresh asks for songs it has not shown and never repeats a batch', async ({ page }) => {
		await page.setViewportSize({ width: 1440, height: 900 });
		const name = unique('Refresh Me');
		const id = await createPlaylist(page, name, ['trk-101']);
		const urls: string[] = [];
		page.on('request', (request) => {
			if (SUGGESTIONS.test(request.url())) urls.push(request.url());
		});
		await openPlaylist(page, id, name);
		await section(page).getByRole('button', { name: 'Suggested songs' }).click();
		const rows = section(page).locator('.item');
		await expect(rows.first()).toBeVisible();
		const first = await rows.evaluateAll((nodes) => nodes.map((node) => node.getAttribute('data-suggestion')));

		await page.route(SUGGESTIONS, async (route) => {
			await new Promise((resolve) => setTimeout(resolve, 600));
			await route.continue();
		});
		await section(page).getByRole('button', { name: 'Refresh', exact: true }).click();
		await expect.poll(() => urls.length).toBe(2);
		expect(urls[1]).toContain('exclude=');
		// Refresh keeps the old rows on screen until the new batch arrives, so a
		// visible row proves nothing: wait until the shown set has been replaced.
		const shownIds = () =>
			rows.evaluateAll((nodes) => nodes.map((node) => node.getAttribute('data-suggestion') ?? ''));
		await expect
			.poll(async () => (await shownIds()).some((id) => first.includes(id)), {
				message: 'the refreshed batch must replace the old one'
			})
			.toBe(false);
		const second = await shownIds();
		expect(second.length).toBeGreaterThan(0);
		expect(new Set(second).size).toBe(second.length);
	});

	test('shows a retryable error and an empty state, and survives navigation', async ({ page }) => {
		await page.setViewportSize({ width: 1440, height: 900 });
		const name = unique('Flaky');
		const id = await createPlaylist(page, name, ['trk-101']);
		let failing = true;
		await page.route(SUGGESTIONS, async (route) => {
			if (failing) {
				await route.fulfill({
					status: 500,
					contentType: 'application/json',
					body: JSON.stringify({ error: { code: 'internal', message: 'boom', retryable: true } })
				});
				return;
			}
			await route.continue();
		});
		await openPlaylist(page, id, name);
		await section(page).getByRole('button', { name: 'Suggested songs' }).click();
		const alert = section(page).locator('.empty-state[role="alert"]');
		await expect(alert).toContainText("Couldn't load suggestions.");
		failing = false;
		await alert.getByRole('button', { name: 'Try again' }).click();
		await expect(section(page).locator('.item').first()).toBeVisible();

		// Navigating to another playlist never carries these suggestions over.
		const otherName = unique('Other');
		const other = await createPlaylist(page, otherName, ['trk-109']);
		await page.route(SUGGESTIONS, async (route) => {
			await route.fulfill({
				status: 200,
				contentType: 'application/json',
				body: JSON.stringify({ items: [], generatedAt: new Date().toISOString() })
			});
		});
		await openPlaylist(page, other, otherName);
		await expect(section(page).getByRole('button', { name: 'Suggested songs' })).toHaveAttribute(
			'aria-expanded',
			'false'
		);
		await section(page).getByRole('button', { name: 'Suggested songs' }).click();
		await expect(section(page).locator('.empty-state')).toContainText('No suggestions yet');
		await expect(section(page).locator('.item')).toHaveCount(0);
	});

	test('shows Added before the server answers', async ({ page }) => {
		await page.setViewportSize({ width: 1440, height: 900 });
		const name = unique('Optimistic');
		const id = await createPlaylist(page, name, ['trk-101']);
		await openPlaylist(page, id, name);
		await section(page).getByRole('button', { name: 'Suggested songs' }).click();
		const rows = section(page).locator('.item');
		await expect(rows.first()).toBeVisible();
		let release: () => void = () => {};
		const gate = new Promise<void>((resolve) => (release = resolve));
		await page.route(/\/api\/v1\/playlists\/pl-[0-9a-f]{12}\/tracks$/, async (route) => {
			if (route.request().method() !== 'POST') return route.continue();
			await gate;
			await route.continue();
		});
		const title = (await rows.first().locator('.title').textContent())?.trim() ?? '';
		await rows.first().getByRole('button', { name: /^Add / }).click();
		// The POST is still held, yet the row already reads Added.
		await expect(rows.first().getByRole('button', { name: `${title} added` })).toBeDisabled();
		await expect(page.locator('.playlist-row', { hasText: title })).toHaveCount(0);
		release();
		await expect(page.locator('.playlist-row', { hasText: title })).toHaveCount(1);
	});

	test('puts a failed add back and says why', async ({ page }) => {
		await page.setViewportSize({ width: 1440, height: 900 });
		const name = unique('Failing Add');
		const id = await createPlaylist(page, name, ['trk-101']);
		await openPlaylist(page, id, name);
		await section(page).getByRole('button', { name: 'Suggested songs' }).click();
		const rows = section(page).locator('.item');
		await expect(rows.first()).toBeVisible();
		await page.route(/\/api\/v1\/playlists\/pl-[0-9a-f]{12}\/tracks$/, async (route) => {
			if (route.request().method() !== 'POST') return route.continue();
			await route.fulfill({
				status: 403,
				contentType: 'application/json',
				body: JSON.stringify({ error: { code: 'forbidden', message: 'No.', retryable: false } })
			});
		});
		const title = (await rows.first().locator('.title').textContent())?.trim() ?? '';
		await rows.first().getByRole('button', { name: /^Add / }).click();
		await expect(section(page).getByRole('alert')).toContainText(
			"You don't have permission to change this playlist."
		);
		await expect(rows.first().getByRole('button', { name: new RegExp(`^Add ${title}`) })).toBeEnabled();
	});

	test('is not offered on a playlist this account cannot edit', async ({ page, browser }) => {
		const name = unique('Not Mine');
		const origin = new URL(page.url()).origin;
		const other = await browser.newContext({ baseURL: origin });
		const otherPage = await other.newPage();
		let id = '';
		try {
			await signIn(otherPage, e2eSecondUsername, e2eSecondPassword);
			id = await createPlaylist(otherPage, name, ['trk-104', 'trk-105'], true);
		} finally {
			await other.close();
		}
		await page.goto(`/playlist/${id}`);
		await expect(page.getByRole('heading', { level: 1, name })).toBeVisible();
		await expect(page.locator('.playlist-row').first()).toBeVisible();
		await expect(section(page)).toHaveCount(0);
	});
});
