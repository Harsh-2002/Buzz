import { expect, test, type Page } from '@playwright/test';
import {
	e2ePassword,
	e2eSecondPassword,
	e2eSecondUsername,
	e2eUsername
} from './e2e-env.ts';

const ALBUM = 'alb-1';
const TITLE = 'Glass Meridian';

async function signIn(page: Page, username = e2eUsername, password = e2ePassword): Promise<void> {
	await page.goto('/setup');
	await page.getByLabel('Username').fill(username);
	await page.getByLabel('Password').fill(password);
	await page.getByRole('button', { name: 'Sign in' }).click();
	await page.waitForURL('/');
	await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
}

async function playAlbum(page: Page): Promise<void> {
	await page.goto(`/album/${ALBUM}`);
	await page.getByRole('group', { name: 'Album actions' }).getByRole('button', { name: 'Play', exact: true }).click();
	await expect(page.locator('.player .title')).toHaveText(TITLE);
	await expect
		.poll(() => page.evaluate(() => !document.querySelector('audio')?.paused), { timeout: 10_000 })
		.toBe(true);
}

async function openNowPlaying(page: Page): Promise<void> {
	await page.locator('.player .meta').click();
	await page.waitForURL('**/now-playing');
	await expect(page.getByRole('heading', { level: 1, name: TITLE })).toBeVisible();
}

async function settle(page: Page): Promise<void> {
	await page.evaluate(
		() =>
			new Promise<void>((resolve) => {
				requestAnimationFrame(() => requestAnimationFrame(() => resolve()));
			})
	);
}

function box(rect: { x: number; y: number; width: number; height: number } | null) {
	expect(rect).not.toBeNull();
	return rect!;
}

async function audioState(page: Page) {
	return page.evaluate(() => {
		const audio = document.querySelector('audio') as HTMLAudioElement;
		return {
			src: audio.currentSrc,
			time: audio.currentTime,
			paused: audio.paused
		};
	});
}

async function csrf(page: Page): Promise<string> {
	return page.evaluate(async () => {
		const state = (await (await fetch('/api/v1/auth/state')).json()) as { csrfToken: string };
		return state.csrfToken;
	});
}

async function leaseToPartyRoom(page: Page): Promise<{ roomId: string; invite: string }> {
	const origin = new URL(page.url()).origin;
	const headers = { Origin: origin, 'X-CSRF-Token': await csrf(page) };
	const created = await page.request.post('/api/v1/party/rooms', { headers });
	expect(created.status()).toBe(201);
	const seed = (await created.json()) as {
		room: { id: string; revision: number };
		invite: string;
	};
	const roomId = seed.room.id;
	const added = await page.request.post(`/api/v1/party/rooms/${roomId}/queue`, {
		headers,
		data: { trackId: 'trk-101', revision: seed.room.revision }
	});
	expect(added.ok()).toBe(true);
	const snapshot = (await added.json()) as {
		revision: number;
		entries: Array<{ id: string }>;
	};
	const written = await page.request.put(`/api/v1/party/rooms/${roomId}/playback`, {
		headers,
		data: {
			entryId: snapshot.entries[0].id,
			playing: true,
			positionMs: 0,
			revision: snapshot.revision
		}
	});
	expect(written.ok()).toBe(true);
	return { roomId, invite: seed.invite };
}

test('desktop geometry holds at 1440, 1280, 1024 and the 1024×600 squeeze', async ({ page }) => {
	test.setTimeout(90_000);
	await page.setViewportSize({ width: 1440, height: 900 });
	await signIn(page);
	await playAlbum(page);
	await openNowPlaying(page);

	const cases = [
		{ width: 1440, height: 900, panel: 400, art: 520, pad: 32 },
		{ width: 1280, height: 800, panel: 384, art: 448, pad: 32 },
		{ width: 1024, height: 768, panel: 360, art: 360, pad: 24 },
		{ width: 1024, height: 600, panel: 360, art: 208, pad: 24 }
	];

	for (const item of cases) {
		await page.setViewportSize({ width: item.width, height: item.height });
		await settle(page);
		const label = `${item.width}×${item.height}`;
		expect(
			await page.evaluate(
				() => document.documentElement.scrollHeight - document.documentElement.clientHeight
			),
			`${label} vertical scroll`
		).toBeLessThanOrEqual(0);
		expect(
			await page.evaluate(
				() => document.documentElement.scrollWidth - document.documentElement.clientWidth
			),
			`${label} horizontal scroll`
		).toBeLessThanOrEqual(0);

		const top = box(await page.locator('.now > .top').boundingBox());
		const panel = box(await page.locator('.np-panel').boundingBox());
		const art = box(await page.locator('.now .art').boundingBox());
		const player = box(await page.locator('.player').boundingBox());
		const meta = box(await page.locator('.stage-meta').boundingBox());
		const current = box(await page.locator('.current-block').boundingBox());
		const row = box(await page.locator('.np-panel .queue-list li').first().boundingBox());

		expect(Math.round(top.height), `${label} top bar`).toBe(44);
		// 24 px from the window's top edge, level with the sidebar header.
		expect(Math.round(top.y), `${label} top bar offset`).toBe(24);
		expect(Math.round(panel.width), `${label} panel width`).toBe(item.panel);
		expect(Math.round(panel.x + panel.width), `${label} panel right`).toBe(
			item.width - item.pad
		);
		expect(Math.round(art.width), `${label} art width`).toBe(item.art);
		expect(Math.abs(art.width - art.height), `${label} art square`).toBeLessThan(1.5);
		expect(Math.round(player.y), `${label} player top`).toBe(item.height - 96);
		expect(Math.round(panel.y + panel.height), `${label} panel meets player`).toBe(
			Math.round(player.y)
		);
		expect(meta.y + meta.height, `${label} meta above player`).toBeLessThanOrEqual(player.y + 0.5);
		expect(Math.round(current.height), `${label} current block`).toBe(64);
		// Panel rows share the TrackRow geometry (--row), not a compact row.
		expect(Math.round(row.height), `${label} queue row`).toBe(64);

		// No boxed chrome: no panel edge, no tab rule, no footer divider.
		const chrome = await page.evaluate(() => {
			const width = (selector: string, property: string) => {
				const element = document.querySelector(selector);
				return element ? getComputedStyle(element).getPropertyValue(property) : null;
			};
			return {
				panelLeft: width('.np-panel', 'border-left-width'),
				tabsBottom: width('.np-tabs', 'border-bottom-width'),
				footTop: width('.queue-foot', 'border-top-width'),
				tabAfterContent: getComputedStyle(
					document.querySelector('.np-tab.active') as HTMLElement,
					'::after'
				).content
			};
		});
		expect(chrome, `${label} panel chrome`).toEqual({
			panelLeft: '0px',
			tabsBottom: '0px',
			footTop: '0px',
			tabAfterContent: 'none'
		});

		await expect(page.locator('.np-tab')).toHaveCount(2);
		await expect(page.getByRole('tab')).toHaveText(['Up next', 'Related']);
		await expect(page.getByRole('tab', { name: 'Lyrics' })).toHaveCount(0);
		await expect(page.locator('.np-panel')).toBeVisible();
		await expect(page.locator('.surface > .panel')).toBeHidden();
		// One "Playing from": the panel header on desktop, never the top bar too.
		await expect(page.locator('.now .top .crumb')).toBeHidden();
		await expect(page.locator('.np-context')).toContainText('Playing from');
		await expect(page.locator('.np-context .context-title')).toHaveText(TITLE);
		await expect(page.locator('.now').getByText('Playing from', { exact: true }).locator('visible=true')).toHaveCount(1);

		await expect(page.locator('.now .art button')).toHaveCount(0);
		await expect(page.locator('.player .play')).toBeVisible();
		await expect(page.locator('.stage-heading .heart')).toBeVisible();

		// The heart shares the title's row at the cover's right edge; it must not
		// leak the TrackRow grid-area and wrap beneath the title.
		const stageHeading = box(await page.locator('.stage-heading').boundingBox());
		const stageTitle = box(await page.locator('.stage-title').boundingBox());
		const stageHeart = box(await page.locator('.stage-heading .heart').boundingBox());
		expect(Math.round(stageHeading.height), `${label} stage heading row`).toBe(44);
		expect(Math.abs(stageHeart.y - stageHeading.y), `${label} heart top`).toBeLessThanOrEqual(0.5);
		expect(
			Math.abs(
				stageHeart.y + stageHeart.height / 2 - (stageTitle.y + stageTitle.height / 2)
			),
			`${label} heart centred with title`
		).toBeLessThanOrEqual(1);
		expect(
			Math.abs(stageHeart.x + stageHeart.width - (art.x + art.width)),
			`${label} heart aligned to cover edge`
		).toBeLessThanOrEqual(1);

		const hit = await page.locator('.now .art').evaluate((element) => {
			const rect = element.getBoundingClientRect();
			return {
				top: rect.top,
				bottom: rect.bottom,
				left: rect.left,
				right: rect.right
			};
		});
		expect(hit.top).toBeGreaterThanOrEqual(top.y + top.height);
		expect(hit.bottom).toBeLessThanOrEqual(player.y + 0.5);
		expect(hit.right).toBeLessThanOrEqual(panel.x + 0.5);
	}
});

test('tabs use roving focus, manual activation, persist per device and expose two panels only', async ({
	page
}) => {
	await page.setViewportSize({ width: 1440, height: 900 });
	await signIn(page);
	await playAlbum(page);
	await openNowPlaying(page);

	const upNext = page.getByRole('tab', { name: 'Up next' });
	const related = page.getByRole('tab', { name: 'Related' });
	await expect(upNext).toHaveAttribute('aria-selected', 'true');
	await expect(upNext).toHaveAttribute('aria-controls', 'np-panel-upnext');
	await expect(related).toHaveAttribute('aria-controls', 'np-panel-related');
	await expect(page.locator('#np-panel-upnext')).toHaveAttribute('aria-labelledby', 'np-tab-upnext');
	await expect(page.locator('#np-panel-related')).toHaveAttribute('aria-labelledby', 'np-tab-related');
	await expect(page.locator('.np-panel').getByText(/lyrics/i)).toHaveCount(0);

	await upNext.focus();
	await page.keyboard.press('ArrowRight');
	await expect(related).toBeFocused();
	await expect(upNext).toHaveAttribute('aria-selected', 'true');
	await page.keyboard.press('Enter');
	await expect(related).toHaveAttribute('aria-selected', 'true');
	await expect(page.locator('#np-panel-related')).toBeVisible();
	await expect(page.locator('#np-panel-upnext')).toBeHidden();

	await page.keyboard.press('Home');
	await expect(upNext).toBeFocused();
	await page.keyboard.press('Space');
	await expect(upNext).toHaveAttribute('aria-selected', 'true');
	await page.keyboard.press('End');
	await expect(related).toBeFocused();
	await page.keyboard.press('Enter');
	await expect(related).toHaveAttribute('aria-selected', 'true');
	await page.waitForTimeout(300);

	await page.getByRole('button', { name: 'Show Up next', exact: true }).click();
	await expect(upNext).toHaveAttribute('aria-selected', 'true');
	await expect(upNext).toBeFocused();

	await related.click();
	await expect(related).toHaveAttribute('aria-selected', 'true');
	await page.reload();
	await expect(page.getByRole('heading', { level: 1, name: TITLE })).toBeVisible();
	await expect(page.getByRole('tab', { name: 'Related' })).toHaveAttribute(
		'aria-selected',
		'true'
	);
});

test('up next keeps a pinned current block, reorders with the menu and announces every move', async ({
	page
}) => {
	await page.setViewportSize({ width: 1440, height: 900 });
	await signIn(page);
	await playAlbum(page);
	await openNowPlaying(page);

	const live = page.locator('.now > p.sr-only[aria-live="polite"]');
	await expect(page.locator('.np-panel .queue-list > li:not(.queue-foot)')).toHaveCount(3);
	await expect(page.locator('.current-block')).toHaveAttribute('aria-current', 'true');
	await expect(page.locator('.current-block .current-title')).toHaveText(TITLE);
	await expect(page.locator('.current-block .bars i')).toHaveCount(3);
	await expect(page.locator('.current-block')).toContainText('Now playing');
	await expect(page.locator('.np-panel .summary')).toHaveText('3 songs · 10 min');

	const more = page.locator('.np-panel .row-more').first();
	await more.focus();
	await page.keyboard.press('Enter');
	const menu = page.getByRole('menu', { name: 'Queue options for Paper Orbit' });
	await expect(menu).toBeVisible();
	await expect(menu.getByRole('menuitem', { name: 'Play', exact: true })).toBeFocused();
	await page.keyboard.press('ArrowDown');
	await expect(menu.getByRole('menuitem', { name: 'Move down', exact: true })).toBeFocused();
	await page.keyboard.press('Enter');
	await expect(menu).toBeHidden();
	await expect(live).toHaveText('Moved Paper Orbit to position 3 of 4.');
	await expect(page.locator('.np-panel .row-more').nth(1)).toBeFocused();
	await expect(page.locator('.np-panel .queue-list .title').nth(0)).toHaveText('Low Tide Letters');

	const moved = page.locator('.np-panel .row-more').nth(1);
	await moved.click();
	const movedMenu = page.getByRole('menu', { name: 'Queue options for Paper Orbit' });
	await movedMenu.getByRole('menuitem', { name: 'Move to top', exact: true }).click();
	await expect(live).toHaveText('Moved Paper Orbit to position 2 of 4.');
	await expect(page.locator('.np-panel .queue-list .title').nth(0)).toHaveText('Paper Orbit');

	await page.locator('.np-panel .row-more').first().click();
	await page
		.getByRole('menu', { name: 'Queue options for Paper Orbit' })
		.getByRole('menuitem', { name: 'Remove from queue', exact: true })
		.click();
	await expect(live).toHaveText('Removed Paper Orbit from the queue.');
	await expect(page.locator('.np-panel .queue-list > li:not(.queue-foot)')).toHaveCount(2);
	await expect(page.locator('.np-panel .row-more').first()).toBeFocused();

	// Clearing asks first: Cancel backs out and keeps the queue; Clear confirms.
	await page.getByRole('button', { name: 'Clear queue', exact: true }).click();
	const confirm = page.getByRole('group', { name: 'Confirm clearing the queue' });
	await expect(confirm).toContainText('Clear 2 songs?');
	await expect(confirm.getByRole('button', { name: 'Cancel', exact: true })).toBeFocused();
	await page.keyboard.press('Escape');
	await expect(confirm).toHaveCount(0);
	await expect(page.getByRole('button', { name: 'Clear queue', exact: true })).toBeFocused();
	await expect(page.locator('.np-panel .queue-list > li:not(.queue-foot)')).toHaveCount(2);
	await page.getByRole('button', { name: 'Clear queue', exact: true }).click();
	await confirm.getByRole('button', { name: 'Clear', exact: true }).click();
	await expect(live).toHaveText('Cleared the queue.');
	await expect(page.locator('.np-panel .summary')).toHaveText('Nothing up next');
	await expect(page.locator('.np-panel .queue-list')).toHaveCount(0);
	await expect(page.locator('.np-panel .empty-copy')).toHaveText(
		'Autoplay will add similar tracks when this ends.'
	);
	await page.getByRole('button', { name: 'Turn off', exact: true }).click();
	await expect(page.locator('.np-panel .empty-copy')).toHaveText('Autoplay is off.');
	await expect(page.getByRole('button', { name: 'Turn on', exact: true })).toBeVisible();
});

test('the row menu stays above the player bar in the 1024×600 squeeze', async ({ page }) => {
	await page.setViewportSize({ width: 1024, height: 600 });
	await signIn(page);
	await playAlbum(page);
	await openNowPlaying(page);

	await page.locator('.np-panel .row-more').first().click();
	const menu = page.getByRole('menu', { name: /Queue options for/ });
	await expect(menu).toBeVisible();
	const menuBox = box(await menu.boundingBox());
	const playerBox = box(await page.locator('.player').boundingBox());
	expect(menuBox.y).toBeGreaterThanOrEqual(0);
	expect(menuBox.y + menuBox.height).toBeLessThanOrEqual(playerBox.y + 0.5);
	await expect(menu.getByRole('menuitem', { name: 'Play', exact: true })).toBeFocused();
	await page.keyboard.press('ArrowUp');
	await expect(menu.getByRole('menuitem', { name: 'Add to playlist…', exact: true })).toBeFocused();
	await page.keyboard.press('Escape');
	await expect(page.locator('.np-panel .row-more').first()).toBeFocused();
});

test('Save, Add to playlist and the player menu open the shared queue and playlist dialogs', async ({
	page
}) => {
	await page.setViewportSize({ width: 1440, height: 900 });
	await signIn(page);
	await playAlbum(page);
	await openNowPlaying(page);

	const save = page.getByRole('button', { name: 'Save queue as playlist' });
	await save.click();
	await expect(page.locator('#playlist-dialog-title')).toHaveText('Save queue');
	await expect(page.locator('dialog[open]')).toContainText('4 songs');
	await expect(page.locator('dialog[open] input').first()).toHaveValue(/^Glass Meridian · /);
	await page.keyboard.press('Escape');
	await expect(page.locator('dialog[open]')).toHaveCount(0);
	await expect(save).toBeFocused();

	const add = page.getByRole('button', { name: 'Add to playlist', exact: true });
	await add.click();
	await expect(page.locator('#playlist-picker-title')).toHaveText('Add to playlist');
	await expect(page.locator('dialog[open]')).toContainText(TITLE);
	await page.keyboard.press('Escape');
	await expect(page.locator('dialog[open]')).toHaveCount(0);
	await expect(add).toBeFocused();

	await page.getByLabel('More player options', { exact: true }).click();
	const menu = page.getByRole('menu', { name: 'Player options' });
	await expect(menu.getByRole('menuitem', { name: 'Add to playlist…', exact: true })).toBeVisible();
	await menu.getByRole('menuitem', { name: 'Add to playlist…', exact: true }).click();
	await expect(page.locator('#playlist-picker-title')).toHaveText('Add to playlist');
	await page.keyboard.press('Escape');

	await page.getByLabel('More player options', { exact: true }).click();
	await page
		.getByRole('menu', { name: 'Player options' })
		.getByRole('menuitem', { name: 'Save queue as playlist…', exact: true })
		.click();
	await expect(page.locator('#playlist-dialog-title')).toHaveText('Save queue');
	await expect(page.locator('dialog[open]')).toContainText('4 songs');
	await page.keyboard.press('Escape');
});

test('Related fetches tracks lazily, adds to the queue and Play all keeps the current stream', async ({
	page
}) => {
	await page.setViewportSize({ width: 1440, height: 900 });
	await signIn(page);
	await playAlbum(page);
	await openNowPlaying(page);

	const requests: URL[] = [];
	await page.route('**/api/v1/recommendations/similar?*', async (route) => {
		requests.push(new URL(route.request().url()));
		await new Promise((resolve) => setTimeout(resolve, 350));
		await route.continue();
	});

	await page.getByRole('tab', { name: 'Related' }).click();
	await expect(page.locator('.related .skeleton-row')).toHaveCount(5);
	await expect(page.locator('.related-list li')).toHaveCount(4);
	expect(requests.at(-1)?.searchParams.get('trackId')).toBe('trk-101');
	expect(requests.at(-1)?.searchParams.get('include')).toBe('tracks');
	expect(requests.at(-1)?.searchParams.get('limit')).toBe('8');
	expect(requests.at(-1)?.searchParams.get('exclude')).toContain('trk-101');
	await expect(page.locator('.related .count')).toHaveText('4 tracks');
	await expect(page.locator('.related-list')).toContainText('Shared genre:');

	await page.getByRole('button', { name: 'Add Salt Glass to queue' }).click();
	await page.getByRole('tab', { name: 'Up next' }).click();
	await expect(page.locator('.np-panel .queue-list > li:not(.queue-foot)')).toHaveCount(4);
	await expect(page.locator('.np-panel .queue-list')).toContainText('Salt Glass');

	await page.getByRole('tab', { name: 'Related' }).click();
	await page.waitForTimeout(400);
	const before = await audioState(page);
	await page.getByRole('button', { name: 'Play all', exact: true }).click();
	await expect
		.poll(async () => (await audioState(page)).time)
		.toBeGreaterThan(before.time + 0.15);
	const after = await audioState(page);
	expect(after.src).toBe(before.src);
	expect(after.paused).toBe(false);
	await expect(page.locator('.np-context .context-title')).toContainText('Similar to');
	await page.getByRole('tab', { name: 'Up next' }).click();
	await expect(page.locator('.np-panel .queue-list > li:not(.queue-foot)')).toHaveCount(4);

	await page.getByRole('tab', { name: 'Related' }).click();
	await page.waitForTimeout(300);
	await page.getByRole('button', { name: /^Play Cinder Path/ }).click();
	await expect(page.locator('.player .title')).toHaveText('Cinder Path');
	await expect(page.locator('.np-context .context-title')).toContainText('Similar to');
	await expect(page.locator('.related-list li').first()).toBeVisible();

	for (const width of [1024, 1280, 1440]) {
		await page.setViewportSize({ width, height: 900 });
		await settle(page);
		const panel = box(await page.locator('.np-panel').boundingBox());
		for (const control of ['.save', '.play-all', '.related-list .add']) {
			const bounds = box(await page.locator('.np-panel').locator(control).first().boundingBox());
			expect(bounds.x, `${control} left edge at ${width}px`).toBeGreaterThanOrEqual(panel.x);
			expect(bounds.x + bounds.width, `${control} right edge at ${width}px`)
				.toBeLessThanOrEqual(panel.x + panel.width);
		}
	}
});

test('Related shows the honest empty state', async ({ page }) => {
	await page.setViewportSize({ width: 1440, height: 900 });
	await signIn(page);
	await playAlbum(page);
	await openNowPlaying(page);

	await page.route('**/api/v1/recommendations/similar?*', (route) =>
		route.fulfill({
			status: 200,
			contentType: 'application/json',
			body: JSON.stringify({ items: [], generatedAt: '2026-12-09T10:00:00Z' })
		})
	);
	await page.getByRole('tab', { name: 'Related' }).click();
	await expect(page.locator('.related-state')).toContainText('No related tracks.');
	await expect(page.getByRole('button', { name: 'Play similar', exact: true })).toBeVisible();
});

test('Related retries after an error', async ({ page }) => {
	await page.setViewportSize({ width: 1440, height: 900 });
	await signIn(page);
	await playAlbum(page);
	await openNowPlaying(page);

	let fail = true;
	await page.route('**/api/v1/recommendations/similar?*', (route) =>
		fail
			? route.fulfill({
					status: 500,
					contentType: 'application/json',
					body: JSON.stringify({
						error: { code: 'internal', message: 'Something went wrong.', retryable: true }
					})
				})
			: route.continue()
	);
	await page.getByRole('tab', { name: 'Related' }).click();
	await expect(page.locator('.related-state')).toContainText("Couldn't load related tracks.");
	fail = false;
	await page.getByRole('button', { name: 'Try again', exact: true }).click();
	await expect(page.locator('.related-list li')).toHaveCount(4);
});

test('Related explains an offline connection and recovers', async ({ page }) => {
	await page.setViewportSize({ width: 1440, height: 900 });
	await signIn(page);
	await playAlbum(page);
	await openNowPlaying(page);

	await page.getByRole('tab', { name: 'Related' }).click();
	await expect(page.locator('.related-list li')).toHaveCount(4);
	await page.context().setOffline(true);
	await expect(page.locator('.related-state')).toContainText(
		'Related tracks need a connection.'
	);
	await page.context().setOffline(false);
	await expect(page.locator('.related-list li')).toHaveCount(4);
});

test('the Party room lease leaves a read-only panel with a clear note', async ({ page }) => {
	test.setTimeout(90_000);
	await page.setViewportSize({ width: 1440, height: 900 });
	await signIn(page, e2eSecondUsername, e2eSecondPassword);
	await playAlbum(page);
	const { roomId } = await leaseToPartyRoom(page);
	try {
		await page.goto(`/party?room=${roomId}`);
		await expect(page.getByRole('heading', { name: 'Queue' })).toBeVisible();
		await page.getByRole('button', { name: 'Listen on this device', exact: true }).click();
		await expect(page.locator('.listen [role="status"]')).toHaveText('Listening');
		await page.locator('.player .meta').click();
		await page.waitForURL('**/now-playing');
		await expect(page.locator('.lease-note')).toContainText(
			'A party is playing. Your queue is paused.'
		);
		await expect(page.locator('.lease-note').getByRole('link', { name: 'Open party' })).toBeVisible();
		await expect(page.locator('.player .play')).toBeDisabled();
		await expect(page.getByRole('button', { name: 'Save queue as playlist' })).toBeEnabled();

		await page.locator('.np-panel .row-more').first().click();
		const menu = page.getByRole('menu', { name: /Queue options for/ });
		await expect(menu.getByRole('menuitem', { name: 'Play', exact: true })).toBeDisabled();
		await expect(menu.getByRole('menuitem', { name: 'Move down', exact: true })).toBeDisabled();
		await expect(
			menu.getByRole('menuitem', { name: 'Remove from queue', exact: true })
		).toBeDisabled();
		await expect(
			menu.getByRole('menuitem', { name: 'Add to playlist…', exact: true })
		).toBeEnabled();
		await page.keyboard.press('Escape');

		await page.getByRole('tab', { name: 'Related' }).click();
		await expect
			.poll(() => page.locator('.related-list li').count())
			.toBeGreaterThan(0);
		await expect(page.getByRole('button', { name: 'Play all', exact: true })).toBeDisabled();
		await expect(page.locator('.related-row').first()).toBeDisabled();

		await page.setViewportSize({ width: 1024, height: 600 });
		await settle(page);
		expect(
			await page.evaluate(
				() => document.documentElement.scrollHeight - document.documentElement.clientHeight
			)
		).toBeLessThanOrEqual(0);
		const panel = box(await page.locator('.np-panel').boundingBox());
		const player = box(await page.locator('.player').boundingBox());
		expect(panel.y + panel.height).toBeLessThanOrEqual(player.y + 0.5);
	} finally {
		const origin = new URL(page.url()).origin;
		await page.request
			.delete(`/api/v1/party/rooms/${roomId}`, {
				headers: { Origin: origin, 'X-CSRF-Token': await csrf(page) }
			})
			.catch(() => undefined);
	}
});

test.describe('touch input at 1024', () => {
	test.use({
		viewport: { width: 1024, height: 768 },
		hasTouch: true,
		isMobile: true,
		deviceScaleFactor: 2
	});

	test('taps tabs and row menus without sticky hover or focus rings', async ({ page }) => {
		await signIn(page);
		await playAlbum(page);
		await openNowPlaying(page);
		expect(
			await page.evaluate(() => ({
				hover: matchMedia('(hover: hover)').matches,
				fine: matchMedia('(pointer: fine)').matches,
				coarse: matchMedia('(pointer: coarse)').matches
			}))
		).toEqual({ hover: false, fine: false, coarse: true });

		const related = page.getByRole('tab', { name: 'Related' });
		await related.tap();
		await expect(related).toHaveAttribute('aria-selected', 'true');
		await page.waitForTimeout(250);
		expect(await related.evaluate((element) => element.matches(':focus-visible'))).toBe(false);
		await page.getByRole('tab', { name: 'Up next' }).tap();
		await page.waitForTimeout(250);

		const row = page.locator('.np-panel .queue-list > li:not(.queue-foot)').first();
		const idle = await row.evaluate((element) => getComputedStyle(element).backgroundColor);
		const more = row.locator('.row-more');
		expect((await more.boundingBox())!.width).toBeGreaterThanOrEqual(44);
		expect((await more.boundingBox())!.height).toBeGreaterThanOrEqual(44);
		await more.tap();
		await expect(page.getByRole('menu')).toBeVisible();
		await page.waitForTimeout(250);
		expect(await row.evaluate((element) => getComputedStyle(element).backgroundColor)).toBe(idle);
		expect(await more.evaluate((element) => element.matches(':focus-visible'))).toBe(false);
		await page.keyboard.press('Escape');
		await page.waitForTimeout(250);
		expect(await row.evaluate((element) => getComputedStyle(element).backgroundColor)).toBe(idle);

		expect(Math.round((await page.getByRole('tab', { name: 'Up next' }).boundingBox())!.height)).toBe(44);
		expect(Math.round((await page.getByRole('button', { name: 'Save queue as playlist' }).boundingBox())!.height)).toBe(44);
	});
});

test.describe('reduced motion', () => {
	test.use({ viewport: { width: 1440, height: 900 }, reducedMotion: 'reduce' });

	test('freezes the bars and tab transition', async ({ page }) => {
		await signIn(page);
		await playAlbum(page);
		await openNowPlaying(page);
		await expect.poll(() => page.evaluate(() => !document.querySelector('audio')?.paused)).toBe(true);

		expect(await page.locator('.current-block .bars').evaluate((element) => getComputedStyle(element).animationName)).toBe('none');
		const tabTransition = await page
			.locator('.np-tab')
			.first()
			.evaluate((element) => getComputedStyle(element).transitionDuration);
		expect(Number.parseFloat(tabTransition)).toBeLessThanOrEqual(0.01);
	});
});

test('light Classic and Ocean keep the panel on tokens and readable', async ({ page }) => {
	await page.setViewportSize({ width: 1440, height: 900 });
	await signIn(page);
	await playAlbum(page);

	try {
		await page.goto('/settings');
		const night = page.getByRole('group', { name: 'Night palette' });
		await night.getByRole('radio', { name: 'Ocean' }).check();
		await expect(night.getByRole('radio', { name: 'Ocean' })).toBeChecked();
		const day = page.getByRole('group', { name: 'Day palette' });
		await day.getByRole('radio', { name: 'Ocean' }).check();
		await expect(day.getByRole('radio', { name: 'Ocean' })).toBeChecked();

		await page.locator('.player .meta').click();
		await page.waitForURL('**/now-playing');
		await expect(page.getByRole('heading', { level: 1, name: TITLE })).toBeVisible();
		await expect(page.locator('html')).toHaveAttribute('data-palette', 'ocean');

		for (const mode of ['dark', 'light'] as const) {
			const modeOrigin = new URL(page.url()).origin;
			const saved = await page.request.put('/api/v1/preferences/appearance', {
				headers: { Origin: modeOrigin, 'X-CSRF-Token': await csrf(page) },
				data: { mode }
			});
			expect(saved.ok(), `mode PUT ${mode}`).toBe(true);
			await page.reload();
			await expect(page.getByRole('heading', { level: 1, name: TITLE })).toBeVisible();
			await expect(page.locator('html')).toHaveAttribute('data-theme', mode);
			await expect(page.locator('html')).toHaveAttribute('data-palette', 'ocean');
			const colors = await page.evaluate(() => {
				const probe = document.createElement('span');
				probe.style.background = 'var(--bg)';
				probe.style.color = 'var(--ink)';
				document.body.append(probe);
				const style = getComputedStyle(probe);
				const resolved = {
					bg: style.backgroundColor,
					ink: style.color
				};
				probe.remove();
				const panel = getComputedStyle(document.querySelector('.np-panel') as HTMLElement);
				return {
					...resolved,
					panelBg: panel.backgroundColor,
					// The panel carries no edge line on any palette.
					panelBorderWidth: panel.borderLeftWidth
				};
			});
			expect(colors.panelBg).toBe(colors.bg);
			expect(colors.panelBorderWidth).toBe('0px');
			const luminance = (value: string) => {
				const [r, g, b] = value
					.match(/\d+/g)!
					.slice(0, 3)
					.map((part) => Number(part) / 255)
					.map((channel) =>
						channel <= 0.04045 ? channel / 12.92 : ((channel + 0.055) / 1.055) ** 2.4
					);
				return 0.2126 * r + 0.7152 * g + 0.0722 * b;
			};
			const ratio =
				(Math.max(luminance(colors.ink), luminance(colors.bg)) + 0.05) /
				(Math.min(luminance(colors.ink), luminance(colors.bg)) + 0.05);
			expect(ratio).toBeGreaterThanOrEqual(4.5);
		}
	} finally {
		const origin = new URL(page.url()).origin;
		await page.request
			.put('/api/v1/preferences/appearance', {
				headers: { Origin: origin, 'X-CSRF-Token': await csrf(page) },
				data: { day: 'mono', night: 'mono', mode: 'system' }
			})
			.catch(() => undefined);
	}
});

test('a row menu closes when playback advances and the next action names its own track', async ({
	page
}) => {
	await page.setViewportSize({ width: 1440, height: 900 });
	let starts = 0;
	const delayedStart = Promise.withResolvers<void>();
	await page.route('**/api/v1/playback/start', async (route) => {
		starts += 1;
		// Leave the post-advance start pending while the menu opens, then let it
		// finish. The queue refresh that follows must not close the menu.
		if (starts > 1) await delayedStart.promise;
		await route.continue();
	});
	await signIn(page);
	await playAlbum(page);
	await openNowPlaying(page);

	const live = page.locator('.now > p.sr-only[aria-live="polite"]');
	await page.locator('.np-panel .row-more').first().click();
	const stale = page.getByRole('menu', { name: 'Queue options for Paper Orbit' });
	await expect(stale).toBeVisible();

	// End the track instead of clicking Next: a click would move focus out of
	// the menu, which closes it for an unrelated reason.
	await page
		.locator('audio')
		.evaluate((audio) => audio.dispatchEvent(new Event('ended')));
	await expect(page.locator('.player .title')).toHaveText('Paper Orbit');
	await expect(stale).toBeHidden();
	await expect(page.locator('.np-panel .queue-list > li:not(.queue-foot)')).toHaveCount(2);
	await expect(page.locator('.np-panel .queue-list .title').nth(0)).toHaveText('Low Tide Letters');

	await page.locator('.np-panel .row-more').first().click();
	const firstMenu = page.getByRole('menu', { name: 'Queue options for Low Tide Letters' });
	await expect(
		firstMenu.getByRole('menuitem', { name: 'Remove from queue', exact: true })
	).toBeVisible();
	delayedStart.resolve();
	await expect
		.poll(() =>
			page
				.locator('audio')
				.evaluate((audio: HTMLAudioElement) => audio.currentSrc.includes('/tracks/trk-102/stream'))
		)
		.toBe(true);
	await expect(firstMenu).toBeVisible();
	await firstMenu.getByRole('menuitem', { name: 'Remove from queue', exact: true }).click();
	await expect(live).toHaveText('Removed Low Tide Letters from the queue.');
	await expect(page.locator('.np-panel .queue-list .title')).toHaveText(['Meridian Reprise']);

	await page.locator('.np-panel .row-more').first().click();
	const lastMenu = page.getByRole('menu', { name: 'Queue options for Meridian Reprise' });
	await expect(lastMenu.getByRole('menuitem', { name: 'Move up', exact: true })).toBeDisabled();
	await lastMenu.getByRole('menuitem', { name: 'Remove from queue', exact: true }).click();
	await expect(live).toHaveText('Removed Meridian Reprise from the queue.');
	await expect(page.locator('.np-panel .queue-list')).toHaveCount(0);
});

test('Related recovers from a failed load after the connection returns', async ({ page }) => {
	await page.setViewportSize({ width: 1440, height: 900 });
	await signIn(page);
	await playAlbum(page);
	await openNowPlaying(page);

	let fail = true;
	await page.route('**/api/v1/recommendations/similar?*', (route) =>
		fail
			? route.fulfill({
					status: 500,
					contentType: 'application/json',
					body: JSON.stringify({
						error: { code: 'internal', message: 'Something went wrong.', retryable: true }
					})
				})
			: route.continue()
	);
	await page.getByRole('tab', { name: 'Related' }).click();
	await expect(page.locator('.related-state')).toContainText("Couldn't load related tracks.");

	await page.context().setOffline(true);
	await expect(page.locator('.related-state')).toContainText(
		'Related tracks need a connection.'
	);
	fail = false;
	await page.context().setOffline(false);
	await expect(page.locator('.related-list li')).toHaveCount(4);
});

test('Related abandons a load when the tab is left and retries on return', async ({ page }) => {
	await page.setViewportSize({ width: 1440, height: 900 });
	await signIn(page);
	await playAlbum(page);
	await openNowPlaying(page);

	let fail = true;
	await page.route('**/api/v1/recommendations/similar?*', async (route) => {
		// Decide before the delay: the test flips `fail` while this request is
		// still in flight to line up the retry, not to rescue this response.
		const shouldFail = fail;
		await new Promise((resolve) => setTimeout(resolve, 800));
		if (shouldFail) {
			await route.fulfill({
				status: 500,
				contentType: 'application/json',
				body: JSON.stringify({
					error: { code: 'internal', message: 'Something went wrong.', retryable: true }
				})
			});
			return;
		}
		await route.continue();
	});
	await page.getByRole('tab', { name: 'Related' }).click();
	await expect(page.locator('.related .skeleton-row')).toHaveCount(5);
	await page.getByRole('tab', { name: 'Up next' }).click();
	fail = false;
	await page.waitForTimeout(1_000);
	await page.getByRole('tab', { name: 'Related' }).click();
	await expect(page.locator('.related-list li')).toHaveCount(4);
});

test('a slow Add to playlist lookup cannot open the picker under the next account', async ({
	page
}) => {
	await page.setViewportSize({ width: 1440, height: 900 });
	await signIn(page);
	await playAlbum(page);
	await openNowPlaying(page);

	// Play similar fills Up next with recommendation entries that carry no full
	// track payload, so the menu has to fetch one before the picker can open.
	await page.getByLabel('More player options', { exact: true }).click();
	await page
		.getByRole('menu', { name: 'Player options' })
		.getByRole('menuitem', { name: 'Play similar', exact: true })
		.click();
	await expect(page.locator('.np-panel .queue-list .title').first()).toHaveText('Salt Glass');

	let release = () => {};
	const held = new Promise<void>((resolve) => {
		release = resolve;
	});
	let fetched = 0;
	await page.route('**/api/v1/tracks/trk-106', async (route) => {
		fetched += 1;
		await held;
		await route.continue();
	});

	const row = page
		.locator('.np-panel .queue-list > li:not(.queue-foot)', { hasText: 'Salt Glass' })
		.locator('.row-more');
	await row.click();
	await page
		.getByRole('menu', { name: 'Queue options for Salt Glass' })
		.getByRole('menuitem', { name: 'Add to playlist…', exact: true })
		.click();
	// At least one lookup: another live device on the shared fixture account can
	// add its own background metadata read for the same track.
	await expect.poll(() => fetched).toBeGreaterThanOrEqual(1);

	const auth = await page.request.get('/api/v1/auth/state');
	const { csrfToken } = await auth.json();
	const origin = new URL(page.url()).origin;
	const switched = await page.request.post('/api/v1/auth/password', {
		headers: { Origin: origin, 'X-CSRF-Token': csrfToken },
		data: {
			username: e2eSecondUsername,
			password: e2eSecondPassword,
			deviceId: 'music-review-guard'
		}
	});
	expect(switched.ok()).toBe(true);
	await page.evaluate(() => {
		const channel = new BroadcastChannel('music-account');
		channel.postMessage({ type: 'login' });
		channel.close();
	});
	await expect(page.getByRole('heading', { name: 'Nothing playing' })).toBeVisible();

	release();
	await page.waitForTimeout(600);
	await expect(page.locator('#playlist-picker-title')).toHaveCount(0);
	await expect(page.locator('dialog[open]')).toHaveCount(0);
});

test('panel tabs and rows match the Library tabs and TrackRow geometry', async ({ page }) => {
	await page.setViewportSize({ width: 1440, height: 900 });
	await signIn(page);

	// Library reference metrics, measured on the Songs page itself.
	await page.goto('/library/songs');
	await expect(page.locator('.track-row').first()).toBeVisible();
	const library = await page.evaluate(() => {
		const styleOf = (element: Element) => {
			const style = getComputedStyle(element);
			return {
				height: style.height,
				paddingLeft: style.paddingLeft,
				borderRadius: style.borderRadius,
				fontSize: style.fontSize,
				fontWeight: style.fontWeight
			};
		};
		const current = document.querySelector('.library-nav a[aria-current="page"]') as HTMLElement;
		const idle = document.querySelector('.library-nav a:not([aria-current="page"])') as HTMLElement;
		const row = document.querySelector('.track-row') as HTMLElement;
		return {
			current: styleOf(current),
			currentBg: getComputedStyle(current).backgroundColor,
			idle: styleOf(idle),
			rowHeight: row.getBoundingClientRect().height,
			rowPadding: `${getComputedStyle(row).paddingTop} ${getComputedStyle(row).paddingLeft}`
		};
	});

	await playAlbum(page);
	await openNowPlaying(page);
	const panel = await page.evaluate(() => {
		const styleOf = (element: Element) => {
			const style = getComputedStyle(element);
			return {
				height: style.height,
				paddingLeft: style.paddingLeft,
				borderRadius: style.borderRadius,
				fontSize: style.fontSize,
				fontWeight: style.fontWeight
			};
		};
		const active = document.querySelector('.np-tab.active') as HTMLElement;
		const idle = document.querySelector('.np-tab:not(.active)') as HTMLElement;
		const row = document.querySelector('.np-panel .queue-list > li:not(.queue-foot)') as HTMLElement;
		const foot = document.querySelector('.queue-foot') as HTMLElement;
		const lastRow = document.querySelectorAll('.np-panel .queue-list > li:not(.queue-foot)');
		return {
			active: styleOf(active),
			activeBg: getComputedStyle(active).backgroundColor,
			idle: styleOf(idle),
			rowHeight: row.getBoundingClientRect().height,
			rowPadding: `${getComputedStyle(row).paddingTop} ${getComputedStyle(row).paddingLeft}`,
			rows: lastRow.length,
			footInsideList: foot !== null && foot.closest('.queue-list') !== null,
			footAfterRows:
				foot.getBoundingClientRect().top >=
				lastRow[lastRow.length - 1].getBoundingClientRect().bottom - 1,
			currentWash: getComputedStyle(document.querySelector('.current-block') as HTMLElement)
				.backgroundColor
		};
	});

	expect(panel.active).toEqual(library.current);
	expect(panel.idle).toEqual(library.idle);
	expect(panel.activeBg).toBe(library.currentBg);
	expect(Math.round(panel.rowHeight)).toBe(Math.round(library.rowHeight));
	expect(panel.rowPadding).toBe(library.rowPadding);
	expect(panel.rows).toBe(3);
	expect(panel.footInsideList).toBe(true);
	expect(panel.footAfterRows).toBe(true);
	// The current row wears the quiet wash (ink at 6%), not an accent fill.
	expect(panel.currentWash).toContain('0.06');
});

test('a recommendation queue never shows a 0:00 total in the panel or on /queue', async ({
	page
}) => {
	await page.setViewportSize({ width: 1440, height: 900 });
	await signIn(page);
	await playAlbum(page);
	await openNowPlaying(page);

	// Play similar fills Up next with entries that carry no duration payload.
	await page.getByLabel('More player options', { exact: true }).click();
	await page
		.getByRole('menu', { name: 'Player options' })
		.getByRole('menuitem', { name: 'Play similar', exact: true })
		.click();
	await expect(page.locator('.np-panel .queue-list .title').first()).toHaveText('Salt Glass');

	const summary = page.locator('.np-panel .summary');
	await expect(summary).toContainText('4 songs');
	await expect(summary).not.toContainText('0:00');

	await page.goto('/queue');
	await expect(page.locator('.page-header__meta')).toContainText('4 songs');
	await expect(page.locator('.page-header__meta')).not.toContainText('0:00');
});
