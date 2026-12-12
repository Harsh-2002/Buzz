import { expect, test, type Page } from '@playwright/test';
import { e2ePassword, e2eUsername } from './e2e-env.ts';

const LONG_TITLE = 'Paper Lanterns Across the Long Blue Corridor';

async function signIn(page: Page): Promise<void> {
	await page.goto('/setup');
	await page.getByLabel('Username').fill(e2eUsername);
	await page.getByLabel('Password').fill(e2ePassword);
	await page.getByRole('button', { name: 'Sign in' }).click();
	await page.waitForURL('/');
	await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
}

async function playLongTitle(page: Page): Promise<void> {
	await page.goto('/album/alb-3');
	await page
		.locator('.track-row', { hasText: LONG_TITLE })
		.locator('.row-play')
		.click();
	await expect(page.locator('.player .title')).toHaveText(LONG_TITLE);
	await page.locator('.player .meta').click();
	await page.waitForURL('**/now-playing');
	await expect(page.getByRole('heading', { level: 2, name: LONG_TITLE })).toBeVisible();
}

async function expectSquareCentered(page: Page, within = '.now'): Promise<void> {
	const art = await page.locator('.now .art').boundingBox();
	const now = await page.locator(within).boundingBox();
	expect(art).not.toBeNull();
	expect(now).not.toBeNull();
	expect(Math.abs(art!.width - art!.height)).toBeLessThan(1.5);
	const artCenter = art!.x + art!.width / 2;
	const nowCenter = now!.x + now!.width / 2;
	expect(Math.abs(artCenter - nowCenter)).toBeLessThan(1.5);
	expect(art!.x).toBeGreaterThanOrEqual(0);
	expect(art!.x + art!.width).toBeLessThanOrEqual(now!.x + now!.width + 1);
}

async function settleLayout(page: Page): Promise<void> {
	await page.evaluate(
		() =>
			new Promise<void>((resolve) => {
				requestAnimationFrame(() => requestAnimationFrame(() => resolve()));
			})
	);
}

function expectBoxClose(
	actual: { x: number; y: number; width: number; height: number } | null,
	expected: { x: number; y: number; width: number; height: number } | null
): void {
	expect(actual).not.toBeNull();
	expect(expected).not.toBeNull();
	expect(Math.abs(actual!.x - expected!.x)).toBeLessThan(1);
	expect(Math.abs(actual!.y - expected!.y)).toBeLessThan(1);
	expect(Math.abs(actual!.width - expected!.width)).toBeLessThan(1);
	expect(Math.abs(actual!.height - expected!.height)).toBeLessThan(1);
}

test('centers square artwork and keeps transport visible in short landscape', async ({ page }) => {
	await page.setViewportSize({ width: 390, height: 844 });
	await signIn(page);
	await playLongTitle(page);
	await expectSquareCentered(page);
	expect(
		await page.evaluate(
			() => document.documentElement.scrollWidth - document.documentElement.clientWidth
		)
	).toBeLessThanOrEqual(0);

	await page.setViewportSize({ width: 1440, height: 900 });
	await expectSquareCentered(page, '.now .art-stage');
	const desktopArt = await page.locator('.now .art').boundingBox();
	expect(desktopArt!.width).toBeGreaterThan(300);
	expect(desktopArt!.width).toBeLessThanOrEqual(544);
	expect(
		await page.evaluate(
			() => document.documentElement.scrollWidth - document.documentElement.clientWidth
		)
	).toBeLessThanOrEqual(0);

	await page.setViewportSize({ width: 844, height: 390 });
	await expectSquareCentered(page, '.now .art-stage');
	const landscapeArt = await page.locator('.now .art').boundingBox();
	const panel = await page.locator('.now .panel').boundingBox();
	const transport = await page.locator('.now .transport').boundingBox();
	const miniPlayer = await page.locator('.player').boundingBox();
	expect(landscapeArt!.height).toBeLessThanOrEqual(180);
	expect(landscapeArt!.x).toBeGreaterThanOrEqual(0);
	expect(landscapeArt!.x + landscapeArt!.width).toBeLessThan(panel!.x);
	expect(transport!.y + transport!.height).toBeLessThanOrEqual(miniPlayer!.y);
	expect(
		await page.evaluate(
			() => document.documentElement.scrollWidth - document.documentElement.clientWidth
		)
	).toBeLessThanOrEqual(0);
});

test('keeps the five phone controls in order and reachable at larger text sizes', async ({ page }) => {
	await page.setViewportSize({ width: 390, height: 844 });
	await signIn(page);
	await page.goto('/now-playing');
	// Nothing playing is one clean empty state at every width: no fake cover,
	// seek bar or disabled transport, and no stale "Playing from" line.
	await expect(page.getByRole('heading', { level: 1, name: 'Now Playing' })).toBeVisible();
	await expect(page.getByRole('heading', { name: 'Nothing playing' })).toBeVisible();
	await expect(page.getByRole('link', { name: 'Browse library' })).toBeVisible();
	await expect(page.locator('.now .surface')).toBeHidden();
	await expect(page.locator('.now .transport')).toBeHidden();
	await expect(page.locator('.now .crumb')).toHaveCount(0);
	await playLongTitle(page);
	const now = page.locator('.now');
	const transport = now.locator('.transport');
	const seek = now.getByRole('slider', { name: 'Seek' });
	const controls = [
		transport.getByRole('button', { name: 'Play similar', exact: true }),
		transport.getByRole('button', { name: 'Previous', exact: true }),
		transport.locator('.play'),
		transport.getByRole('button', { name: 'Next', exact: true }),
		transport.locator('.heart')
	];
	await expect(now.locator('.secondary')).toBeHidden();
	await expect(now.getByRole('link', { name: 'Queue', exact: true })).toHaveCount(1);
	await expect(now.locator('.top').getByRole('link', { name: 'Queue', exact: true })).toBeVisible();

	await page.setViewportSize({ width: 320, height: 568 });
	await page.addStyleTag({
		content: 'html { font-size: 200%; --safe-left: 12px; --safe-right: 12px; --safe-bottom: 24px; }'
	});
	for (const control of [seek, ...controls]) {
		await control.evaluate((element) => element.scrollIntoView({ block: 'center' }));
		await settleLayout(page);
		const box = await control.boundingBox();
		expect(box!.height).toBeGreaterThanOrEqual(44);
		expect(box!.width).toBeGreaterThanOrEqual(44);
		expect(box!.x).toBeGreaterThanOrEqual(12);
		expect(box!.x + box!.width).toBeLessThanOrEqual(308);
		expect(box!.y + box!.height).toBeLessThanOrEqual(544);
		expect(await control.evaluate((element) => {
			const rect = element.getBoundingClientRect();
			return element.contains(document.elementFromPoint(rect.x + rect.width / 2, rect.y + rect.height / 2));
		})).toBe(true);
	}
	expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(320);

	const boxes = await Promise.all(controls.map((control) => control.boundingBox()));
	for (const [index, box] of boxes.entries()) {
		expect(box).not.toBeNull();
		expect(Math.abs(box!.y + box!.height / 2 - (boxes[2]!.y + boxes[2]!.height / 2))).toBeLessThan(1);
		if (index > 0) expect(box!.x).toBeGreaterThanOrEqual(boxes[index - 1]!.x + boxes[index - 1]!.width - 0.5);
	}
	expect(Math.abs(boxes[2]!.x + boxes[2]!.width / 2 - 160)).toBeLessThan(1);
	await controls[0].focus();
	for (const control of controls.slice(1)) {
		await page.keyboard.press('Tab');
		await expect(control).toBeFocused();
	}

	await page.setViewportSize({ width: 1120, height: 768 });
	await expect(now.locator('.np-panel')).toBeVisible();
	await expect(now.getByRole('tab', { name: 'Up next' })).toBeVisible();
	await expect(now.locator('.surface > .panel')).toBeHidden();
	await expect(controls[0]).toBeHidden();
});

test('keeps long credits on one scrollable line and blends into the browser theme', async ({ page }) => {
	const credits = 'Aster Vale; Elise Rivera; Jordan Young; Shaun Frank; Ashley Frangipane; Isaac Slade';
	await page.setViewportSize({ width: 390, height: 844 });
	await page.emulateMedia({ reducedMotion: 'reduce' });
	await signIn(page);
	await page.route('**/api/v1/albums/alb-3', async (route) => {
		const response = await route.fetch();
		const album = await response.json();
		for (const track of album.tracks) track.artist.name = credits;
		await route.fulfill({ response, json: album });
	});
	await playLongTitle(page);

	const details = page.getByRole('region', { name: 'Track details' });
	const artist = details.getByRole('link', { name: credits });
	const album = details.getByRole('link').last();
	await expect(details).toHaveAttribute('tabindex', '0');
	await expect(artist).toHaveText(credits);
	const seek = page.getByRole('slider', { name: 'Seek' });
	const before = await seek.boundingBox();
	const positions = await details.evaluate((element) => {
		const [artistLink, albumLink] = element.querySelectorAll('a');
		return {
			artistTop: artistLink.getBoundingClientRect().top,
			albumTop: albumLink.getBoundingClientRect().top,
			overflow: element.scrollWidth - element.clientWidth
		};
	});
	expect(positions.artistTop).toBe(positions.albumTop);
	expect(positions.overflow).toBeGreaterThan(0);
	await details.focus();
	await details.press('ArrowRight');
	await expect.poll(() => details.evaluate((element) => element.scrollLeft)).toBeGreaterThan(0);
	await album.focus();
	await expect(album).toBeFocused();
	await expect(details).not.toHaveClass(/more-details/);
	expectBoxClose(await seek.boundingBox(), before);

	for (const mode of ['dark', 'light']) {
		await page.evaluate(async (value) => {
			const state = await (await fetch('/api/v1/auth/state')).json();
			const response = await fetch('/api/v1/preferences/appearance', {
				method: 'PUT',
				headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': state.csrfToken },
				body: JSON.stringify({ mode: value })
			});
			if (!response.ok) throw new Error(`mode PUT ${response.status}`);
		}, mode);
		await page.reload();
		await expect(page.locator('html')).toHaveAttribute('data-theme', mode);
		await expect(page.getByRole('heading', { name: 'Now Playing', exact: true })).toBeVisible();
		await expect.poll(() => page.evaluate(() => {
			const chrome = document.querySelector<HTMLMetaElement>('meta[name="theme-color"]')!.content;
			const rgb = chrome.slice(1).match(/../g)!.map((byte) => parseInt(byte, 16));
			const tint = `rgb(${rgb.join(', ')})`;
			return getComputedStyle(document.documentElement).backgroundColor === tint &&
				getComputedStyle(document.body).backgroundColor === tint;
		})).toBe(true);
		await expect(page.locator('body')).toHaveCSS('background-image', 'none');
	}
	await page.evaluate(async () => {
		const state = await (await fetch('/api/v1/auth/state')).json();
		await fetch('/api/v1/preferences/appearance', {
			method: 'PUT',
			headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': state.csrfToken },
			body: JSON.stringify({ mode: 'system' })
		});
	});
});

test('wraps a long title to two lines with an ellipsis, without moving layout or using motion', async ({
	page
}) => {
	await page.setViewportSize({ width: 390, height: 844 });
	await signIn(page);
	await playLongTitle(page);

	const title = page.locator('.title-frame h2');
	await expect(title).toHaveText(LONG_TITLE);
	await expect(title).toHaveAttribute('title', LONG_TITLE);
	// Wrapped, not clipped mid-word and not animated: the whole title is on
	// screen at once (two lines at most, ending in an ellipsis if it needs more).
	const shape = await title.evaluate((element) => {
		const style = getComputedStyle(element);
		return {
			lines: Math.round(element.getBoundingClientRect().height / parseFloat(style.lineHeight)),
			overflowX: element.scrollWidth - element.clientWidth,
			animation: style.animationName,
			clamp: style.webkitLineClamp
		};
	});
	expect(shape.lines).toBe(2);
	expect(shape.overflowX).toBeLessThanOrEqual(0);
	expect(shape.animation).toBe('none');
	expect(shape.clamp).toBe('2');
	await expect(title).not.toHaveClass(/marquee/);
	await settleLayout(page);

	const before = {
		art: await page.locator('.now .art').boundingBox(),
		panel: await page.locator('.panel').boundingBox(),
		titleFrame: await page.locator('.title-frame').boundingBox()
	};
	await page.waitForTimeout(700);
	const after = {
		art: await page.locator('.now .art').boundingBox(),
		panel: await page.locator('.panel').boundingBox(),
		titleFrame: await page.locator('.title-frame').boundingBox()
	};
	expectBoxClose(after.art, before.art);
	expectBoxClose(after.panel, before.panel);
	expectBoxClose(after.titleFrame, before.titleFrame);
	expect(
		await page.evaluate(
			() => document.documentElement.scrollWidth - document.documentElement.clientWidth
		)
	).toBeLessThanOrEqual(0);

	// Two lines stay reserved: a short title leaves the controls where they are.
	const seek = await page.getByRole('slider', { name: 'Seek' }).boundingBox();
	await page.evaluate(() => {
		const heading = document.querySelector('.title-frame h2');
		if (heading) heading.textContent = 'Short';
	});
	await settleLayout(page);
	expectBoxClose(await page.getByRole('slider', { name: 'Seek' }).boundingBox(), seek);

	await page.emulateMedia({ reducedMotion: 'reduce' });
	expect(
		await page.evaluate(
			() => document.documentElement.scrollWidth - document.documentElement.clientWidth
		)
	).toBeLessThanOrEqual(0);
});

test('shows a favorite failure in the reserved status line without shifting controls', async ({
	page
}) => {
	await page.setViewportSize({ width: 390, height: 844 });
	await signIn(page);
	await playLongTitle(page);
	await expect(page.locator('.title-frame h2')).toBeVisible();
	await settleLayout(page);

	const status = page.locator('.panel .status');
	const before = await status.boundingBox();
	await page.route('**/api/v1/tracks/*/favorite', async (route) => {
		await route.fulfill({
			status: 500,
			headers: { 'Content-Type': 'application/json' },
			body: JSON.stringify({
				error: { code: 'internal', message: 'Something went wrong.', retryable: true }
			})
		});
	});
	await page.locator('.now .transport .heart').click();
	await expect(status).toContainText(/Like couldn.t be updated/);
	await expect(status).toHaveClass(/error/);
	const after = await status.boundingBox();
	expectBoxClose(after, before);
	await expect(page.locator('.now .transport .heart')).toBeVisible();
});

test('keeps the artwork and panel stable while album art is delayed', async ({ page }) => {
	await page.setViewportSize({ width: 390, height: 844 });
	await signIn(page);

	let releaseArt: () => void = () => {};
	let artSeen = false;
	await page.route('**/api/v1/art/alb-3*', async (route) => {
		artSeen = true;
		await new Promise<void>((resolve) => {
			releaseArt = resolve;
		});
		await route.continue().catch(() => undefined);
	});

	await page.goto('/album/alb-3');
	await page
		.locator('.track-row', { hasText: LONG_TITLE })
		.locator('.row-play')
		.click();
	await expect(page.locator('.player .title')).toHaveText(LONG_TITLE);
	await page.locator('.player .meta').click();
	await page.waitForURL('**/now-playing');
	await expect(page.getByRole('heading', { level: 2, name: LONG_TITLE })).toBeVisible();
	await expect(page.locator('.title-frame h2')).toBeVisible();
	await settleLayout(page);

	const artBefore = await page.locator('.now .art').boundingBox();
	const panelBefore = await page.locator('.panel').boundingBox();
	expect(artBefore).not.toBeNull();
	expect(panelBefore).not.toBeNull();

	await expect.poll(() => artSeen, { timeout: 10_000 }).toBe(true);
	releaseArt();
	await expect(page.locator('.now .art .artwork img.loaded')).toBeVisible({ timeout: 10_000 });
	const artAfter = await page.locator('.now .art').boundingBox();
	const panelAfter = await page.locator('.panel').boundingBox();
	expectBoxClose(artAfter, artBefore);
	expectBoxClose(panelAfter, panelBefore);
});

test('a stored Related tab does not load a hidden panel on a phone', async ({ page }) => {
	await page.setViewportSize({ width: 390, height: 844 });
	await signIn(page);
	await page.goto('/album/alb-1');
	await page
		.getByRole('group', { name: 'Album actions' })
		.getByRole('button', { name: 'Play', exact: true })
		.click();
	await expect(page.locator('.player .title')).toHaveText('Glass Meridian');
	await page.locator('.player .meta').click();
	await page.waitForURL('**/now-playing');
	await expect(page.getByRole('heading', { level: 2, name: 'Glass Meridian' })).toBeVisible();
	await page.evaluate(() => localStorage.setItem('music.nowPlayingTab', 'related'));

	const similar: string[] = [];
	await page.route('**/api/v1/recommendations/similar?*', async (route) => {
		similar.push(route.request().url());
		await route.continue();
	});

	await page.reload();
	await expect(page.getByRole('heading', { level: 2, name: 'Glass Meridian' })).toBeVisible();
	await page.waitForTimeout(700);
	expect(similar).toHaveLength(0);

	await page.setViewportSize({ width: 1440, height: 900 });
	await expect(page.locator('.related-list li')).toHaveCount(4);
	expect(similar.length).toBeGreaterThan(0);
	expect(new URL(similar[0]).searchParams.get('trackId')).toBe('trk-101');
});

test('a stored queue context link cannot leave the app', async ({ page }) => {
	await page.setViewportSize({ width: 1440, height: 900 });
	await signIn(page);
	await page.goto('/album/alb-1');
	await page
		.getByRole('group', { name: 'Album actions' })
		.getByRole('button', { name: 'Play', exact: true })
		.click();
	await page.locator('.player .meta').click();
	await page.waitForURL('**/now-playing');
	await expect(page.getByRole('heading', { level: 1, name: 'Glass Meridian' })).toBeVisible();

	const accountKey = await page.evaluate(async () => {
		const state = (await (await fetch('/api/v1/auth/state')).json()) as { accountKey: string };
		return state.accountKey;
	});
	await page.addInitScript((key) => {
		const storageKey = `music.queue.${key}`;
		const raw = localStorage.getItem(storageKey);
		if (!raw) return;
		const stored = JSON.parse(raw);
		stored.context = {
			...(stored.context ?? {}),
			kind: 'album',
			title: 'Evil list',
			href: '//evil.example/steal'
		};
		// A fresh tampered write: the newest stored state wins the boot
		// freshness rule, so the sanitized local context (not the server's)
		// is what renders — as plain text, never as an external link.
		stored.updatedAt = new Date().toISOString();
		localStorage.setItem(storageKey, JSON.stringify(stored));
	}, accountKey);
	await page.reload();
	await expect(page.getByRole('heading', { level: 1, name: 'Glass Meridian' })).toBeVisible();
	await expect(page.locator('a.crumb-title')).toHaveCount(0);
	await expect(page.locator('.crumb-title')).toHaveText('Evil list');
	await expect(page.locator('a.context-title')).toHaveCount(0);
	await expect(page.locator('.context-title')).toHaveText('Evil list');
	await expect(page.locator('a[href^="//evil"], a[href^="https://evil"]')).toHaveCount(0);
});

test('the queue page removes the row that names the track', async ({ page }) => {
	await page.setViewportSize({ width: 1440, height: 900 });
	await signIn(page);
	await page.goto('/album/alb-1');
	await page
		.getByRole('group', { name: 'Album actions' })
		.getByRole('button', { name: 'Play', exact: true })
		.click();
	await expect(page.locator('.player .title')).toHaveText('Glass Meridian');
	await page.goto('/queue');
	await expect(page.getByRole('heading', { level: 1, name: 'Queue' })).toBeVisible();

	await page.getByRole('button', { name: 'Remove Paper Orbit from queue' }).click();
	await expect(page.locator('.page-frame p.sr-only[aria-live="polite"]')).toHaveText(
		'Removed Paper Orbit from the queue.'
	);
	await expect(page.locator('.queue-list .title')).toHaveText([
		'Low Tide Letters',
		'Meridian Reprise'
	]);
});

// Two 44 px buttons (Play on, Queue) share the right side of the top bar, so
// the centred "Playing from" line must never run under them or the close
// button, at any phone width (it did on Android).
test('the "Playing from" line never runs under the top-bar buttons', async ({ page }) => {
	await page.setViewportSize({ width: 390, height: 844 });
	await signIn(page);
	await playLongTitle(page);
	for (const width of [320, 360, 390, 412, 599]) {
		await page.setViewportSize({ width, height: 800 });
		await settleLayout(page);
		const boxes = await page.evaluate(() => {
			const rect = (selector: string) => {
				const el = document.querySelector(selector);
				const r = el?.getBoundingClientRect();
				return r ? { left: r.left, right: r.right, width: r.width } : null;
			};
			const actions = document.querySelector('.top-actions')!;
			const buttons = Array.from(actions.querySelectorAll('a, button'))
				.filter((el) => el.getClientRects().length > 0)
				.map((el) => el.getBoundingClientRect());
			return {
				close: rect('.top .close'),
				center: rect('.top-center'),
				crumb: rect('.crumb'),
				actionsLeft: Math.min(...buttons.map((b) => b.left)),
				visibleButtons: buttons.length,
				viewport: window.innerWidth
			};
		});
		expect(boxes.visibleButtons, `${width}px buttons`).toBeGreaterThanOrEqual(2);
		expect(boxes.center!.left, `${width}px clear of close`).toBeGreaterThanOrEqual(boxes.close!.right - 0.5);
		expect(boxes.center!.right, `${width}px clear of the buttons`).toBeLessThanOrEqual(boxes.actionsLeft + 0.5);
		expect(boxes.crumb!.right, `${width}px line clear of the buttons`).toBeLessThanOrEqual(boxes.actionsLeft + 0.5);
		// Centred on the screen, not nudged by the buttons.
		const centre = (boxes.center!.left + boxes.center!.right) / 2;
		expect(Math.abs(centre - boxes.viewport / 2), `${width}px centred`).toBeLessThanOrEqual(1);
	}
});
