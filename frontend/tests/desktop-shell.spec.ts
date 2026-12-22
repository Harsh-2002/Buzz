import { expect, test, type Page } from '@playwright/test';
import { e2ePassword, e2eUsername, isComposed } from './e2e-env.ts';

async function signIn(page: Page): Promise<void> {
	await page.goto('/setup');
	await page.getByLabel('Username').fill(e2eUsername);
	await page.getByLabel('Password').fill(e2ePassword);
	await page.getByRole('button', { name: 'Sign in' }).click();
	await page.waitForURL('/');
	await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
}

async function createPlaylist(page: Page, name: string): Promise<void> {
	const result = await page.evaluate(async (playlistName) => {
		const state = await (await fetch('/api/v1/auth/state')).json();
		const response = await fetch('/api/v1/playlists', {
			method: 'POST',
			headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': state.csrfToken },
			body: JSON.stringify({ name: playlistName, trackIds: [] })
		});
		return response.status;
	}, name);
	expect(result).toBe(201);
}

test.describe('desktop sidebar', () => {
	test.use({ viewport: { width: 1440, height: 900 } });

	test('keeps a full-height sidebar, persists collapse, and returns focus', async ({ page }) => {
		await signIn(page);

		const nav = page.locator('nav.app-nav');
		const player = page.locator('.player');
		const main = page.locator('main');
		const navBox = await nav.boundingBox();
		const playerBox = await player.boundingBox();
		expect(Math.round(navBox!.width)).toBe(232);
		expect(Math.round(navBox!.x)).toBe(0);
		expect(Math.round(navBox!.y + navBox!.height)).toBe(Math.round(playerBox!.y));
		expect(
			Math.round(parseFloat(await main.evaluate((element) => getComputedStyle(element).marginLeft)))
		).toBe(232);

		await expect(nav.getByText('Buzz', { exact: true })).toBeVisible();
		// Expanded header: official logo mark + wordmark, as a quiet Home link.
		const brand = nav.locator('.desktop-head a.brand');
		await expect(brand).toHaveAttribute('href', '/');
		await expect(brand).toHaveAttribute('aria-label', 'Buzz, Home');
		const brandLogo = brand.locator('svg[data-app-logo]');
		await expect(brandLogo).toBeVisible();
		expect(Math.round((await brandLogo.boundingBox())!.width)).toBe(28);
		expect(Math.round((await brandLogo.boundingBox())!.height)).toBe(28);
		expect(
			await brandLogo.locator('path').evaluate((path) => path.getAttribute('d')?.startsWith('M 159.9 143.8'))
		).toBe(true);
		await expect(nav.getByText('M', { exact: true })).toHaveCount(0);
		// One Search entry: the menu item. No second search field above the menu.
		await expect(nav.locator('.search-field')).toHaveCount(0);
		await expect(nav.locator('.nav-list').getByRole('link', { name: 'Search', exact: true })).toHaveCount(1);
		// Desktop (>=1024) upper menu is Home, Search, Library only; Settings
		// is the account-row link in the footer, not a fourth nav item.
		await expect(nav.locator('.nav-list a:visible')).toHaveCount(3);
		await expect(nav.locator('.nav-list a[href="/settings"]')).toBeHidden();
		await expect(nav.locator('.sidebar-foot a.account')).toHaveAttribute('aria-label', 'Settings');
		await expect(nav.locator('.sidebar-foot a.account')).toHaveAttribute('title', 'Settings');
		await expect(nav.getByRole('button', { name: 'New playlist' })).toBeVisible();
		await expect(nav.locator('a.liked')).toBeVisible();
		// Liked Songs reads like a playlist row: heart, title, song count.
		await expect(nav.locator('a.liked .liked-title')).toHaveText('Liked Songs');
		await expect(nav.locator('a.liked .liked-sub')).toHaveText(/^\d+ songs?$/);
		await expect(nav.getByText('Auto playlist')).toHaveCount(0);
		await expect(nav.locator('nav[aria-label="Playlists"]')).toBeAttached();
		await expect(nav.getByRole('link', { name: 'Settings', exact: true })).toBeVisible();
		await expect(nav.locator('.sidebar-foot a.account .name')).toHaveText('Demo A');

		await nav.locator('.nav-list').getByRole('link', { name: 'Search', exact: true }).click();
		await page.waitForURL('/search');
		// Opening Search never focuses the field; a tap or click puts the caret there.
		await expect(page.getByLabel('Search your library')).not.toBeFocused();
		await page.getByRole('link', { name: 'Home', exact: true }).click();
		await page.waitForURL('/');

		const collapse = nav.locator('.collapse');
		await expect(collapse).toHaveAttribute('aria-label', 'Collapse sidebar');
		await collapse.click();
		await expect(nav).toHaveCSS('width', '72px');
		await expect(collapse).toBeFocused();
		await expect(collapse).toHaveAttribute('aria-label', 'Expand sidebar');
		await expect(nav.getByRole('button', { name: 'Expand sidebar' })).toHaveAttribute(
			'aria-expanded',
			'false'
		);
		expect(await page.evaluate(() => localStorage.getItem('music.sidebar.collapsed'))).toBe('1');
		await expect
			.poll(async () =>
				Math.round(
					parseFloat(await main.evaluate((element) => getComputedStyle(element).marginLeft))
				)
			)
			.toBe(72);
		expect(
			Math.round((await nav.getByRole('link', { name: 'Home', exact: true }).boundingBox())!.width)
		).toBeGreaterThanOrEqual(44);
		// Collapsed rail: still three upper items, and the avatar-only account
		// control at the foot is the 44px Settings link.
		await expect(nav.locator('.nav-list a:visible')).toHaveCount(3);
		await expect(nav.locator('.nav-list a[href="/settings"]')).toBeHidden();
		const railAccount = nav.locator('.sidebar-foot a.account');
		await expect(railAccount).toHaveAttribute('aria-label', 'Settings');
		await expect(railAccount).toHaveAttribute('title', 'Settings');
		const railAccountBox = await railAccount.boundingBox();
		expect(Math.round(railAccountBox!.width)).toBe(44);
		expect(Math.round(railAccountBox!.height)).toBe(44);
		await expect(railAccount.locator('.avatar')).toBeVisible();
		await expect(railAccount.locator('.name')).toBeHidden();
		// Collapsed header: the logo alone (same mark, no letter M, no wordmark).
		const collapsedBrand = nav.locator('.desktop-head a.brand');
		const collapsedLogo = collapsedBrand.locator('svg[data-app-logo]');
		await expect(collapsedLogo).toBeVisible();
		expect(Math.round((await collapsedLogo.boundingBox())!.width)).toBe(28);
		await expect(collapsedBrand.locator('.brand-word')).toBeHidden();
		await expect(nav.getByText('M', { exact: true })).toHaveCount(0);
		await expect(collapsedBrand).toHaveAttribute('href', '/');
		expect(Math.round((await collapsedBrand.boundingBox())!.height)).toBe(44);

		await page.reload();
		await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
		await expect(nav).toHaveCSS('width', '72px');
		const expand = nav.getByRole('button', { name: 'Expand sidebar' });
		await expect(expand).toBeVisible();
		await expand.click();
		await expect(nav).toHaveCSS('width', '232px');
		expect(await page.evaluate(() => localStorage.getItem('music.sidebar.collapsed'))).toBe('0');
	});

	test('desktop Settings is only the account row, expanded and collapsed', async ({ page }) => {
		await signIn(page);
		const nav = page.locator('nav.app-nav');
		const account = nav.locator('.sidebar-foot a.account');

		await expect(nav.locator('.nav-list a:visible')).toHaveCount(3);
		for (const label of ['Home', 'Search', 'Library']) {
			await expect(nav.locator('.nav-list').getByRole('link', { name: label, exact: true })).toBeVisible();
		}
		await expect(nav.locator('.nav-list a[href="/settings"]')).toBeHidden();
		await expect(account).toHaveAttribute('aria-label', 'Settings');
		await expect(account).toHaveAttribute('title', 'Settings');
		await expect(account).toHaveAttribute('href', '/settings#account');
		expect(Math.round((await account.boundingBox())!.height)).toBe(44);
		await expect(account.locator('.name')).toHaveText('Demo A');
		await expect(account.locator('.gear')).toBeVisible();

		await account.click();
		await page.waitForURL(/\/settings#account$/);
		await expect(page.getByRole('heading', { level: 1, name: 'Settings' })).toBeVisible();
		await expect(account).toHaveAttribute('aria-current', 'page');
		await expect(nav.locator('.nav-list a[aria-current="page"]')).toHaveCount(0);
		// Quiet tint only: a fill, no edge bar pseudo-elements.
		expect(await account.evaluate((element) => getComputedStyle(element).backgroundColor)).not.toBe(
			'rgba(0, 0, 0, 0)'
		);
		expect(
			await account.evaluate((element) => ({
				before: getComputedStyle(element, '::before').content,
				after: getComputedStyle(element, '::after').content
			}))
		).toEqual({ before: 'none', after: 'none' });

		// Collapsed from Settings, then from Home the avatar reaches Settings.
		await nav.locator('.collapse').click();
		await expect(nav).toHaveCSS('width', '72px');
		await expect(account).toHaveAttribute('aria-current', 'page');
		await page.goto('/');
		await expect(account).not.toHaveAttribute('aria-current', 'page');
		const collapsedBox = await account.boundingBox();
		expect(Math.round(collapsedBox!.width)).toBe(44);
		expect(Math.round(collapsedBox!.height)).toBe(44);
		await account.click();
		await page.waitForURL(/\/settings#account$/);
		await expect(page.getByRole('heading', { level: 1, name: 'Settings' })).toBeVisible();
		await expect(account).toHaveAttribute('aria-current', 'page');
	});

	test('sidebar brand is the official logo, aligned and steady across collapse', async ({ page }) => {
		await signIn(page);
		const nav = page.locator('nav.app-nav');
		const brand = nav.locator('.desktop-head a.brand');
		const logo = brand.locator('svg[data-app-logo]');

		await expect(brand).toHaveAttribute('aria-label', 'Buzz, Home');
		await expect(brand.locator('.brand-word')).toHaveText('Buzz');
		const expandedLogo = await logo.boundingBox();
		expect(Math.round(expandedLogo!.width)).toBe(28);
		expect(Math.round(expandedLogo!.height)).toBe(28);
		// The mark's left edge aligns with the desktop nav icons' left edge.
		const homeIcon = await nav
			.locator('.nav-list a[href="/"] svg.desktop-icon')
			.boundingBox();
		expect(Math.abs(homeIcon!.x - expandedLogo!.x)).toBeLessThanOrEqual(1.5);
		// Tile and glyph use the palette tokens (no hard-coded colours).
		expect(
			await logo.locator('rect').evaluate((rect) => getComputedStyle(rect).fill)
		).toBe(await page.evaluate(() => {
			const probe = document.createElement('span');
			probe.style.color = 'var(--accent)';
			document.body.append(probe);
			const value = getComputedStyle(probe).color;
			probe.remove();
			return value;
		}));

		await page.goto('/library/albums');
		await expect(page.getByRole('heading', { level: 1, name: 'Albums' })).toBeVisible();
		await brand.click();
		await page.waitForURL('/');
		await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();

		await nav.locator('.collapse').click();
		await expect(nav).toHaveCSS('width', '72px');
		await page.waitForTimeout(300);
		const collapsedLogo = await logo.boundingBox();
		expect(Math.round(collapsedLogo!.width)).toBe(28);
		// No jump: same x and size, only the wordmark folded away.
		expect(Math.abs(collapsedLogo!.x - expandedLogo!.x)).toBeLessThanOrEqual(1.5);
		await expect(brand.locator('.brand-word')).toBeHidden();
		await expect(brand.locator('.brand-word')).toHaveText('Buzz');
		// The collapsed logo still links Home.
		await page.goto('/library/albums');
		await brand.click();
		await page.waitForURL('/');
		await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
	});

	test('the sign-in mark is the same official logo', async ({ page }) => {
		await page.goto('/setup');
		const mark = page.locator('.music-mark svg[data-app-logo]');
		await expect(mark).toBeVisible();
		// The boot shell hands off with a 280 ms FLIP glide (scale included),
		// so the settled 56px size is only measurable once the glide lands.
		await expect
			.poll(async () => Math.round((await mark.boundingBox())?.width ?? 0))
			.toBe(56);
		expect(
			await mark.locator('path').evaluate((path) => path.getAttribute('d')?.startsWith('M 159.9 143.8'))
		).toBe(true);
	});

	test('skips the sidebar collapse animation for reduced motion', async ({ page }) => {
		await page.emulateMedia({ reducedMotion: 'reduce' });
		await signIn(page);
		const nav = page.locator('nav.app-nav');
		const main = page.locator('main');
		await nav.getByRole('button', { name: 'Collapse sidebar' }).click();
		await expect(nav).toHaveCSS('width', '72px');
		expect(
			await page.evaluate(() => document.documentElement.classList.contains('sidebar-animating'))
		).toBe(false);
		expect(
			parseFloat(await nav.evaluate((element) => getComputedStyle(element).transitionDuration))
		).toBeLessThanOrEqual(0.0001);
		expect(
			parseFloat(await main.evaluate((element) => getComputedStyle(element).transitionDuration))
		).toBeLessThanOrEqual(0.0001);
	});

	test('adapts the rail below 1024 and the bottom bar on phone', async ({ page }) => {
		await signIn(page);
		const nav = page.locator('nav.app-nav');
		// 1024–1151 defaults to the compact 72 px rail; the full 232 px sidebar
		// returns at 1152 unless the device saved an explicit preference.
		for (const width of [1280, 1152, 1024, 1023, 768, 600, 599, 390, 320]) {
			await page.setViewportSize({ width, height: 800 });
			const box = await nav.boundingBox();
			if (width >= 1152) expect(Math.round(box!.width)).toBe(232);
			else if (width >= 600) expect(Math.round(box!.width)).toBe(72);
			else expect(Math.round(box!.width)).toBe(width);
			expect(
				await page.evaluate(
					() => document.documentElement.scrollWidth - document.documentElement.clientWidth
				)
			).toBeLessThanOrEqual(0);
		}
	});
});

test.describe('sidebar list', () => {
	test.use({ viewport: { width: 1024, height: 600 } });
	test.beforeEach(async ({ page }) => {
		// Keep the desktop sidebar expanded at 1024 so the scrolling list and
		// footer geometry are exercised rather than the compact default rail.
		await page.addInitScript(() => localStorage.setItem('music.sidebar.collapsed', '0'));
	});

	test('scrolls playlists without moving the header or footer', async ({ page }) => {
		test.skip(isComposed, 'Playlist writes use the fixture app.');
		await signIn(page);
		for (let index = 1; index <= 8; index += 1) {
			await createPlaylist(page, `Sidebar ${String(index).padStart(2, '0')}`);
		}
		await page.reload();
		await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
		const nav = page.locator('nav.app-nav');
		const scroller = page.locator('.sidebar-scroll');
		const footer = page.locator('.sidebar-foot');
		const player = page.locator('.player');
		const scrollable = await scroller.evaluate(
			(element) => element.scrollHeight - element.clientHeight
		);
		expect(scrollable).toBeGreaterThan(0);
		const footerBefore = await footer.boundingBox();
		await scroller.evaluate((element) => element.scrollTo({ top: element.scrollHeight }));
		await page.waitForTimeout(100);
		await expect(nav.getByText('Sidebar 08')).toBeVisible();
		expect(await footer.boundingBox()).toEqual(footerBefore);
		await expect(nav.locator('.sidebar-foot a.account[aria-label="Settings"]')).toBeVisible();
		await expect(nav.locator('.sidebar-foot a.account .name')).toHaveText('Demo A');
		const footerBox = await footer.boundingBox();
		const playerBox = await player.boundingBox();
		expect(Math.round(footerBox!.y)).toBe(Math.round(playerBox!.y) - 64);
		expect(
			await page.evaluate(
				() => document.documentElement.scrollWidth - document.documentElement.clientWidth
			)
		).toBeLessThanOrEqual(0);
	});
});

test.describe('sidebar account label', () => {
	test.use({ viewport: { width: 1440, height: 900 } });

	test('an email-style name stays on one line and ellipsizes', async ({ page }) => {
		test.skip(isComposed, 'Needs the fixture long-named listener.');
		await page.goto('/setup');
		await page.getByLabel('Username').fill('demo-long');
		await page.getByLabel('Password').fill('fixture');
		await page.getByRole('button', { name: 'Sign in' }).click();
		await page.waitForURL('/');
		await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();

		const label = page.locator('.sidebar-foot .name');
		const full = await label.textContent();
		expect(full).toContain('a.very.long.household');
		const lines = await label.evaluate((element) => {
			const style = getComputedStyle(element);
			const line = parseFloat(style.lineHeight);
			return {
				rows: Math.round(element.getBoundingClientRect().height / line),
				ellipsis: style.textOverflow,
				wrap: style.whiteSpace,
				clipped: element.scrollWidth > element.clientWidth
			};
		});
		// One row, truncated with an ellipsis; never broken mid-token.
		expect(lines).toEqual({ rows: 1, ellipsis: 'ellipsis', wrap: 'nowrap', clipped: true });
		// The row names its destination for hover and assistive technology; the
		// full (ellipsized) name remains the visible text node.
		const account = page.locator('.sidebar-foot a.account');
		await expect(account).toHaveAttribute('title', 'Settings');
		await expect(account).toHaveAttribute('aria-label', 'Settings');
		await expect(account.locator('.name')).toHaveText(full!.trim());
		expect(Math.round((await account.boundingBox())!.height)).toBe(44);
	});
});

test.describe('quiet sidebar chrome', () => {
	for (const viewport of [
		{ width: 1440, height: 900 },
		{ width: 1280, height: 800 },
		{ width: 1024, height: 768 }
	] as const) {
		test(`keeps playlist controls, account row and the top edge calm at ${viewport.width}`, async ({
			page
		}) => {
			test.skip(isComposed, 'Needs the fixture playlists and a playable album.');
			await page.setViewportSize(viewport);
			// This suite pins the expanded sidebar chrome at every listed width.
			await page.addInitScript(() => localStorage.setItem('music.sidebar.collapsed', '0'));
			await signIn(page);
			await page.goto('/album/alb-1');
			await page.getByRole('group', { name: 'Album actions' }).getByRole('button', { name: 'Play', exact: true }).click();
			await expect(page.locator('.player .title')).toHaveText('Glass Meridian');
			await page.goto('/library/albums');

			const nav = page.locator('nav.app-nav');
			const create = nav.getByRole('button', { name: 'New playlist' });
			const liked = nav.locator('a.liked');
			const account = nav.locator('.sidebar-foot a.account');
			const head = nav.locator('.desktop-head');
			const createBox = await create.boundingBox();
			const likedBox = await liked.boundingBox();
			const accountBox = await account.boundingBox();
			const footBox = await nav.locator('.sidebar-foot').boundingBox();
			expect(createBox && likedBox && accountBox && footBox).toBeTruthy();

			// A normal 44 px secondary button: outlined, not a filled pill.
			expect(Math.round(createBox!.height)).toBe(44);
			const style = await create.evaluate((element) => {
				const computed = getComputedStyle(element);
				return {
					background: computed.backgroundColor,
					radius: computed.borderTopLeftRadius,
					border: computed.borderTopWidth
				};
			});
			expect(style.background).toBe('rgba(0, 0, 0, 0)');
			expect(style.radius).toBe('12px');
			expect(style.border).toBe('1px');
			// 8 px between New playlist and Liked Songs, and Liked stays a row, not a card.
			expect(Math.round(likedBox!.y - (createBox!.y + createBox!.height))).toBe(8);
			// The divider above it keeps the same 8 px, so the rhythm is even.
			const dividerBox = await nav.locator('.sidebar-pins .divider').boundingBox();
			expect(dividerBox).toBeTruthy();
			expect(Math.round(createBox!.y - (dividerBox!.y + dividerBox!.height))).toBe(8);
			expect(await liked.evaluate((element) => getComputedStyle(element).backgroundColor)).toBe(
				'rgba(0, 0, 0, 0)'
			);

			// The account row is a 44 px target with padding inside the footer.
			expect(Math.round(accountBox!.height)).toBe(44);
			expect(accountBox!.y - footBox!.y).toBeGreaterThanOrEqual(8);
			expect(footBox!.y + footBox!.height - (accountBox!.y + accountBox!.height)).toBeGreaterThanOrEqual(8);
			expect(await account.evaluate((element) => getComputedStyle(element).backgroundColor)).toBe(
				'rgba(0, 0, 0, 0)'
			);

			// The sidebar header starts 24 px below the window edge, and Now Playing's
			// top row is level with it.
			const headBox = await head.boundingBox();
			const wordmark = await nav.locator('.wordmark').boundingBox();
			expect(Math.round(headBox!.y + 24)).toBe(24);
			await page.locator('.player .meta').click();
			await page.waitForURL('**/now-playing');
			await expect(page.locator('.now .top')).toBeVisible();
			await page.waitForTimeout(400);
			const top = await page.locator('.now .top').boundingBox();
			const back = await page.getByRole('button', { name: 'Close now playing' }).boundingBox();
			expect(Math.round(top!.y)).toBe(24);
			expect(Math.round(back!.height)).toBe(44);
			expect(
				Math.abs(back!.y + back!.height / 2 - (wordmark!.y + wordmark!.height / 2))
			).toBeLessThanOrEqual(2);
			// Nothing sits under the player bar.
			const playerBox = await page.locator('.player').boundingBox();
			const navBox = await nav.boundingBox();
			expect(Math.round(navBox!.y + navBox!.height)).toBe(Math.round(playerBox!.y));
		});
	}
});

test.describe('selected navigation is a quiet tint', () => {
	interface Mark {
		before: string;
		after: string;
		tint: string;
		current: string | null;
	}
	const pseudo = (selector: string) =>
		`(() => {
			const element = document.querySelector(${JSON.stringify(selector)});
			if (!element) return null;
			const style = getComputedStyle(element);
			return {
				before: getComputedStyle(element, '::before').content,
				after: getComputedStyle(element, '::after').content,
				tint: style.backgroundColor,
				current: element.getAttribute('aria-current')
			};
		})()`;

	for (const viewport of [
		{ width: 1440, height: 900, name: 'desktop sidebar' },
		{ width: 768, height: 1024, name: 'tablet rail' },
		{ width: 390, height: 844, name: 'phone tabs' }
	]) {
		test(`has no edge indicator on the ${viewport.name}`, async ({ page }) => {
			await page.setViewportSize({ width: viewport.width, height: viewport.height });
			await signIn(page);
			const home = await page.evaluate<Mark | null>(
				pseudo('nav.app-nav .nav-list a[aria-current="page"]')
			);
			expect(home).toMatchObject({ before: 'none', after: 'none', current: 'page' });
			if (viewport.width < 600) {
				// Phone tabs: the tint is the pill behind the icon, never the cell.
				expect(home!.tint).toBe('rgba(0, 0, 0, 0)');
				const pill = await page.evaluate(
					() =>
						getComputedStyle(
							document.querySelector('nav.app-nav .nav-list a[aria-current="page"] .icon-wrap')!
						).backgroundColor
				);
				expect(pill).not.toBe('rgba(0, 0, 0, 0)');
			} else {
				expect(home!.tint).not.toBe('rgba(0, 0, 0, 0)');
			}
			if (viewport.width < 1024) return;

			await page.goto('/library/liked');
			await expect(page.locator('a.liked')).toHaveAttribute('aria-current', 'page');
			expect(await page.evaluate(pseudo('a.liked'))).toMatchObject({
				before: 'none',
				after: 'none'
			});

			await createPlaylist(page, `Quiet ${Date.now().toString(36)}`);
			await page.goto('/library/playlists');
			await page.locator('nav.app-nav .playlists .row-link').first().click();
			await page.waitForURL(/\/playlist\/pl-/);
			expect(await page.evaluate(pseudo('nav.app-nav .row.active .row-link'))).toMatchObject({
				before: 'none',
				after: 'none'
			});

			// The collapsed rail keeps the same quiet tint.
			await page.locator('nav.app-nav .collapse').click();
			await expect(page.locator('nav.app-nav')).toHaveCSS('width', '72px');
			const rail = await page.evaluate(pseudo('nav.app-nav .nav-list a[aria-current="page"]'));
			expect(rail).toMatchObject({ before: 'none', after: 'none' });
			await page.goto('/library/liked');
			await expect(page.locator('nav.app-nav a.liked')).toHaveAttribute('aria-current', 'page');
			expect(await page.evaluate(pseudo('nav.app-nav a.liked'))).toMatchObject({
				before: 'none',
				after: 'none'
			});

			// On Settings (still collapsed) the account row, not an upper item,
			// is current, with the same quiet tint and no edge bar.
			await page.goto('/settings');
			await expect(page.locator('.sidebar-foot a.account')).toHaveAttribute('aria-current', 'page');
			await expect(page.locator('nav.app-nav .nav-list a[aria-current="page"]')).toHaveCount(0);
			const accountMark = await page.evaluate<Mark | null>(pseudo('.sidebar-foot a.account'));
			expect(accountMark).toMatchObject({ before: 'none', after: 'none', current: 'page' });
			expect(accountMark!.tint).not.toBe('rgba(0, 0, 0, 0)');
		});
	}
});

test.describe('Liked Songs row', () => {
	test.use({ viewport: { width: 1440, height: 900 } });

	test('is a heart, the title and a song count, with no automatic-playlist wording', async ({
		page
	}) => {
		await signIn(page);
		const liked = page.locator('nav.app-nav a.liked');
		await expect(liked.locator('svg')).toHaveCount(1);
		await expect(liked.locator('.liked-title')).toHaveText('Liked Songs');
		await expect(liked.locator('.liked-sub')).toHaveText(/^\d+ songs?$/);
		await expect(page.getByText('Auto playlist')).toHaveCount(0);
		// Same row height as a playlist row, and the count line is reserved.
		expect(Math.round((await liked.boundingBox())!.height)).toBe(52);

		// The count follows a like made anywhere in the app. The fixture library is
		// shared by later specs, so the like is put back.
		const count = async () =>
			Number((await liked.locator('.liked-sub').textContent())!.split(' ')[0]);
		const before = await count();
		await page.goto('/album/alb-1');
		const heart = page.locator('.track-row').first().locator('.heart');
		await heart.click();
		await expect.poll(count).not.toBe(before);
		await expect(heart).toBeEnabled();
		await heart.click();
		await expect.poll(count).toBe(before);

		// The Library card reads the same way.
		await page.goto('/library/playlists');
		await expect(page.locator('.liked-card .liked-meta')).toHaveText(/^\d+ songs?$/);
		await expect(page.locator('.liked-card')).not.toContainText('Auto playlist');
	});
});
