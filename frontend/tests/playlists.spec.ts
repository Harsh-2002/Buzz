import { expect, test, type Page } from '@playwright/test';
import { e2ePassword, e2eSecondPassword, e2eSecondUsername, e2eUsername, isComposed } from './e2e-env.ts';

let sequence = 0;

function fixtureOnly(): void {
	test.skip(isComposed, 'Playlist tests write through the fixture app, not a real Jellyfin.');
}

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
	trackIds: string[] = [],
	isPublic = false
): Promise<void> {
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
}

function sidebarRow(page: Page, name: string) {
	return page.locator('.sidebar-scroll .playlists .row', { hasText: name });
}

async function expectNoHorizontalOverflow(page: Page): Promise<void> {
	expect(
		await page.evaluate(
			() => document.documentElement.scrollWidth - document.documentElement.clientWidth
		)
	).toBeLessThanOrEqual(0);
}

async function openRowMenu(page: Page, trackTitle: string): Promise<void> {
	const row = page.locator('.playlist-row', { hasText: trackTitle }).first();
	await row.locator('summary').click();
}

interface StoredQueue {
	index: number;
	titles: string[];
	context: { kind?: string; id?: string } | null;
}

async function storedQueue(page: Page): Promise<StoredQueue> {
	return page.evaluate(() => {
		const key = Object.keys(localStorage).find((entry) => entry.startsWith('music.queue.'));
		if (!key) return { index: -1, titles: [], context: null };
		const stored = JSON.parse(localStorage.getItem(key) ?? '{}') as {
			index?: number;
			items?: Array<{ title?: string }>;
			context?: { kind?: string; id?: string } | null;
		};
		return {
			index: stored.index ?? -1,
			titles: (stored.items ?? []).map((item) => item.title ?? ''),
			context: stored.context ?? null
		};
	});
}

function currentPlaylistId(page: Page): string {
	const match = /\/playlist\/(pl-[0-9a-f]{12})/.exec(page.url());
	if (!match) throw new Error(`Not on a playlist route: ${page.url()}`);
	return match[1];
}

async function playlistApi(
	page: Page,
	method: 'POST' | 'PUT' | 'DELETE',
	path: string,
	body?: unknown
): Promise<number> {
	return page.evaluate(
		async ({ method, path, body }) => {
			const state = (await (await fetch('/api/v1/auth/state')).json()) as {
				csrfToken?: string;
			};
			const response = await fetch(`/api/v1${path}`, {
				method,
				headers: {
					'Content-Type': 'application/json',
					'X-CSRF-Token': state.csrfToken ?? ''
				},
				body: body === undefined ? undefined : JSON.stringify(body)
			});
			await response.text().catch(() => '');
			return response.status;
		},
		{ method, path, body }
	);
}

test.describe('desktop playlists', () => {
	test.use({ viewport: { width: 1440, height: 900 } });

	test.beforeEach(async ({ page }) => {
		fixtureOnly();
		await signIn(page);
	});

	test('shows the sidebar empty state with a create affordance', async ({ page }) => {
		await page.route('**/api/v1/playlists?*', async (route) => {
			if (route.request().method() !== 'GET') {
				await route.continue();
				return;
			}
			await route.fulfill({
				status: 200,
				contentType: 'application/json',
				body: JSON.stringify({
					items: [],
					offset: 0,
					limit: 60,
					total: 0,
					hasMore: false,
					syncedAt: new Date().toISOString()
				})
			});
		});
		await page.reload();
		await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
		const nav = page.locator('nav.app-nav');
		await expect(nav.getByText('No playlists yet')).toBeVisible();
		await expect(nav.getByRole('button', { name: 'Create one' })).toBeVisible();
	});

	test('creates from the sidebar, opens the empty detail, and appears in Library', async ({ page }) => {
		const name = unique('Road Trip');
		const nav = page.locator('nav.app-nav');
		const create = nav.getByRole('button', { name: 'New playlist' });
		await create.click();
		const dialog = page.getByRole('dialog');
		await expect(dialog.getByRole('heading', { name: 'New playlist' })).toBeVisible();
		// The heading takes focus; the field waits for a tap or click (no auto-focus).
		await expect(dialog.getByRole('heading', { name: 'New playlist' })).toBeFocused();
		await expect(dialog.getByLabel('Name')).not.toBeFocused();
		await expect(dialog.getByRole('button', { name: 'Create', exact: true })).toBeDisabled();
		await page.keyboard.press('Escape');
		await expect(dialog).toBeHidden();
		await expect(create).toBeFocused();

		await create.click();
		await dialog.getByLabel('Name').fill(name);
		await dialog.getByRole('button', { name: 'Create', exact: true }).click();
		await page.waitForURL(/\/playlist\/pl-/);
		await expect(page.getByRole('heading', { level: 1, name })).toBeVisible();
		await expect(page.getByText('This playlist is empty')).toBeVisible();

		const row = sidebarRow(page, name);
		await expect(row).toContainText('0 songs');
		await expect(nav.locator('.nav-link[aria-current="page"]')).toHaveCount(1);

		await page.getByRole('link', { name: 'Library', exact: true }).click();
		await page.waitForURL('/library/albums');
		await page.locator('.library-nav').getByRole('link', { name: 'Playlists', exact: true }).click();
		await page.waitForURL('/library/playlists');
		await expect(page.getByRole('heading', { level: 1, name: 'Playlists' })).toBeVisible();
		await expect(page.locator('.liked-card')).toContainText('Liked Songs');
		await expect(page.locator('.playlist-card', { hasText: name })).toBeVisible();
		await expectNoHorizontalOverflow(page);

		await page.goto('/playlist/pl-000000000000');
		await expect(page.getByText('Playlist not found')).toBeVisible();
		await expect(page.getByRole('link', { name: 'Back to playlists' })).toBeVisible();
	});

	test('adds from a track menu, keeps recents, and allows duplicates', async ({ page }) => {
		const name = unique('Mix');
		await createPlaylist(page, name);
		await page.goto('/album/alb-1');
		await page.locator('.track-row').first().locator('summary').click();
		await page.getByRole('menuitem', { name: 'Add to playlist…' }).click();
		const picker = page.getByRole('dialog');
		await expect(picker.getByRole('heading', { name: 'Add to playlist' })).toBeVisible();
		const search = picker.getByRole('combobox', { name: 'Search playlists' });
		await expect(picker.getByRole('heading', { name: 'Add to playlist' })).toBeFocused();
		await expect(search).not.toBeFocused();
		await search.fill(name);
		await picker.getByRole('option', { name: new RegExp(name) }).click();
		await expect(page.locator('.toast')).toContainText(`Added to ${name}`);
		await expect(sidebarRow(page, name)).toContainText('1 song');

		await page.locator('.toast .close').click();
		await page.locator('.track-row').first().locator('summary').click();
		await page.getByRole('menuitem', { name: 'Add to playlist…' }).click();
		const second = page.getByRole('dialog');
		await expect(second.getByText('Recent', { exact: true })).toBeVisible();
		await expect(second.getByRole('option').first()).toContainText(name);
		await second.getByRole('option', { name: new RegExp(name) }).click();
		await expect(page.locator('.toast')).toContainText(`Added to ${name}`);
		await expect(sidebarRow(page, name)).toContainText('2 songs');
	});

	test('creates and fills a playlist from the picker in one step', async ({ page }) => {
		const name = unique('From Picker');
		await page.goto('/album/alb-1');
		const track = await page.locator('.track-row').first().locator('.title-label').textContent();
		await page.locator('.track-row').first().locator('summary').click();
		await page.getByRole('menuitem', { name: 'Add to playlist…' }).click();
		const picker = page.getByRole('dialog');
		await picker.getByRole('button', { name: 'New playlist…' }).click();
		const dialog = page.getByRole('dialog');
		await expect(dialog.getByRole('heading', { name: 'New playlist' })).toBeVisible();
		await dialog.getByLabel('Name').fill(name);
		await dialog.getByRole('button', { name: 'Create', exact: true }).click();
		await expect(page.locator('.toast')).toContainText(`Created ${name}`);
		await page.locator('.toast').getByRole('link', { name: 'Open' }).click();
		await page.waitForURL(/\/playlist\/pl-/);
		await expect(page.getByRole('heading', { level: 1, name })).toBeVisible();
		await expect(page.locator('.playlist-row')).toHaveCount(1);
		await expect(page.locator('.playlist-row')).toContainText(track ?? '');
		await expect(sidebarRow(page, name)).toContainText('1 song');
	});

	test('edits visibility, recovers from a 409, reorders, and removes', async ({ page }) => {
		const name = unique('Night Drive');
		await createPlaylist(page, name, ['trk-101', 'trk-102', 'trk-103']);
		await page.goto('/library/playlists');
		await page.locator('.playlist-card', { hasText: name }).click();
		await page.waitForURL(/\/playlist\/pl-/);
		await expect(page.locator('#main-content .playlist-head .meta')).toContainText('Private');
		await expect(page.locator('#main-content .back-link')).toHaveAttribute('href', '/library/playlists');

		const headerMore = page.locator('#main-content').getByRole('button', { name: `More options for ${name}` });
		await headerMore.click();
		await page.getByRole('menuitem', { name: 'Edit playlist…' }).click();
		const edit = page.getByRole('dialog');
		const visibility = edit.getByLabel('Public to other Jellyfin users');
		await expect(visibility).not.toBeChecked();
		await visibility.check();
		await expect(edit.getByText(/Anyone with access/)).toBeVisible();
		await visibility.uncheck();
		const renamed = `${name} Renamed`;
		await edit.getByLabel('Name').fill(renamed);
		await edit.getByRole('button', { name: 'Save', exact: true }).click();
		await expect(page.getByRole('heading', { level: 1, name: renamed })).toBeVisible();
		await expect(sidebarRow(page, renamed)).toContainText('3 songs');

		await headerMore.click();
		await page.getByRole('menuitem', { name: 'Edit playlist…' }).click();
		await page.getByLabel('Public to other Jellyfin users').check();
		await page.getByRole('dialog').getByRole('button', { name: 'Save', exact: true }).click();
		await expect(page.getByText('Public', { exact: false }).first()).toBeVisible();
		await sidebarRow(page, renamed).locator('.actions button').click();
		await page.getByRole('menuitem', { name: 'Edit playlist…' }).click();
		await expect(page.getByLabel('Public to other Jellyfin users')).toBeChecked();
		await page.getByRole('dialog').getByRole('button', { name: 'Cancel' }).click();

		const before = await page.locator('.playlist-row .title').allTextContents();
		await page.route('**/api/v1/playlists/*/tracks/*/position', async (route) => {
			if (route.request().method() !== 'PUT') {
				await route.continue();
				return;
			}
			await route.fulfill({
				status: 409,
				contentType: 'application/json',
				body: JSON.stringify({
					error: { code: 'conflict', message: 'This playlist changed. Review and try again.' }
				})
			});
		});
		await openRowMenu(page, before[0]);
		await page.getByRole('menuitem', { name: 'Move down' }).click();
		await expect(page.locator('.action-error')).toHaveCount(0);
		await expect(page.locator('[data-reorder-note]')).toContainText(
			'This playlist changed, so the latest order is shown.'
		);
		await expect(page.locator('.playlist-row .title')).toHaveText(before);
		await page.unroute('**/api/v1/playlists/*/tracks/*/position');

		await openRowMenu(page, before[0]);
		await page.getByRole('menuitem', { name: 'Move down' }).click();
		await expect(page.locator('[data-live="playlist"]')).toContainText(
			`Moved ${before[0]} to position 2 of 3.`
		);
		const moved = await page.locator('.playlist-row .title').allTextContents();
		expect(moved[0]).toBe(before[1]);
		expect(moved[1]).toBe(before[0]);
		await expect(page.getByLabel(`More options for ${before[0]}`)).toBeFocused();

		await openRowMenu(page, before[1]);
		await page.getByRole('menuitem', { name: 'Move to position…' }).click();
		const moveDialog = page.getByRole('dialog');
		const position = moveDialog.getByLabel(/New position/);
		await expect(position).toHaveValue('1');
		await position.fill('3');
		await moveDialog.getByRole('button', { name: 'Move' }).click();
		await expect(page.locator('[data-live="playlist"]')).toContainText(
			`Moved ${before[1]} to position 3 of 3.`
		);
		await expect(page.locator('.playlist-row .title')).toHaveText([
			before[0],
			before[2],
			before[1]
		]);

		await openRowMenu(page, before[1]);
		await page.getByRole('menuitem', { name: 'Remove from playlist' }).click();
		await expect(page.locator('[data-live="playlist"]')).toContainText(`Removed ${before[1]}.`);
		await expect(page.locator('.playlist-row')).toHaveCount(2);
		await expect(page.getByLabel(`More options for ${before[2]}`)).toBeFocused();
		await page.reload();
		await expect(page.getByRole('heading', { level: 1, name: renamed })).toBeVisible();
		await expect(page.locator('.playlist-row')).toHaveCount(2);
		const persisted = await page.locator('.playlist-row .title').allTextContents();
		expect(persisted[0]).toBe(before[0]);
	});

	test('turns reordering off with a visible reason when the playlist count hides entries', async ({
		page
	}) => {
		const name = unique('Hidden Entries');
		await createPlaylist(page, name, ['trk-101', 'trk-102', 'trk-103']);
		await page.route(
			(url) => /^\/api\/v1\/playlists\/pl-[0-9a-f]{12}$/.test(url.pathname),
			async (route) => {
				if (route.request().method() !== 'GET') {
					await route.continue();
					return;
				}
				const response = await route.fetch();
				const body = (await response.json()) as { total: number; trackCount: number };
				body.trackCount = body.total + 1;
				await route.fulfill({ response, json: body });
			}
		);
		await page.reload();
		await page.goto('/library/playlists');
		await page.locator('.playlist-card', { hasText: name }).click();
		await page.waitForURL(/\/playlist\/pl-/);
		await expect(page.getByRole('heading', { level: 1, name })).toBeVisible();
		await expect(page.locator('[data-reorder-note]')).toHaveText(
			'Some songs in this playlist are hidden from you, so reordering is off.'
		);

		await openRowMenu(page, 'Glass Meridian');
		await expect(page.getByRole('menuitem', { name: 'Move up' })).toBeDisabled();
		await expect(page.getByRole('menuitem', { name: 'Move down' })).toBeDisabled();
		await expect(page.getByRole('menuitem', { name: 'Move to top' })).toBeDisabled();
		await expect(page.getByRole('menuitem', { name: 'Move to position…' })).toBeDisabled();
		await expect(page.getByRole('menuitem', { name: 'Remove from playlist' })).toBeEnabled();
		await expect(page.locator('.menu-note')).toContainText(
			'Reordering is off while some songs are hidden or unavailable.'
		);
		await page.keyboard.press('Escape');
	});

	test('shuffles with the player so shuffle off restores the playlist order', async ({ page }) => {
		const name = unique('Shuffle Order');
		await createPlaylist(page, name, [
			'trk-101',
			'trk-102',
			'trk-103',
			'trk-104',
			'trk-105',
			'trk-106'
		]);
		await page.reload();
		await page.goto('/library/playlists');
		await page.locator('.playlist-card', { hasText: name }).click();
		await page.waitForURL(/\/playlist\/pl-/);
		const order = await page.locator('.playlist-row .title').allTextContents();
		expect(order).toHaveLength(6);

		await page
			.locator('#main-content')
			.getByRole('button', { name: 'Shuffle', exact: true })
			.click();
		await expect.poll(async () => (await storedQueue(page)).titles.length).toBe(6);
		const shuffled = await storedQueue(page);
		expect(shuffled.titles[0]).toBe(order[0]);
		expect([...shuffled.titles].sort()).toEqual([...order].sort());
		expect(shuffled.context).toMatchObject({ kind: 'playlist' });

		const shuffleButton = page
			.locator('.player')
			.getByRole('button', { name: 'Shuffle', exact: true });
		await expect(shuffleButton).toHaveAttribute('aria-pressed', 'true');
		await shuffleButton.click();
		await expect(shuffleButton).toHaveAttribute('aria-pressed', 'false');
		await expect.poll(async () => (await storedQueue(page)).titles).toEqual(order);
	});

	test('plays and queues every page of a 150-entry playlist', async ({ page }) => {
		const name = unique('Full Window');
		const ids = Array.from({ length: 150 }, (_, index) => `trk-${101 + (index % 24)}`);
		await createPlaylist(page, name, ids);
		await page.reload();
		await page.goto('/library/playlists');
		await page.locator('.playlist-card', { hasText: name }).click();
		await page.waitForURL(/\/playlist\/pl-/);
		const playlistUrl = page.url();
		await expect(page.getByRole('heading', { level: 1, name })).toBeVisible();
		await expect(page.locator('.playlist-row')).toHaveCount(100);

		await page.locator('#main-content').getByRole('button', { name: 'Play', exact: true }).click();
		await expect
			.poll(async () => (await storedQueue(page)).titles.length, { timeout: 15_000 })
			.toBe(150);
		const full = await storedQueue(page);
		expect(full.context).toMatchObject({ kind: 'playlist' });
		const ordered = full.titles;

		await page
			.locator('#main-content')
			.getByRole('button', { name: 'Shuffle', exact: true })
			.click();
		// The page action fetches the whole playlist before it turns shuffle on
		// and starts the queue. Wait for both observable effects before toggling
		// shuffle off from the player, otherwise the click can land while the
		// action is still preparing and enable shuffle instead of restoring it.
		const playerShuffle = page
			.locator('.player')
			.getByRole('button', { name: 'Shuffle', exact: true });
		await expect(playerShuffle).toHaveAttribute('aria-pressed', 'true');
		await expect
			.poll(
				async () => {
					const current = await storedQueue(page);
					return (
						current.titles.length === ordered.length &&
						current.titles.join('\u0000') !== ordered.join('\u0000')
					);
				},
				{ timeout: 15_000 }
			)
			.toBe(true);
		// The page action clears its busy state only after the new queue has
		// fully started, so its button is the completion signal.
		await expect(
			page.locator('#main-content').getByRole('button', { name: 'Shuffle', exact: true })
		).toBeEnabled();
		await playerShuffle.click();
		await expect
			.poll(async () => (await storedQueue(page)).titles, { timeout: 15_000 })
			.toEqual(ordered);

		await page.goto('/album/alb-1');
		await page.locator('.track-row').nth(1).locator('summary').click();
		await page.getByRole('menuitem', { name: 'Play', exact: true }).click();
		await expect.poll(async () => (await storedQueue(page)).titles.length).toBeLessThan(150);
		const base = await storedQueue(page);
		expect(base.titles.length).toBeGreaterThan(0);

		await page.goto(playlistUrl);
		await expect(page.locator('.playlist-row')).toHaveCount(100);
		await page.locator('#main-content').getByRole('button', { name: 'Add to queue' }).click();
		await expect
			.poll(async () => (await storedQueue(page)).titles.length, { timeout: 30_000 })
			.toBe(base.titles.length + 150);
		expect((await storedQueue(page)).titles.slice(base.titles.length)).toEqual(ordered);
	});

	test('moves beyond the loaded window without collapsing it', async ({ page }) => {
		const name = unique('Window Moves');
		const ids = Array.from({ length: 150 }, (_, index) => `trk-${101 + (index % 24)}`);
		await createPlaylist(page, name, ids);
		await page.reload();
		await page.goto('/library/playlists');
		await page.locator('.playlist-card', { hasText: name }).click();
		await page.waitForURL(/\/playlist\/pl-/);
		const id = currentPlaylistId(page);
		const titles = await page.locator('.playlist-row .title').allTextContents();
		expect(titles).toHaveLength(100);
		const beyond = (await page.evaluate(async (playlistId) => {
			const response = await fetch(`/api/v1/playlists/${playlistId}?limit=100&offset=100`);
			const body = (await response.json()) as { tracks: Array<{ title: string }> };
			return body.tracks.map((track) => track.title);
		}, id)) as string[];
		expect(beyond.length).toBeGreaterThan(0);

		await page.locator('.playlist-row[data-position="99"] summary').click();
		await page.getByRole('menuitem', { name: 'Move down' }).click();
		await expect(page.locator('[data-live="playlist"]')).toContainText(
			`Moved ${titles[99]} to position 101 of 150.`
		);
		await expect(page.locator('.playlist-row')).toHaveCount(101);
		const afterDown = await page.locator('.playlist-row .title').allTextContents();
		expect(afterDown[99]).toBe(beyond[0]);
		expect(afterDown[100]).toBe(titles[99]);
		await expect(page.locator('.playlist-row[data-position="100"] summary')).toBeFocused();

		await page.locator('.playlist-row[data-position="0"] summary').click();
		await page.getByRole('menuitem', { name: 'Move to position…' }).click();
		const dialog = page.getByRole('dialog');
		await dialog.getByLabel(/New position/).fill('120');
		await dialog.getByRole('button', { name: 'Move' }).click();
		await expect(page.locator('[data-live="playlist"]')).toContainText(
			`Moved ${titles[0]} to position 120 of 150.`
		);
		await expect(page.locator('.playlist-row')).toHaveCount(120);
		expect((await page.locator('.playlist-row .title').allTextContents())[119]).toBe(titles[0]);
		await expect(page.locator('.playlist-row[data-position="119"] summary')).toBeFocused();
	});

	test('retries an edit with the current revision after a conflict', async ({ page }) => {
		const name = unique('Conflict Edit');
		await createPlaylist(page, name, ['trk-101']);
		await page.reload();
		await page.goto('/library/playlists');
		await page.locator('.playlist-card', { hasText: name }).click();
		await page.waitForURL(/\/playlist\/pl-/);
		const id = currentPlaylistId(page);

		await page.locator('#main-content').getByRole('button', { name: `More options for ${name}` }).click();
		await page.getByRole('menuitem', { name: 'Edit playlist…' }).click();
		const dialog = page.getByRole('dialog');
		await dialog.getByLabel('Name').fill(`${name} Saved`);
		expect(await playlistApi(page, 'PUT', `/playlists/${id}`, { name: `${name} External` })).toBe(200);
		await dialog.getByRole('button', { name: 'Save', exact: true }).click();
		await expect(dialog.locator('.error')).toContainText('This playlist changed');
		await dialog.getByRole('button', { name: 'Save', exact: true }).click();
		await expect(dialog).toBeHidden();
		await expect(page.getByRole('heading', { level: 1, name: `${name} Saved` })).toBeVisible();
	});

	test('retries a delete with the current revision after a conflict', async ({ page }) => {
		const name = unique('Conflict Delete');
		await createPlaylist(page, name, ['trk-101']);
		await page.reload();
		await page.goto('/library/playlists');
		await page.locator('.playlist-card', { hasText: name }).click();
		await page.waitForURL(/\/playlist\/pl-/);
		const id = currentPlaylistId(page);

		await page.locator('#main-content').getByRole('button', { name: `More options for ${name}` }).click();
		await page.getByRole('menuitem', { name: 'Delete playlist…' }).click();
		const dialog = page.getByRole('dialog');
		expect(await playlistApi(page, 'PUT', `/playlists/${id}`, { name: `${name} External` })).toBe(200);
		await dialog.getByRole('button', { name: 'Delete playlist' }).click();
		await expect(dialog.locator('.error')).toContainText('This playlist changed');
		await dialog.getByRole('button', { name: 'Delete playlist' }).click();
		await page.waitForURL('/library/playlists');
		await expect(page.locator('.toast')).toContainText('Playlist deleted.');
		await expect(page.locator('.playlist-card', { hasText: name })).toHaveCount(0);
	});

	test('treats a stale entry action as a silent refresh', async ({ page }) => {
		const name = unique('Stale Entry');
		await createPlaylist(page, name, ['trk-101', 'trk-102']);
		await page.reload();
		await page.goto('/library/playlists');
		await page.locator('.playlist-card', { hasText: name }).click();
		await page.waitForURL(/\/playlist\/pl-/);
		await page.route('**/api/v1/playlists/*/tracks/*', async (route) => {
			if (route.request().method() !== 'DELETE') {
				await route.continue();
				return;
			}
			await route.fulfill({
				status: 404,
				contentType: 'application/json',
				body: JSON.stringify({
					error: { code: 'not_found', message: 'This playlist changed.' }
				})
			});
		});
		await page.locator('.playlist-row').first().locator('summary').click();
		await page.getByRole('menuitem', { name: 'Remove from playlist' }).click();
		await expect(page.locator('.action-error')).toHaveCount(0);
		await expect(page.locator('.playlist-row')).toHaveCount(2);
		await page.unroute('**/api/v1/playlists/*/tracks/*');

		await page.route('**/api/v1/playlists/*/tracks/*/position', async (route) => {
			if (route.request().method() !== 'PUT') {
				await route.continue();
				return;
			}
			await route.fulfill({
				status: 404,
				contentType: 'application/json',
				body: JSON.stringify({
					error: { code: 'not_found', message: 'This playlist changed.' }
				})
			});
		});
		const before = await page.locator('.playlist-row .title').allTextContents();
		await page.locator('.playlist-row[data-position="0"] summary').click();
		await page.getByRole('menuitem', { name: 'Move down' }).click();
		await expect(page.locator('.action-error')).toHaveCount(0);
		await expect(page.locator('.playlist-row .title')).toHaveText(before);
		await page.unroute('**/api/v1/playlists/*/tracks/*/position');
	});

	test('hides a playlist deleted in another session live', async ({ page }) => {
		const name = unique('External Live Delete');
		await createPlaylist(page, name, ['trk-101']);
		await page.reload();
		await page.goto('/library/playlists');
		await expect(page.locator('.playlist-card', { hasText: name })).toBeVisible();
		await page.locator('.playlist-card', { hasText: name }).click();
		await page.waitForURL(/\/playlist\/pl-/);
		const id = currentPlaylistId(page);
		await page.goto('/library/playlists');
		await expect(page.locator('.playlist-card', { hasText: name })).toBeVisible();
		// Another session deletes it; this page learns over the live account stream.
		expect(await playlistApi(page, 'DELETE', `/playlists/${id}`)).toBe(204);
		await expect(page.locator('.playlist-card', { hasText: name })).toHaveCount(0, {
			timeout: 10_000
		});
	});

	test('hides a playlist deleted in another session after an action', async ({ page }) => {
		// With no live stream (offline) the stale page still recovers on the
		// next action: the server answers 'Playlist not found'.
		await page.route('**/api/v1/devices/me/events*', (route) => route.abort());
		const name = unique('External Delete');
		await createPlaylist(page, name, ['trk-101']);
		await page.reload();
		await page.goto('/library/playlists');
		await page.locator('.playlist-card', { hasText: name }).click();
		await page.waitForURL(/\/playlist\/pl-/);
		const id = currentPlaylistId(page);
		expect(await playlistApi(page, 'DELETE', `/playlists/${id}`)).toBe(204);
		await page.locator('.playlist-row').first().locator('summary').click();
		await page.getByRole('menuitem', { name: 'Remove from playlist' }).click();
		await expect(page.getByText('Playlist not found')).toBeVisible();
		await expect(page.locator('.action-error')).toHaveCount(0);
		await expect(page.getByRole('heading', { level: 1, name })).toHaveCount(0);
	});

	test('does not keep the previous playlist when the next one fails to load', async ({ page }) => {
		const first = unique('First Mix');
		const second = unique('Second Mix');
		await createPlaylist(page, first, ['trk-101']);
		await createPlaylist(page, second, ['trk-102']);
		await page.reload();
		await page.goto('/library/playlists');
		await page.locator('.playlist-card', { hasText: first }).click();
		await page.waitForURL(/\/playlist\/pl-/);
		await expect(page.getByRole('heading', { level: 1, name: first })).toBeVisible();
		const secondRow = sidebarRow(page, second);
		const secondHref = await secondRow.locator('.row-link').getAttribute('href');
		expect(secondHref).toMatch(/^\/playlist\/pl-/);
		const secondId = secondHref?.split('/').pop();
		await page.route(
			(url) => url.pathname === `/api/v1/playlists/${secondId}`,
			async (route) => {
				await new Promise((resolve) => setTimeout(resolve, 1200));
				await route.fulfill({
					status: 500,
					contentType: 'application/json',
					body: JSON.stringify({
						error: {
							code: 'server_unreachable',
							message: 'Preview failure.',
							retryable: false
						}
					})
				});
			}
		);
		await secondRow.locator('.row-link').click();
		await expect(page.getByText('Something went wrong')).toBeVisible();
		await expect(page.getByText('Preview failure.')).toBeVisible();
		await expect(page.getByRole('heading', { level: 1, name: first })).toHaveCount(0);
	});

	test('reloads the sidebar list when the connection returns', async ({ page, context }) => {
		let release = false;
		await page.route('**/api/v1/playlists?*', async (route) => {
			if (!release || route.request().method() !== 'GET') {
				await route.continue();
				return;
			}
			await route.fulfill({
				status: 200,
				contentType: 'application/json',
				body: JSON.stringify({
					items: [
						{
							id: 'pl-aaaaaaaaaaaa',
							name: 'Reconnected Mix',
							trackCount: 2,
							owner: 'editable',
							canEdit: true,
							canDelete: true,
							isPublic: null,
							artUrls: [],
							updatedAt: new Date().toISOString()
						}
					],
					offset: 0,
					limit: 60,
					total: 1,
					hasMore: false,
					syncedAt: new Date().toISOString()
				})
			});
		});
		await context.setOffline(true);
		await expect(page.locator('.offline-line')).toBeVisible();
		release = true;
		await context.setOffline(false);
		await expect(sidebarRow(page, 'Reconnected Mix')).toBeVisible();
	});

	test('a forced list refresh does not join a pre-mutation read', async ({ page, context }) => {
		const name = unique('Race Refresh');
		await createPlaylist(page, name, ['trk-101']);
		await page.reload();
		await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
		const row = sidebarRow(page, name);
		await expect(row).toBeVisible();
		const href = await row.locator('.row-link').getAttribute('href');
		const id = href?.split('/').pop();
		expect(id).toMatch(/^pl-[0-9a-f]{12}$/);

		let listReads = 0;
		let releaseStale: (() => void) | undefined;
		const staleGate = new Promise<void>((resolve) => {
			releaseStale = resolve;
		});
		let firstReadStarted: (() => void) | undefined;
		const firstRead = new Promise<void>((resolve) => {
			firstReadStarted = resolve;
		});
		const staleSummary = {
			id,
			name,
			trackCount: 1,
			owner: 'editable',
			canEdit: true,
			canDelete: true,
			isPublic: false,
			artUrls: [],
			updatedAt: new Date().toISOString()
		};
		await page.route('**/api/v1/playlists?*', async (route) => {
			if (route.request().method() !== 'GET') {
				await route.continue();
				return;
			}
			listReads += 1;
			if (listReads === 1) {
				firstReadStarted?.();
				await staleGate;
				await route.fulfill({
					status: 200,
					contentType: 'application/json',
					body: JSON.stringify({
						items: [staleSummary],
						offset: 0,
						limit: 60,
						total: 1,
						hasMore: false,
						syncedAt: new Date().toISOString()
					})
				});
				return;
			}
			await route.fulfill({
				status: 200,
				contentType: 'application/json',
				body: JSON.stringify({
					items: [],
					offset: 0,
					limit: 60,
					total: 0,
					hasMore: false,
					syncedAt: new Date().toISOString()
				})
			});
		});

		const other = await context.newPage();
		await other.goto('/');
		await other.evaluate(async () => {
			const state = (await (await fetch('/api/v1/auth/state')).json()) as {
				accountKey?: string;
			};
			new BroadcastChannel('music-account').postMessage({
				type: 'playlists',
				accountKey: state.accountKey
			});
		});
		await other.close();
		await firstRead;
		await expect.poll(() => listReads).toBe(1);

		await sidebarRow(page, name).locator('.actions button').click();
		await page.getByRole('menuitem', { name: 'Delete playlist…' }).click();
		await page.getByRole('dialog').getByRole('button', { name: 'Delete playlist' }).click();
		await expect(page.getByRole('dialog')).toBeHidden();
		await expect.poll(() => listReads).toBeGreaterThanOrEqual(2);

		releaseStale?.();
		await page.waitForTimeout(500);
		await expect(sidebarRow(page, name)).toHaveCount(0);
		await expect(page.locator('.toast')).toContainText('Playlist deleted.');
	});

	test('does not open an edit dialog when the detail read fails', async ({ page }) => {
		const name = unique('Failed Detail');
		await createPlaylist(page, name, ['trk-101']);
		await page.reload();
		await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
		await page.route(
			(url) => /^\/api\/v1\/playlists\/pl-[0-9a-f]{12}$/.test(url.pathname),
			async (route) => {
				if (route.request().method() !== 'GET') {
					await route.continue();
					return;
				}
				await route.fulfill({
					status: 500,
					contentType: 'application/json',
					body: JSON.stringify({
						error: { code: 'server_unreachable', message: 'Detail failed.' }
					})
				});
			}
		);
		await sidebarRow(page, name).locator('.actions button').click();
		await page.getByRole('menuitem', { name: 'Edit playlist…' }).click();
		await expect(page.getByRole('dialog')).toHaveCount(0);
		await expect(page.locator('.toast')).toContainText('Detail failed.');
	});

	test('does not reopen a playlist dialog after the account changes', async ({ page }) => {
		const name = unique('Account Guard');
		await createPlaylist(page, name, ['trk-101']);
		await page.reload();
		await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
		let releaseDetail: (() => void) | undefined;
		const detailGate = new Promise<void>((resolve) => {
			releaseDetail = resolve;
		});
		await page.route(
			(url) => /^\/api\/v1\/playlists\/pl-[0-9a-f]{12}$/.test(url.pathname),
			async (route) => {
				if (route.request().method() !== 'GET') {
					await route.continue();
					return;
				}
				await detailGate;
				await route.continue();
			}
		);
		await sidebarRow(page, name).locator('.actions button').click();
		await page.getByRole('menuitem', { name: 'Edit playlist…' }).click();
		await expect.poll(() => Boolean(releaseDetail)).toBe(true);
		await page.evaluate(async () => {
			const state = (await (await fetch('/api/v1/auth/state')).json()) as {
				csrfToken?: string;
				accountKey?: string;
			};
			await fetch('/api/v1/auth/logout', {
				method: 'POST',
				headers: { 'X-CSRF-Token': state.csrfToken ?? '' }
			});
			new BroadcastChannel('music-account').postMessage({
				type: 'logout',
				accountKey: state.accountKey ?? null
			});
		});
		await page.waitForURL('/setup');
		await page.getByLabel('Username').fill(e2eSecondUsername);
		await page.getByLabel('Password').fill(e2eSecondPassword);
		await page.getByRole('button', { name: 'Sign in' }).click();
		await page.waitForURL('/');
		await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
		releaseDetail?.();
		await page.waitForTimeout(400);
		await expect(page.getByRole('dialog')).toHaveCount(0);
		await expect(page.getByText(name)).toHaveCount(0);
	});

	test('asks for sign-in when a playlist mutation is revoked', async ({ page }) => {
		const name = unique('Revoked');
		await createPlaylist(page, name, ['trk-101']);
		await page.reload();
		await page.goto('/library/playlists');
		await page.locator('.playlist-card', { hasText: name }).click();
		await page.waitForURL(/\/playlist\/pl-/);
		await page.route(
			(url) => /^\/api\/v1\/playlists\/pl-[0-9a-f]{12}$/.test(url.pathname),
			async (route) => {
				if (route.request().method() !== 'PUT') {
					await route.continue();
					return;
				}
				await route.fulfill({
					status: 401,
					contentType: 'application/json',
					body: JSON.stringify({
						error: { code: 'session_revoked', message: 'Sign in again.' }
					})
				});
			}
		);
		await page.locator('#main-content').getByRole('button', { name: `More options for ${name}` }).click();
		await page.getByRole('menuitem', { name: 'Edit playlist…' }).click();
		const dialog = page.getByRole('dialog');
		await dialog.getByLabel('Name').fill(`${name} Again`);
		await dialog.getByRole('button', { name: 'Save', exact: true }).click();
		await page.waitForURL('/setup');
		await expect(page.getByRole('button', { name: 'Sign in' })).toBeVisible();
		await expect(page.getByRole('dialog')).toHaveCount(0);
	});

	test('hints that a loaded playlist already contains the song without another read', async ({ page }) => {
		const hint = unique('Hint Mix');
		const other = unique('Other Mix');
		await createPlaylist(page, hint, ['trk-101']);
		await createPlaylist(page, other, ['trk-102']);
		await page.reload();
		await page.goto('/library/playlists');
		await page.locator('.playlist-card', { hasText: hint }).click();
		await page.waitForURL(/\/playlist\/pl-/);
		await expect(page.getByRole('heading', { level: 1, name: hint })).toBeVisible();
		await page.locator('.playlist-row').first().locator('summary').click();
		await page.getByRole('menuitem', { name: 'Go to album' }).click();
		await page.waitForURL('/album/alb-1');
		await expect(page.getByRole('heading', { level: 1, name: 'Glass Meridian' })).toBeVisible();
		let detailReads = 0;
		page.on('request', (request) => {
			const url = new URL(request.url());
			if (
				request.method() === 'GET' &&
				/^\/api\/v1\/playlists\/pl-[0-9a-f]{12}$/.test(url.pathname)
			) {
				detailReads += 1;
			}
		});
		await page.locator('.track-row').first().locator('summary').click();
		await page.getByRole('menuitem', { name: 'Add to playlist…' }).click();
		const picker = page.getByRole('dialog');
		await expect(picker.getByRole('option', { name: new RegExp(hint) })).toContainText(
			'Already contains this song'
		);
		await expect(picker.getByRole('option', { name: new RegExp(other) })).not.toContainText(
			'Already contains this song'
		);
		expect(detailReads).toBe(0);
	});

	test('keeps the artist link outside the play button and keyboard focusable', async ({ page }) => {
		const name = unique('Row Links');
		await createPlaylist(page, name, ['trk-101']);
		await page.reload();
		await page.goto('/library/playlists');
		await page.locator('.playlist-card', { hasText: name }).click();
		await page.waitForURL(/\/playlist\/pl-/);
		await expect(page.locator('.playlist-row button a')).toHaveCount(0);
		const artist = page.locator('.playlist-row .meta a').first();
		await expect(artist).toHaveAttribute('href', '/artist/art-1');
		await artist.focus();
		await expect(artist).toBeFocused();
		// The copy layer ignores pointers, so a real click in the title area
		// reaches the row's play button underneath it.
		await page.locator('.playlist-row').first().click({ position: { x: 220, y: 16 } });
		await expect
			.poll(() => page.evaluate(() => !document.querySelector('audio')?.paused), {
				timeout: 10_000
			})
			.toBe(true);
		await artist.click();
		await page.waitForURL('/artist/art-1');
	});

	test('disables Download with a reason when the browser has no OPFS', async ({ page }) => {
		await page.addInitScript(() => {
			if (navigator.storage) {
				Object.defineProperty(navigator.storage, 'getDirectory', {
					value: undefined,
					configurable: true
				});
			}
		});
		await page.goto('/album/alb-1');
		await page.locator('.track-row').first().locator('summary').click();
		await expect(page.getByRole('menuitem', { name: 'Download', exact: true })).toBeDisabled();
		await expect(page.locator('.menu-hint')).toContainText(
			"Downloads aren't supported in this browser."
		);
	});

	test('honours a public playlist from another account as read-only', async ({ page, browser }) => {
		const name = unique('Public Mix');
		const origin = new URL(page.url()).origin;
		const other = await browser.newContext({ baseURL: origin });
		const otherPage = await other.newPage();
		try {
			await signIn(otherPage, e2eSecondUsername, e2eSecondPassword);
			await createPlaylist(otherPage, name, ['trk-104', 'trk-105'], true);
		} finally {
			await other.close();
		}
		await page.reload();
		await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
		const row = sidebarRow(page, name);
		await expect(row).toContainText('Shared · 2 songs');
		await expect(row.locator('.actions')).toHaveCount(0);
		await row.locator('.row-link').click();
		await page.waitForURL(/\/playlist\/pl-/);
		await expect(page.getByRole('heading', { level: 1, name })).toBeVisible();
		await expect(page.locator('#main-content .playlist-head .meta')).toContainText('Shared');
		await expect(page.locator('#main-content .playlist-head .meta')).not.toContainText('Editable');
		await expect(page.locator('#main-content').getByRole('button', { name: /More options for/ })).toHaveCount(0);
		await page.locator('.playlist-row').first().locator('summary').click();
		await expect(page.getByRole('menuitem', { name: 'Play', exact: true })).toBeVisible();
		await expect(page.getByRole('menuitem', { name: 'Add to queue' })).toBeVisible();
		await expect(page.getByRole('menuitem', { name: 'Add to playlist…' })).toBeVisible();
		await expect(page.getByRole('menuitem', { name: 'Move down' })).toHaveCount(0);
		await expect(page.getByRole('menuitem', { name: 'Remove from playlist' })).toHaveCount(0);
		await page.keyboard.press('Escape');
	});

	test('explains that a shared playlist with songs hidden from the viewer cannot reorder', async ({
		page,
		browser
	}) => {
		const name = unique('Shared Hidden');
		await createPlaylist(page, name, ['trk-101', 'trk-117'], true);
		const origin = new URL(page.url()).origin;
		const other = await browser.newContext({ baseURL: origin });
		const otherPage = await other.newPage();
		try {
			await signIn(otherPage, e2eSecondUsername, e2eSecondPassword);
			const row = sidebarRow(otherPage, name);
			await expect(row).toBeVisible();
			await row.locator('.row-link').click();
			await otherPage.waitForURL(/\/playlist\/pl-/);
			await expect(otherPage.getByRole('heading', { level: 1, name })).toBeVisible();
			await expect(otherPage.locator('[data-reorder-note]')).toHaveText(
				'Some songs in this playlist are hidden from you, so reordering is off.'
			);
			await expect(
				otherPage.locator('#main-content').getByRole('button', { name: /More options for/ })
			).toHaveCount(0);
			await otherPage.locator('.playlist-row').first().locator('summary').click();
			await expect(otherPage.getByRole('menuitem', { name: 'Move down' })).toHaveCount(0);
			await expect(otherPage.getByRole('menuitem', { name: 'Remove from playlist' })).toHaveCount(0);
		} finally {
			await other.close();
		}
	});

	test('keeps cached lists and details read-only while offline', async ({ page, context }) => {
		const name = unique('Cached');
		await createPlaylist(page, name, ['trk-101']);
		await page.reload();
		await page.goto('/library/playlists');
		await page.locator('.playlist-card', { hasText: name }).click();
		await page.waitForURL(/\/playlist\/pl-/);
		await expect(page.getByRole('heading', { level: 1, name })).toBeVisible();
		await page.goto('/library/playlists');
		await expect(page.locator('.playlist-card', { hasText: name })).toBeVisible();

		await context.setOffline(true);
		const offlineLine = page.locator('.offline-line');
		await expect(offlineLine).toBeVisible();
		const create = page.locator('.sidebar-scroll .new-playlist');
		await expect(create).toBeDisabled();
		await expect(create).toHaveAttribute('title', 'Connect to create');
		await expect(sidebarRow(page, name).locator('.actions button')).toBeDisabled();

		await expect(page.locator('#main-content').getByRole('button', { name: 'New playlist' })).toBeDisabled();
		await expect(page.locator('.playlist-card', { hasText: name })).toBeVisible();

		await context.setOffline(false);
		await expect(offlineLine).toHaveCount(0);
		await page.locator('.playlist-card', { hasText: name }).click();
		await page.waitForURL(/\/playlist\/pl-/);
		await expect(page.getByRole('heading', { level: 1, name })).toBeVisible();
		await context.setOffline(true);
		await expect(offlineLine).toBeVisible();
		await expect(page.getByRole('heading', { level: 1, name })).toBeVisible();
		await expect(page.locator('#main-content').getByRole('button', { name: /More options for/ })).toHaveCount(0);
		await openRowMenu(page, 'Glass Meridian');
		await expect(page.getByRole('menuitem', { name: 'Remove from playlist' })).toHaveCount(0);
		await page.keyboard.press('Escape');
		await context.setOffline(false);
	});

	test('deletes with confirmation and returns to the library', async ({ page }) => {
		const name = unique('Delete Me');
		await createPlaylist(page, name, ['trk-106']);
		await page.reload();
		await page.goto('/library/playlists');
		await page.locator('.playlist-card', { hasText: name }).click();
		await page.waitForURL(/\/playlist\/pl-/);
		const more = page.locator('#main-content').getByRole('button', { name: `More options for ${name}` });
		await more.click();
		await page.getByRole('menuitem', { name: 'Delete playlist…' }).click();
		const dialog = page.getByRole('dialog');
		await expect(dialog.getByRole('heading', { name: `Delete ${name}?` })).toBeVisible();
		await expect(dialog.getByText(/The songs stay in your library/)).toBeVisible();
		await dialog.getByRole('button', { name: 'Cancel' }).click();
		await expect(dialog).toBeHidden();
		await expect(more).toBeFocused();

		await more.click();
		await page.getByRole('menuitem', { name: 'Delete playlist…' }).click();
		await page.getByRole('dialog').getByRole('button', { name: 'Delete playlist' }).click();
		await page.waitForURL('/library/playlists');
		await expect(page.locator('.toast')).toContainText('Playlist deleted.');
		await expect(page.locator('.playlist-card', { hasText: name })).toHaveCount(0);
		await expect(sidebarRow(page, name)).toHaveCount(0);
	});

	test('loads the remaining songs past the first 100', async ({ page }) => {
		const name = unique('Long List');
		const ids = Array.from({ length: 110 }, (_, index) => `trk-${101 + (index % 24)}`);
		await createPlaylist(page, name, ids);
		await page.reload();
		await page.goto('/library/playlists');
		await page.locator('.playlist-card', { hasText: name }).click();
		await page.waitForURL(/\/playlist\/pl-/);
		await expect(page.getByRole('heading', { level: 1, name })).toBeVisible();
		await expect(page.locator('.playlist-row')).toHaveCount(100);
		const more = page.getByRole('button', { name: /Load more songs/ });
		await expect(more).toContainText('10');
		await more.click();
		await expect(page.locator('.playlist-row')).toHaveCount(110);
		await expect(more).toHaveCount(0);
	});

	test('the row menu fits the viewport, scrolls inside, and sits in the popover layer above the player', async ({
		page
	}) => {
		await page.setViewportSize({ width: 1024, height: 600 });
		const name = unique('Menu Fit');
		await createPlaylist(page, name, ['trk-101', 'trk-102', 'trk-103', 'trk-104', 'trk-105', 'trk-106']);
		await page.reload();
		await page.goto('/library/playlists');
		await page.locator('.playlist-card', { hasText: name }).click();
		await page.waitForURL(/\/playlist\/pl-/);
		await expect(page.locator('.playlist-row')).toHaveCount(6);

		await openRowMenu(page, 'Paper Orbit');
		const menu = page.getByRole('menu', { name: /Actions for Paper Orbit/ });
		await expect(menu).toBeVisible();
		const shell = page.locator('.popover-surface');
		// Portaled to <body> in the popover layer, so no nav or player stacking
		// context can trap it under the playback alert, party chip or toast.
		expect(await shell.evaluate((element) => element.parentElement === document.body)).toBe(true);
		expect(await shell.evaluate((element) => getComputedStyle(element).zIndex)).toBe('50');

		const box = await shell.boundingBox();
		const player = await page.locator('.player').boundingBox();
		expect(box!.y).toBeGreaterThanOrEqual(0);
		expect(box!.y + box!.height).toBeLessThanOrEqual(player!.y + 0.5);

		// Too tall for 600px: it scrolls inside, marks the continuing edge with
		// a fade, and the last item can be reached in full (no mid-text clip).
		expect(await menu.evaluate((element) => element.scrollHeight > element.clientHeight)).toBe(true);
		await expect(menu).toHaveAttribute('data-fade', /end/);
		const last = menu.getByRole('menuitem').last();
		await last.scrollIntoViewIfNeeded();
		await expect(menu).not.toHaveAttribute('data-fade', /end/);
		const lastBox = await last.boundingBox();
		const shellBox = await shell.boundingBox();
		expect(lastBox!.height).toBeGreaterThanOrEqual(44);
		expect(lastBox!.y + lastBox!.height).toBeLessThanOrEqual(shellBox!.y + shellBox!.height);
		for (const item of await menu.getByRole('menuitem').all()) {
			expect((await item.boundingBox())!.height).toBeGreaterThanOrEqual(44);
		}
		await page.keyboard.press('Escape');
		await expect(menu).toHaveCount(0);
	});

	test('fits 1024x600 with one visible sidebar row and a stable footer', async ({ page }) => {
		await page.setViewportSize({ width: 1024, height: 600 });
		const name = unique('Squeeze');
		await createPlaylist(page, name);
		await createPlaylist(page, `${name} Two`);
		await createPlaylist(page, `${name} Three`);
		await page.addInitScript(() => localStorage.setItem('music.sidebar.collapsed', '0'));
		await page.reload();
		await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
		const nav = page.locator('nav.app-nav');
		const scroller = page.locator('.sidebar-scroll');
		const footer = page.locator('.sidebar-foot');
		const player = page.locator('.player');
		const navBox = await nav.boundingBox();
		const playerBox = await player.boundingBox();
		const footerBox = await footer.boundingBox();
		expect(Math.round(navBox!.width)).toBe(232);
		expect(Math.round(navBox!.y + navBox!.height)).toBe(Math.round(playerBox!.y));
		expect(Math.round(footerBox!.y + footerBox!.height)).toBe(Math.round(navBox!.y + navBox!.height));
		expect(
			await scroller.evaluate((element) => element.scrollHeight - element.clientHeight)
		).toBeGreaterThan(0);
		await expectNoHorizontalOverflow(page);
	});
});

test.describe('mobile playlists', () => {
	test.use({ viewport: { width: 390, height: 844 } });

	test.beforeEach(async ({ page }) => {
		fixtureOnly();
		await signIn(page);
	});

	test('shows playlists through Library and stays usable at 320px with 200% text', async ({ page }) => {
		const name = unique('Mobile Mix');
		await createPlaylist(page, name, ['trk-101', 'trk-102', 'trk-103']);
		await createPlaylist(page, unique('Mobile Two'), ['trk-104']);
		await page.reload();
		await page.getByRole('link', { name: 'Library', exact: true }).click();
		await page.locator('.library-nav').getByRole('link', { name: 'Playlists', exact: true }).click();
		await page.waitForURL('/library/playlists');
		await expect(page.getByRole('heading', { level: 1, name: 'Playlists' })).toBeVisible();
		await expect(page.locator('nav.app-nav .sidebar-scroll')).toBeHidden();
		await expect(page.locator('.liked-card')).toBeVisible();
		const card = page.locator('.playlist-card', { hasText: name });
		await expect(card).toBeVisible();
		const cardBox = await card.boundingBox();
		expect(cardBox!.width).toBeGreaterThanOrEqual(140);
		await card.click();
		await page.waitForURL(/\/playlist\/pl-/);
		await expect(page.getByRole('heading', { level: 1, name })).toBeVisible();
		await expect(page.getByRole('button', { name: 'Play', exact: true })).toBeVisible();
		await expect(page.getByRole('button', { name: 'Add to queue' })).toBeVisible();
		await expect(page.locator('#main-content').getByRole('button', { name: `More options for ${name}` })).toBeVisible();
		await expectNoHorizontalOverflow(page);

		await page.getByRole('link', { name: 'Library', exact: true }).click();
		await page.waitForURL('/library/albums');
		await page.locator('.library-nav').getByRole('link', { name: 'Playlists', exact: true }).click();
		await page.waitForURL('/library/playlists');
		await page.setViewportSize({ width: 340, height: 844 });
		const firstCards = page.locator('.playlist-card');
		const firstBox = await firstCards.nth(0).boundingBox();
		const secondBox = await firstCards.nth(1).boundingBox();
		expect(firstBox).not.toBeNull();
		expect(secondBox).not.toBeNull();
		expect(Math.abs(firstBox!.y - secondBox!.y)).toBeLessThanOrEqual(1);

		await page.setViewportSize({ width: 320, height: 568 });
		await page.addStyleTag({ content: 'html { font-size: 200%; }' });
		await page.evaluate(() => window.dispatchEvent(new Event('resize')));
		await page.waitForTimeout(150);
		await expectNoHorizontalOverflow(page);
		await page.locator('.playlist-card', { hasText: name }).click();
		await page.waitForURL(/\/playlist\/pl-/);
		await expect(page.getByRole('heading', { level: 1, name })).toBeVisible();
		await expectNoHorizontalOverflow(page);
		const play = page.getByRole('button', { name: 'Play', exact: true });
		const playBox = await play.boundingBox();
		expect(playBox!.height).toBeGreaterThanOrEqual(44);
		expect(playBox!.x + playBox!.width).toBeLessThanOrEqual(320);
		await page.locator('#main-content').getByRole('button', { name: `More options for ${name}` }).click();
		await page.getByRole('menuitem', { name: 'Edit playlist…' }).click();
		const dialog = page.getByRole('dialog');
		await page.waitForTimeout(220);
		const box = await dialog.boundingBox();
		expect(box).not.toBeNull();
		expect(Math.round(box!.x)).toBe(0);
		expect(Math.round(box!.width)).toBe(320);
		expect(Math.round(box!.y + box!.height)).toBe(568);
		await expectNoHorizontalOverflow(page);
		await dialog.getByRole('button', { name: 'Cancel' }).click();
	});
});

test.describe('touch playlists', () => {
	test.use({
		viewport: { width: 390, height: 844 },
		hasTouch: true,
		isMobile: true,
		deviceScaleFactor: 2
	});

	test('opens the sheet and picker with 44px targets and no sticky hover', async ({ page }) => {
		fixtureOnly();
		await signIn(page);
		const name = unique('Touch Mix');
		await createPlaylist(page, name);
		await page.reload();
		await page.goto('/album/alb-1');
		const row = page.locator('.track-row').first();
		await row.locator('summary').tap();
		const sheet = page.getByRole('dialog');
		const add = sheet.getByRole('menuitem', { name: 'Add to playlist…' });
		await expect(add).toBeVisible();
		const addBox = await add.boundingBox();
		expect(addBox!.height).toBeGreaterThanOrEqual(44);
		await add.tap();
		const picker = page.getByRole('dialog');
		await expect(picker.getByRole('heading', { name: 'Add to playlist' })).toBeVisible();
		const search = picker.getByRole('combobox', { name: 'Search playlists' });
		await expect(search).not.toBeFocused();
		expect(
			await search.evaluate((element) => parseFloat(getComputedStyle(element).fontSize))
		).toBeGreaterThanOrEqual(16);
		const option = picker.getByRole('option', { name: new RegExp(name) });
		const optionBox = await option.boundingBox();
		expect(optionBox!.height).toBeGreaterThanOrEqual(44);
		await option.tap();
		await expect(page.locator('.toast')).toContainText(`Added to ${name}`);
		expect(
			await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)
		).toBeLessThanOrEqual(0);
	});
});
