import { expect, test, type Locator, type Page } from '@playwright/test';
import { e2ePassword, e2eUsername } from './e2e-env.ts';

/**
 * Page-level consistency for Home, Search, Library, Songs, Liked, Album,
 * Artist and Genre: one row geometry, readable titles at 320 px, complete
 * Library tabs, 44 px targets, shared headers and the right "Playing from".
 */

async function signIn(page: Page): Promise<void> {
	await page.goto('/setup');
	await page.getByLabel('Username').fill(e2eUsername);
	await page.getByLabel('Password').fill(e2ePassword);
	await page.getByRole('button', { name: 'Sign in' }).click();
	await page.waitForURL('/');
	await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
}

async function settle(page: Page): Promise<void> {
	await page.evaluate(
		() =>
			new Promise<void>((resolve) => {
				requestAnimationFrame(() => requestAnimationFrame(() => resolve()));
			})
	);
}

/**
 * The height a pointer can actually hit: the element's own box plus however far
 * above and below it `elementFromPoint` still resolves to the element. Small
 * text controls use a pseudo-element or padding to reach 44 px.
 */
// Chips are 32 px with a 6 px pseudo-element above and below (44 px). Fractional
// layout positions snap pseudo-elements to whole pixels, so a probe can read one
// pixel short; 43 is the floor the test accepts for "44 px".
const HIT_MIN = 43;

async function hitHeight(locator: Locator): Promise<number> {
	// A full page load shows the one splash for a moment; it would catch the probe.
	await locator.page().locator('#music-boot').waitFor({ state: 'detached' });
	return locator.evaluate((element) => {
		// Centre it so the fixed bars never cover the area being probed.
		element.scrollIntoView({ block: 'center' });
		const rect = element.getBoundingClientRect();
		const x = rect.left + rect.width / 2;
		const inside = (y: number) => {
			const hit = document.elementFromPoint(x, y);
			return hit !== null && (hit === element || element.contains(hit));
		};
		let up = 0;
		while (up < 30 && inside(rect.top - up - 0.5)) up += 1;
		let down = 0;
		while (down < 30 && inside(rect.bottom + down + 0.5)) down += 1;
		return rect.height + up + down;
	});
}

test.describe('library and detail pages', () => {
	test('Songs and Liked Songs name themselves in Playing from', async ({ page }) => {
		await page.setViewportSize({ width: 1280, height: 800 });
		await signIn(page);

		// Make sure Liked Songs has something to play.
		await page.goto('/album/alb-1');
		const heart = page.locator('.track-row', { hasText: 'Glass Meridian' }).locator('.heart');
		if ((await heart.getAttribute('aria-pressed')) !== 'true') {
			await heart.click();
			await expect(heart).toHaveAttribute('aria-pressed', 'true');
		}

		const cases = [
			{ path: '/library/songs', title: 'Songs', href: '/library/songs' },
			{ path: '/library/liked', title: 'Liked Songs', href: '/library/liked' }
		];
		for (const { path, title, href } of cases) {
			await page.goto(path);
			await expect(page.locator('.track-row').first()).toBeVisible();
			await page.locator('.track-row .row-play').first().click();
			await expect(page.locator('.player .title')).not.toHaveText('Nothing playing');
			await page.goto('/now-playing');
			const crumb = page.locator('.np-context .context-title');
			await expect(crumb).toHaveText(title);
			await expect(crumb).toHaveAttribute('href', href);
		}
	});

	test('Play and Shuffle sit in one action row on every collection', async ({ page }) => {
		await page.setViewportSize({ width: 390, height: 844 });
		await signIn(page);
		for (const path of ['/album/alb-1', '/artist/art-1', '/genre/gen-1', '/library/liked']) {
			await page.goto(path);
			const group = page.locator('.collection-actions');
			await expect(group, path).toBeVisible();
			const play = group.getByRole('button', { name: 'Play', exact: true });
			const shuffle = group.getByRole('button', { name: 'Shuffle', exact: true });
			await expect(play, path).toBeVisible();
			await expect(shuffle, path).toBeVisible();
			const [playBox, shuffleBox] = [await play.boundingBox(), await shuffle.boundingBox()];
			expect(playBox!.height, `${path} play target`).toBeGreaterThanOrEqual(44);
			expect(shuffleBox!.height, `${path} shuffle target`).toBeGreaterThanOrEqual(44);
			// Same row, 8 px apart.
			expect(Math.abs(playBox!.y - shuffleBox!.y), `${path} one row`).toBeLessThan(2);
			expect(shuffleBox!.x - (playBox!.x + playBox!.width), `${path} gap`).toBeCloseTo(8, 0);
		}

		await page.goto('/album/alb-1');
		await page.locator('.collection-actions').getByRole('button', { name: 'Shuffle' }).click();
		await expect(page.locator('.player .title')).not.toHaveText('Nothing playing');
		await expect(page.getByRole('button', { name: /^Shuffle/ }).first()).toBeVisible();
	});

	test('detail pages keep their header and a back link when the item is missing', async ({
		page
	}) => {
		await page.setViewportSize({ width: 390, height: 844 });
		await signIn(page);
		const cases = [
			{ path: '/album/not-an-album', h1: 'Album', back: 'Albums', title: 'Album not found' },
			{ path: '/artist/not-an-artist', h1: 'Artist', back: 'Artists', title: 'Artist not found' },
			{ path: '/genre/not-a-genre', h1: 'Genre', back: 'Genres', title: 'Genre not found' }
		];
		for (const { path, h1, back, title } of cases) {
			await page.goto(path);
			await expect(page.getByRole('heading', { level: 1, name: h1 })).toBeVisible();
			const link = page.locator('.back-link');
			await expect(link).toContainText(back);
			expect((await link.boundingBox())!.height, `${path} back link`).toBeGreaterThanOrEqual(44);
			await expect(page.getByRole('heading', { name: title })).toBeVisible();
		}
	});

	test('track rows share one geometry on Songs and Search, and the title stays readable at 320', async ({
		page
	}) => {
		await signIn(page);
		for (const width of [390, 360, 320]) {
			await page.setViewportSize({ width, height: 800 });
			await page.goto('/library/songs');
			const songRow = page.locator('.track-row').first();
			await expect(songRow).toBeVisible();
			await settle(page);
			const song = await songRow.evaluate((row) => {
				const rect = row.getBoundingClientRect();
				const main = row.querySelector('.main')!.getBoundingClientRect();
				const h1 = document.querySelector('h1')!.getBoundingClientRect();
				return { left: rect.left, height: rect.height, title: main.width, h1: h1.left };
			});
			await page.goto('/search?q=brine%20bloom&type=songs');
			const searchRow = page.locator('.track-row').first();
			await expect(searchRow).toBeVisible();
			await settle(page);
			const search = await searchRow.evaluate((row) => {
				const rect = row.getBoundingClientRect();
				const main = row.querySelector('.main')!.getBoundingClientRect();
				return { height: rect.height, title: main.width };
			});

			expect(Math.round(song.height), `${width}px songs row height`).toBeGreaterThanOrEqual(64);
			expect(search.height, `${width}px search row height`).toBeCloseTo(song.height, 0);
			expect(search.title, `${width}px same title width`).toBeCloseTo(song.title, 0);
			// The list sits on the page gutter, not on a 10 px override.
			expect(song.left, `${width}px list edge`).toBeCloseTo(song.h1, 0);
			// At 320 Like moves into the row menu, which gives the title its width back.
			const minimum = width >= 390 ? 160 : width >= 360 ? 130 : 150;
			expect(song.title, `${width}px readable title`).toBeGreaterThanOrEqual(minimum);
		}
	});

	test('album rows keep their duration on a 390 phone and drop it before squeezing the title at 320', async ({
		page
	}) => {
		await signIn(page);
		await page.setViewportSize({ width: 390, height: 844 });
		await page.goto('/album/alb-1');
		const row = page.locator('.track-row').first();
		await expect(row.locator('.duration')).toBeVisible();
		await expect(row.locator('.index')).toBeVisible();
		await page.setViewportSize({ width: 320, height: 568 });
		await settle(page);
		await expect(row.locator('.duration')).toBeHidden();
		const title = await row.locator('.main').boundingBox();
		expect(title!.width).toBeGreaterThanOrEqual(110);
		// Phones have no separate play glyph column: the title is the play target.
		await expect(row.locator('.row-play svg')).toBeHidden();
		expect((await row.locator('.row-play').boundingBox())!.height).toBeGreaterThanOrEqual(44);
	});

	test('Library tabs keep the current tab fully visible and the first tabs reachable', async ({
		page
	}) => {
		await signIn(page);
		for (const width of [390, 360, 320]) {
			await page.setViewportSize({ width, height: 800 });
			for (const [path, label] of [
				['/library/albums', 'Albums'],
				['/library/artists', 'Artists'],
				['/library/genres', 'Genres'],
				['/library/songs', 'Songs'],
				['/library/playlists', 'Playlists']
			]) {
				await page.goto(path);
				await expect(page.getByRole('heading', { level: 1 })).toBeVisible();
				await settle(page);
				const rail = page.locator('.library-nav .rail');
				const tab = page.locator('.library-nav').getByRole('link', { name: label, exact: true });
				const [railBox, tabBox] = [await rail.boundingBox(), await tab.boundingBox()];
				expect(tabBox!.x, `${width}px ${label} starts inside`).toBeGreaterThanOrEqual(railBox!.x - 1);
				expect(
					tabBox!.x + tabBox!.width,
					`${width}px ${label} ends inside`
				).toBeLessThanOrEqual(railBox!.x + railBox!.width + 1);
				expect(tabBox!.height).toBeGreaterThanOrEqual(44);
			}
			// The first tab is never scrolled out of reach on its own page.
			await page.goto('/library/albums');
			await settle(page);
			expect(await page.locator('.library-nav .rail').evaluate((rail) => rail.scrollLeft)).toBe(0);
		}
	});

	test('Search shows a no-results message once, in the shared empty state', async ({ page }) => {
		await page.setViewportSize({ width: 390, height: 844 });
		await signIn(page);
		for (const url of ['/search?q=zzzzzz', '/search?q=zzzzzz&type=songs', '/search?q=zzzzzz&type=albums']) {
			await page.goto(url);
			await expect(page.locator('.empty-state')).toHaveCount(1);
			await expect(page.locator('.empty-state')).toContainText('Nothing matches “zzzzzz”.');
			// The live status stays for screen readers but prints nothing a second time.
			await expect(page.locator('.status')).toHaveClass(/sr-only/);
			await expect(
				page.locator('.empty-state').getByRole('button', { name: 'Clear search' })
			).toBeVisible();
		}
		await page.goto('/search');
		await expect(page.locator('.empty-state')).toContainText('Search your library');
	});

	test('standalone small links and chips reach a 44 px hit area', async ({ page }) => {
		await page.setViewportSize({ width: 390, height: 844 });
		await signIn(page);
		await page.goto('/');
		await expect(page.getByRole('heading', { level: 2, name: 'Recently added' })).toBeVisible();
		await settle(page);
		expect(await hitHeight(page.getByRole('link', { name: 'See all' }).first())).toBeGreaterThanOrEqual(HIT_MIN);
		expect(await hitHeight(page.getByText('Why this?').first())).toBeGreaterThanOrEqual(HIT_MIN);
		expect(await hitHeight(page.getByRole('link', { name: 'All albums' }))).toBeGreaterThanOrEqual(HIT_MIN);

		await page.goto('/album/alb-1');
		expect(await hitHeight(page.locator('.genres .chip').first())).toBeGreaterThanOrEqual(HIT_MIN);
		expect(await hitHeight(page.locator('.artist'))).toBeGreaterThanOrEqual(HIT_MIN);
		await page.goto('/artist/art-1');
		expect(await hitHeight(page.locator('.genres .chip').first())).toBeGreaterThanOrEqual(HIT_MIN);
		expect(await hitHeight(page.locator('.back-link'))).toBeGreaterThanOrEqual(HIT_MIN);

		await page.goto('/search?q=glass');
		expect(await hitHeight(page.getByRole('link', { name: 'See all' }).first())).toBeGreaterThanOrEqual(HIT_MIN);
		await page.goto('/search');
		await page.getByLabel('Search your library').fill('copper');
		await expect(page).toHaveURL(/q=copper/);
		await page.goto('/search');
		const recent = page.locator('.recent .chip').first();
		await expect(recent).toBeVisible();
		expect(await hitHeight(recent)).toBeGreaterThanOrEqual(HIT_MIN);
	});

	test('library grids keep comfortable cards as the screen grows', async ({ page }) => {
		await signIn(page);
		for (const [width, minimum] of [
			[390, 150],
			[768, 160],
			[1024, 160],
			[1440, 160]
		] as const) {
			await page.setViewportSize({ width, height: 900 });
			await page.goto('/library/albums');
			await expect(page.locator('.album-card').first()).toBeVisible();
			await settle(page);
			const card = await page.locator('.album-card').first().boundingBox();
			expect(card!.width, `${width}px card`).toBeGreaterThanOrEqual(minimum);
		}
	});

	test('Home reserves its hero text and keeps the first shelf in view at 1024 x 600', async ({
		page
	}) => {
		await page.setViewportSize({ width: 1024, height: 600 });
		await signIn(page);
		await expect(page.locator('.hero-text')).toBeVisible();
		const first = await page.locator('.shelf').first().boundingBox();
		const player = await page.locator('.player').boundingBox();
		expect(first).not.toBeNull();
		// The first shelf heading is above the player bar on the first screen.
		expect(first!.y + 60).toBeLessThan(player!.y);
		const heights = await page.locator('.hero-text').evaluate((element) => {
			const reserved = element.getBoundingClientRect().height;
			return { reserved, line: element.querySelector('.hero-line')!.getBoundingClientRect().height };
		});
		expect(heights.reserved).toBeGreaterThanOrEqual(heights.line);
	});
});

test.describe('narrow and large-text rows', () => {
	/** The title column and the controls of the first row of a list. */
	async function rowMetrics(page: Page, rowSelector: string) {
		const row = page.locator(rowSelector).first();
		await expect(row).toBeVisible();
		await settle(page);
		return row.evaluate((element) => {
			const box = (selector: string) => {
				const target = element.querySelector<HTMLElement>(selector);
				if (!target || getComputedStyle(target).display === 'none') return null;
				const rect = target.getBoundingClientRect();
				return { width: rect.width, height: rect.height, left: rect.left, right: rect.right };
			};
			const rowRect = element.getBoundingClientRect();
			return {
				row: { left: rowRect.left, right: rowRect.right },
				title: box('.main, .copy'),
				heart: box('.heart'),
				menu: box('.track-menu summary, .row-actions .remove'),
				play: box('.row-play, .row-hit, .play-row'),
				art: box('.thumb, .art')
			};
		});
	}

	/** Creates a playlist through the API (the fixture starts with none) and returns its route. */
	async function playlistPath(page: Page): Promise<string> {
		const status = await page.evaluate(async () => {
			const state = await (await fetch('/api/v1/auth/state')).json();
			const response = await fetch('/api/v1/playlists', {
				method: 'POST',
				headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': state.csrfToken },
				body: JSON.stringify({
					name: 'Narrow rows',
					trackIds: ['trk-101', 'trk-102', 'trk-105'],
					isPublic: false
				})
			});
			return response.status;
		});
		expect(status).toBe(201);
		await page.goto('/library/playlists');
		const link = page.locator('.playlist-card').first();
		await expect(link).toBeVisible();
		return (await link.getAttribute('href'))!;
	}

	test('every row type keeps a readable title column at 320 px with 200% text', async ({
		page
	}) => {
		await signIn(page);
		await page.setViewportSize({ width: 320, height: 568 });
		const playlist = await playlistPath(page);
		// Something to show in the Queue page.
		await page.goto('/album/alb-1');
		await page.locator('.collection-actions').getByRole('button', { name: 'Play', exact: true }).click();
		await expect(page.locator('.player .title')).not.toHaveText('Nothing playing');

		const rows = [
			{ path: '/library/songs', row: '.track-row' },
			{ path: '/search?q=glass&type=songs', row: '.track-row' },
			{ path: '/album/alb-1', row: '.track-row' },
			{ path: '/library/liked', row: '.track-row' },
			{ path: playlist, row: '.playlist-row' },
			{ path: '/queue', row: '.queue-list li' }
		];
		for (const { path, row } of rows) {
			await page.goto(path);
			await page.addStyleTag({ content: 'html{font-size:200% !important}' });
			if (path === '/library/liked') {
				// Liked Songs needs at least one liked track.
				if ((await page.locator('.track-row').count()) === 0) continue;
			}
			const m = await rowMetrics(page, row);
			// The title column is at least 136 px
			// (it was 44-88 px before), the art and Like are gone, and More keeps 44 px.
			expect(m.title!.width, `${path} title column`).toBeGreaterThanOrEqual(136);
			expect(m.heart, `${path} Like moved into the menu`).toBeNull();
			expect(m.art, `${path} art yields at 200% text`).toBeNull();
			if (m.menu) expect(m.menu.height, `${path} More target`).toBeGreaterThanOrEqual(44);
			expect(m.play!.height, `${path} play target`).toBeGreaterThanOrEqual(44);
			expect(
				await page.evaluate(
					() => document.documentElement.scrollWidth - document.documentElement.clientWidth
				),
				`${path} overflow`
			).toBeLessThanOrEqual(0);
		}
	});

	test('Like moves into the row menu at 320 px and large text, and stays on 390 px', async ({
		page
	}) => {
		await signIn(page);
		const likeItem = page.getByRole('menuitem', { name: /Liked Songs/ });
		for (const { width, scale, inRow } of [
			{ width: 390, scale: 100, inRow: true },
			{ width: 360, scale: 100, inRow: true },
			{ width: 320, scale: 100, inRow: false },
			{ width: 390, scale: 150, inRow: false }
		]) {
			await page.setViewportSize({ width, height: 800 });
			await page.goto('/library/songs');
			await page.addStyleTag({ content: `html{font-size:${scale}% !important}` });
			const row = page.locator('.track-row').first();
			await expect(row).toBeVisible();
			await settle(page);
			const label = `${width}px ${scale}%`;
			if (inRow) await expect(row.locator('.heart'), label).toBeVisible();
			else await expect(row.locator('.heart'), label).toBeHidden();
			await row.locator('.track-menu summary').click();
			if (inRow) await expect(likeItem, label).toHaveCount(0);
			else await expect(likeItem, label).toBeVisible();
			await page.keyboard.press('Escape');
		}
	});

	test('Songs, Album and Playlist rows share the 320 px steps with the art kept at 100% text', async ({
		page
	}) => {
		await signIn(page);
		await page.setViewportSize({ width: 320, height: 568 });
		const playlist = await playlistPath(page);
		const widths: number[] = [];
		for (const [path, row] of [
			['/library/songs', '.track-row'],
			[playlist, '.playlist-row']
		]) {
			await page.goto(path);
			const m = await rowMetrics(page, row);
			expect(m.art, `${path} keeps its 32 px art`).not.toBeNull();
			expect(Math.round(m.art!.width), `${path} art`).toBe(32);
			widths.push(m.title!.width);
		}
		// Same list width, same steps: the title columns agree within a few pixels.
		expect(Math.abs(widths[0] - widths[1])).toBeLessThanOrEqual(12);
	});
});

test.describe('integration rules', () => {
	test('Library pages put the header before the tabs in DOM order', async ({ page }) => {
		await page.setViewportSize({ width: 390, height: 844 });
		await signIn(page);
		for (const path of [
			'/library/albums',
			'/library/artists',
			'/library/genres',
			'/library/songs',
			'/library/playlists',
			'/library/liked',
			'/library/downloads'
		]) {
			await page.goto(path);
			await expect(page.locator('.library-nav')).toBeVisible();
			const order = await page.evaluate(() => {
				const heading = document.querySelector('main h1');
				const tabs = document.querySelector('.library-nav');
				if (!heading || !tabs) return null;
				const before = heading.compareDocumentPosition(tabs) & Node.DOCUMENT_POSITION_FOLLOWING;
				const h = heading.getBoundingClientRect();
				const t = tabs.getBoundingClientRect();
				return { domHeaderFirst: before !== 0, visualHeaderFirst: h.top < t.top };
			});
			expect(order, path).toEqual({ domHeaderFirst: true, visualHeaderFirst: true });
		}
		// The Albums sort control is reached before the tabs from the keyboard.
		await page.goto('/library/albums');
		await expect(page.locator('main select')).toBeAttached();
		const sortFirst = await page.evaluate(() => {
			const sort = document.querySelector('main select');
			const tabs = document.querySelector('.library-nav');
			if (!sort || !tabs) return null;
			return (sort.compareDocumentPosition(tabs) & Node.DOCUMENT_POSITION_FOLLOWING) !== 0;
		});
		expect(sortFirst).toBe(true);
	});

	test('track rows add the album from 1024 px for Songs and Playlist alike', async ({ page }) => {
		await signIn(page);
		for (const [width, shown] of [
			[599, false],
			[768, false],
			[1023, false],
			[1024, true]
		] as const) {
			await page.setViewportSize({ width, height: 900 });
			await page.goto('/library/songs');
			await expect(page.locator('.track-row').first()).toBeVisible();
			const album = page.locator('.track-row .album').first();
			if (shown) await expect(album, `${width}px`).toBeVisible();
			else await expect(album, `${width}px`).toBeHidden();
		}
	});

	test('Library header actions share one slot and wrapping rule on every page', async ({
		page
	}) => {
		await signIn(page);
		// Albums and Playlists both put their actions (sort; sort and New playlist) in
		// the same right-aligned slot beside the title, whatever the phone width.
		for (const width of [320, 390]) {
			await page.setViewportSize({ width, height: 800 });
			for (const path of ['/library/albums', '/library/playlists']) {
				await page.goto(path);
				await expect(page.locator('.page-head .page-header__actions')).toBeVisible();
				await settle(page);
				const m = await page.evaluate(() => {
					const heading = document.querySelector('.page-head h1')!.getBoundingClientRect();
					const slot = document.querySelector('.page-head .page-header__actions')!.getBoundingClientRect();
					const head = document.querySelector('.page-head')!.getBoundingClientRect();
					const controls = [...document.querySelectorAll<HTMLElement>('.page-head .page-header__actions :is(button, select)')]
						.map((element) => element.getBoundingClientRect())
						.filter((rect) => rect.width > 0);
					return {
						sameRow: slot.top < heading.bottom,
						slotRight: slot.right,
						headRight: head.right,
						slotHeight: slot.height,
						smallest: Math.min(...controls.map((rect) => Math.min(rect.width, rect.height)))
					};
				});
				expect(m.sameRow, `${width}px ${path} actions sit beside the title`).toBe(true);
				expect(Math.abs(m.slotRight - m.headRight), `${width}px ${path} right edge`).toBeLessThanOrEqual(1);
				expect(m.slotHeight, `${width}px ${path} slot is one 44 px row`).toBeLessThanOrEqual(46);
				expect(m.smallest, `${width}px ${path} targets`).toBeGreaterThanOrEqual(43);
			}
		}
		// The two wrap together under the title when large text leaves it no room.
		await page.setViewportSize({ width: 320, height: 568 });
		for (const path of ['/library/albums', '/library/playlists']) {
			await page.goto(path);
			await expect(page.locator('.page-head .page-header__actions')).toBeVisible();
			await page.addStyleTag({ content: 'html{font-size:200% !important}' });
			await settle(page);
			const below = await page.evaluate(() => {
				const heading = document.querySelector('.page-head h1')!.getBoundingClientRect();
				const slot = document.querySelector('.page-head .page-header__actions')!.getBoundingClientRect();
				return slot.top >= heading.bottom - 1;
			});
			expect(below, `${path} wraps under the title at 200% text`).toBe(true);
		}
		await page.goto('/library/playlists');
		await expect(page.getByRole('button', { name: 'New playlist' })).toBeVisible();
	});

	test('type and spacing tokens are rem and fixed chrome stays px', async ({ page }) => {
		await page.setViewportSize({ width: 320, height: 568 });
		await signIn(page);
		const sizes = async () =>
			page.evaluate(() => {
				const root = document.documentElement;
				const probe = document.createElement('div');
				document.body.append(probe);
				const read = (token: string) => {
					probe.style.width = `var(${token})`;
					return probe.getBoundingClientRect().width;
				};
				const result = {
					h1: read('--text-h1'),
					body: read('--text-body'),
					space4: read('--space-4'),
					tabs: read('--tabs'),
					control: read('--control')
				};
				probe.remove();
				void root;
				return result;
			});
		const normal = await sizes();
		await page.addStyleTag({ content: 'html{font-size:200% !important}' });
		const large = await sizes();
		expect(large.h1).toBeCloseTo(normal.h1 * 2, 0);
		expect(large.body).toBeCloseTo(normal.body * 2, 0);
		expect(large.space4).toBeCloseTo(normal.space4 * 2, 0);
		expect(large.tabs).toBe(normal.tabs);
		expect(large.control).toBe(normal.control);
		expect(
			await page.evaluate(
				() => document.documentElement.scrollWidth - document.documentElement.clientWidth
			)
		).toBeLessThanOrEqual(0);
	});
});
