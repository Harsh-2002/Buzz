import { expect, test, type Page } from '@playwright/test';
import { e2ePassword, e2eUsername } from './e2e-env.ts';

async function signIn(page: Page): Promise<void> {
	await page.goto('/setup');
	await page.getByLabel('Username').fill(e2eUsername);
	await page.getByLabel('Password').fill(e2ePassword);
	await page.getByRole('button', { name: 'Sign in' }).click();
	await page.waitForURL('/');
	await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
}

async function waitForAppBoot(page: Page): Promise<void> {
	await expect(page.locator('#music-boot')).toHaveCount(0);
	await expect(page.locator('#svelte-root')).not.toHaveAttribute('inert', '');
	await page.evaluate(
		() =>
			new Promise<void>((resolve) => {
				requestAnimationFrame(() => requestAnimationFrame(() => resolve()));
			})
	);
}

async function playAlbum(page: Page): Promise<void> {
	await page.goto('/album/alb-1');
	await page.locator('.album-hero .button--primary', { hasText: 'Play' }).click();
	await expect
		.poll(() => page.evaluate(() => !document.querySelector('audio')?.paused), {
			timeout: 10_000
		})
		.toBe(true);
}

const viewports = [
	{ name: 'phone', width: 390, height: 844 },
	{ name: 'desktop', width: 1440, height: 900 }
] as const;

test('shows icon-only phone navigation with four destinations and Library current across its routes', async ({ page }) => {
	await page.setViewportSize({ width: 320, height: 568 });
	await signIn(page);
	await applyInsets(page, { top: 20, left: 12, right: 12, bottom: 24 });
	await page.addStyleTag({ content: 'html { font-size: 200%; }' });
	const nav = page.getByRole('navigation', { name: 'Main', exact: true });
	const destinations = [
		nav.getByRole('link', { name: 'Home', exact: true }),
		nav.getByRole('link', { name: 'Search', exact: true }),
		nav.getByRole('link', { name: 'Library', exact: true }),
		// Upper-menu Settings (phone/tablet only; desktop uses the account row).
		nav.locator('.nav-list').getByRole('link', { name: 'Settings', exact: true })
	];
	await expect(nav.getByRole('link')).toHaveCount(4);
	for (const link of destinations) {
		await expect(link.locator('.label')).toBeHidden();
		const box = await link.boundingBox();
		expect(box!.width).toBeGreaterThanOrEqual(44);
		expect(box!.height).toBeGreaterThanOrEqual(44);
		expect(box!.x).toBeGreaterThanOrEqual(12);
		expect(box!.x + box!.width).toBeLessThanOrEqual(308);
		expect(box!.y + box!.height).toBeLessThanOrEqual(544);
	}
	await destinations[2].click();
	await expect(page).toHaveURL(/\/library\/albums$/);
	await expect(destinations[2]).toHaveAttribute('aria-current', 'page');
	for (const path of ['/library/liked', '/library/downloads']) {
		await page.goto(path);
		await expect(destinations[2]).toHaveAttribute('aria-current', 'page');
	}
	await page.setViewportSize({ width: 1120, height: 768 });
	// Desktop: the upper menu labels are Home, Search, Library; Settings left
	// the upper menu and is the account row in the sidebar footer.
	for (const link of destinations.slice(0, 3)) await expect(link.locator('.label')).toBeVisible();
	await expect(destinations[3]).toBeHidden();
	await expect(destinations[3].locator('.label')).toBeHidden();
	const account = page.locator('nav.app-nav .sidebar-foot a.account');
	await expect(account).toBeVisible();
	await expect(account).toHaveAttribute('aria-label', 'Settings');
	await expect(account).toHaveAttribute('title', 'Settings');
	expect((await account.boundingBox())!.height).toBeGreaterThanOrEqual(44);
});

test('the current phone tab sits in a centred box with room on every side', async ({ page }) => {
	await page.setViewportSize({ width: 390, height: 844 });
	await signIn(page);
	for (const width of [320, 360, 390, 412]) {
		await page.setViewportSize({ width, height: 844 });
		const metrics = await page.evaluate(() => {
			const read = (link: Element) => {
				const cell = link.getBoundingClientRect();
				const wrap = link.querySelector('.icon-wrap')!;
				const box = wrap.getBoundingClientRect();
				return {
					current: link.getAttribute('aria-current') === 'page',
					background: getComputedStyle(wrap).backgroundColor,
					cellBackground: getComputedStyle(link).backgroundColor,
					dx: box.left + box.width / 2 - (cell.left + cell.width / 2),
					top: box.top - cell.top,
					bottom: cell.bottom - box.bottom,
					side: Math.min(box.left - cell.left, cell.right - box.right),
					icon: (() => {
						const svg = Array.from(wrap.querySelectorAll('svg')).find(
							(el) => el.getClientRects().length > 0
						);
						const r = svg?.getBoundingClientRect();
						return r ? { w: r.width, cx: r.left + r.width / 2 - (box.left + box.width / 2) } : null;
					})()
				};
			};
			return Array.from(document.querySelectorAll('nav.app-nav .nav-list a'))
				.filter((link) => link.getClientRects().length > 0)
				.map(read);
		});
		expect(metrics).toHaveLength(4);
		for (const tab of metrics) {
			// Centred in its cell, equal space above and below, room at the sides.
			expect(Math.abs(tab.dx), `${width}px box is centred`).toBeLessThanOrEqual(1);
			expect(Math.abs(tab.top - tab.bottom), `${width}px equal top and bottom`).toBeLessThanOrEqual(1);
			expect(tab.top, `${width}px space above`).toBeGreaterThanOrEqual(8);
			expect(tab.side, `${width}px space at the sides`).toBeGreaterThanOrEqual(8);
			// The icon is centred in the box and the cell itself stays unfilled.
			expect(tab.icon).not.toBeNull();
			expect(Math.abs(tab.icon!.cx)).toBeLessThanOrEqual(1);
			expect(tab.icon!.w).toBeGreaterThanOrEqual(22);
			expect(tab.cellBackground).toBe('rgba(0, 0, 0, 0)');
			// Only the current tab shows the box.
			if (tab.current) expect(tab.background).not.toBe('rgba(0, 0, 0, 0)');
			else expect(tab.background).toBe('rgba(0, 0, 0, 0)');
		}
		expect(metrics.filter((tab) => tab.current)).toHaveLength(1);
		// One centred group: neighbouring centres no further than 80 px apart, so
		// the icons stay together on wide phones instead of scattering.
		const centres = await page.evaluate(() =>
			Array.from(document.querySelectorAll('nav.app-nav .nav-list a .icon-wrap'))
				.filter((el) => el.getClientRects().length > 0)
				.map((el) => {
					const r = el.getBoundingClientRect();
					return r.left + r.width / 2;
				})
		);
		for (let i = 1; i < centres.length; i++) {
			expect(centres[i] - centres[i - 1], `${width}px tab spacing`).toBeLessThanOrEqual(80.5);
		}
		expect(Math.abs((centres[0] + centres[3]) / 2 - width / 2), `${width}px group centred`).toBeLessThanOrEqual(1);
	}
});

test('keeps the compact player actions in easy reach without moving playback', async ({ page }) => {
	await page.setViewportSize({ width: 390, height: 844 });
	await signIn(page);
	await playAlbum(page);
	const player = page.getByRole('region', { name: 'Player', exact: true });
	const pause = player.getByRole('button', { name: 'Pause', exact: true });
	const expand = player.locator('.meta');
	const audio = page.locator('audio');
	const source = await audio.evaluate((element: HTMLAudioElement) => element.currentSrc);
	for (const width of [320, 390]) {
		await page.setViewportSize({ width, height: 844 });
		await applyInsets(page, { top: 20, left: 12, right: 12, bottom: 20 });
		const button = await pause.boundingBox();
		const link = await player.locator('.meta').boundingBox();
		expect(button).not.toBeNull();
		expect(link).not.toBeNull();
		expect(button!.width).toBeGreaterThanOrEqual(44);
		expect(button!.height).toBeGreaterThanOrEqual(44);
		expect(link!.height).toBeGreaterThanOrEqual(44);
		expect(button!.x + button!.width).toBeLessThanOrEqual(width - 12);
		expect(link!.x + link!.width).toBeLessThan(button!.x);
		expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(width);
	}
	await page.setViewportSize({ width: 600, height: 500 });
	const largeText = await page.addStyleTag({ content: 'html { font-size: 200%; }' });
	await applyInsets(page, { top: 0, left: 44, right: 44, bottom: 21 });
	await expect(expand).toBeVisible();
	await expect(player.getByRole('button', { name: 'Next', exact: true })).toBeHidden();
	const railButton = await pause.boundingBox();
	const railLink = await player.locator('.meta').boundingBox();
	expect(railLink!.width).toBeGreaterThan(44);
	expect(railLink!.x + railLink!.width).toBeLessThan(railButton!.x);
	expect(railButton!.x + railButton!.width).toBeLessThanOrEqual(556);
	await largeText.evaluate((sheet) => sheet.parentNode?.removeChild(sheet));
	await page.setViewportSize({ width: 390, height: 844 });
	await applyInsets(page, { top: 20, left: 12, right: 12, bottom: 20 });
	await expand.click();
	await expect(page.getByRole('heading', { name: 'Now Playing', exact: true })).toBeVisible();
	expect(await audio.evaluate((element: HTMLAudioElement) => element.currentSrc)).toBe(source);
	await expect(page.locator('.now').getByRole('button', { name: 'Pause', exact: true })).toBeVisible();
});

for (const viewport of viewports) {
	test.describe(`track actions menu on ${viewport.name}`, () => {
		test.use({ viewport: { width: viewport.width, height: viewport.height } });

		test('opens by keyboard, keeps focus visible, closes on Escape and after actions', async ({
			page
		}) => {
			await signIn(page);
			await page.goto('/album/alb-1');
			await waitForAppBoot(page);
			const row = page.locator('.track-row', { hasText: 'Paper Orbit' }).first();
			const summary = row.locator('summary');
			const playItem = page.getByRole('menuitem', { name: 'Play', exact: true });
			const nextItem = page.getByRole('menuitem', { name: 'Play next', exact: true });

			await summary.focus();
			await expect(summary).toBeFocused();
			await page.waitForTimeout(150);
			await expect(summary).toBeFocused();
			await page.keyboard.press('Enter');
			await expect(playItem).toBeFocused();
			await expect(playItem).toHaveCSS('outline-style', 'none');
			await expect(playItem).not.toHaveCSS('background-color', 'rgba(0, 0, 0, 0)');

			await page.keyboard.press('ArrowDown');
			await expect(nextItem).toBeFocused();
			await expect(nextItem).toHaveCSS('outline-style', 'none');
			await expect(nextItem).not.toHaveCSS('background-color', 'rgba(0, 0, 0, 0)');
			await page.keyboard.press('ArrowUp');
			await expect(playItem).toBeFocused();

			await page.keyboard.press('Escape');
			await expect(playItem).toHaveCount(0);
			await expect(summary).toBeFocused();
			await expect(summary).toHaveCSS('outline-style', 'none');

			await page.keyboard.press('Enter');
			await expect(playItem).toBeFocused();
			await page.keyboard.press('ArrowDown');
			await page.keyboard.press('Enter');
			await expect(nextItem).toHaveCount(0);
			await expect(summary).toBeFocused();
		});

		test('keeps track actions in view at the list end', async ({
			page
		}) => {
			await signIn(page);
			await page.goto('/library/songs');
			await expect(page.getByRole('heading', { level: 1, name: 'Songs' })).toBeVisible();
			await page.evaluate(() => window.scrollTo(0, document.documentElement.scrollHeight));

			const row = page.locator('.track-row').last();
			const player = page.locator('.player');
			await row.locator('summary').click();
			const panel = page.getByRole('menu');
			await expect(panel).toBeVisible();

			const panelBox = await panel.boundingBox();
			const playerBox = await player.boundingBox();
			expect(panelBox).not.toBeNull();
			expect(panelBox!.y).toBeGreaterThanOrEqual(0);
			expect(panelBox!.y + panelBox!.height).toBeLessThanOrEqual(viewport.height);
			if (viewport.width >= 600) {
				expect(playerBox).not.toBeNull();
				expect(panelBox!.y + panelBox!.height).toBeLessThanOrEqual(playerBox!.y);
			} else {
				expect(panelBox!.width).toBeGreaterThan(viewport.width * 0.75);
			}
		});
	});
}

test('phone track sheet identifies the song and dismisses without interrupting playback', async ({ page }) => {
	await page.setViewportSize({ width: 320, height: 568 });
	await signIn(page);
	await playAlbum(page);
	await applyInsets(page, { top: 20, left: 12, right: 12, bottom: 24 });
	await page.addStyleTag({ content: 'html { font-size: 200%; }' });
	const row = page.locator('.track-row', { hasText: 'Glass Meridian' }).first();
	const trigger = row.locator('summary');
	const audio = page.locator('audio');
	const source = await audio.evaluate((element: HTMLAudioElement) => element.currentSrc);
	await trigger.click();
	// At 200% text the rows keep their full height, so the first row can sit
	// under the mouse that opened the sheet. Park the pointer on the backdrop so
	// the check below sees the resting state, not hover feedback.
	await page.mouse.move(6, 8);
	const sheet = page.getByRole('dialog');
	const pause = sheet.getByRole('menuitem', { name: 'Pause', exact: true });
	const close = sheet.getByRole('button', { name: /close/i });
	await expect(sheet.getByText('Glass Meridian', { exact: true })).toBeVisible();
	await expect(pause).toBeFocused();
	await expect(pause.locator('svg[data-icon="Pause"]')).toBeVisible();
	await expect(pause).toHaveCSS('outline-style', 'none');
	await expect(pause).toHaveCSS('background-color', 'rgba(0, 0, 0, 0)');
	expect((await pause.boundingBox())!.height).toBeGreaterThanOrEqual(44);
	expect((await close.boundingBox())!.height).toBeGreaterThanOrEqual(44);
	const box = await sheet.boundingBox();
	expect(box!.y).toBeGreaterThanOrEqual(20);
	expect(box!.y + box!.height).toBeLessThanOrEqual(568);
	const closePosition = await close.boundingBox();
	await sheet.getByRole('menuitem', { name: 'Go to album' }).focus();
	expect(await close.boundingBox()).toEqual(closePosition);
	await page.mouse.click(6, 8);
	await expect(sheet).toBeHidden();
	await expect(trigger).toBeFocused();
	await expect(trigger).toHaveCSS('outline-style', 'none');
	expect(await audio.evaluate((element: HTMLAudioElement) => element.currentSrc)).toBe(source);
	expect(await audio.evaluate((element: HTMLAudioElement) => element.paused)).toBe(false);

	await trigger.click();
	await close.click();
	await expect(sheet).toBeHidden();
	await expect(trigger).toBeFocused();
	await expect(trigger).toHaveCSS('outline-style', 'none');
});

test.describe('touch track actions', () => {
	test.use({ hasTouch: true });

	test('tap opens without a focus highlight and keyboard navigation shows a fill', async ({ page }) => {
		await page.setViewportSize({ width: 390, height: 844 });
		await signIn(page);
		await playAlbum(page);
		const row = page.locator('.track-row', { hasText: 'Glass Meridian' }).first();
		await row.locator('summary').tap();
		const sheet = page.getByRole('dialog');
		const pause = sheet.getByRole('menuitem', { name: 'Pause', exact: true });
		const next = sheet.getByRole('menuitem', { name: 'Play next', exact: true });
		await expect(pause).toBeFocused();
		await expect(pause).toHaveCSS('outline-style', 'none');
		await expect(pause).toHaveCSS('background-color', 'rgba(0, 0, 0, 0)');
		await page.keyboard.press('ArrowDown');
		await expect(next).toBeFocused();
		await expect(next).toHaveCSS('outline-style', 'none');
		await expect(next).not.toHaveCSS('background-color', 'rgba(0, 0, 0, 0)');
	});
});

test.describe('offline status layout', () => {
	test.use({ viewport: { width: 390, height: 844 } });

	test('leaves the player, navigation, and Now Playing controls unobstructed', async ({
		page,
		context
	}) => {
		await signIn(page);
		await playAlbum(page);
		await applyInsets(page, { top: 47, right: 0, bottom: 34, left: 0 });

		const player = page.locator('.player');
		const nav = page.locator('nav.app-nav');
		const playerBefore = await player.boundingBox();
		const navBefore = await nav.boundingBox();

		await context.setOffline(true);
		const offlineLine = page.locator('.offline-line');
		await expect(offlineLine).toBeVisible();
		expect(await player.boundingBox()).toEqual(playerBefore);
		expect(await nav.boundingBox()).toEqual(navBefore);
		expect(
			await offlineLine.evaluate(
				(element) => getComputedStyle(element.closest('.status-dock') ?? element).position
			)
		).toBe('fixed');

		const lineBox = await offlineLine.boundingBox();
		expect(lineBox).not.toBeNull();
		expect(lineBox!.x).toBeGreaterThanOrEqual(0);
		expect(lineBox!.x + lineBox!.width).toBeLessThanOrEqual(390);
		expect(lineBox!.y).toBeGreaterThanOrEqual(47);

		await context.setOffline(false);
		await expect(offlineLine).toHaveCount(0);
		await page.locator('.player .meta').click();
		await page.waitForURL('**/now-playing');
		await expect(page.getByRole('heading', { level: 1, name: 'Now Playing' })).toBeVisible();

		await context.setOffline(true);
		await expect(offlineLine).toBeVisible();
		expect(
			await offlineLine.evaluate(
				(element) => getComputedStyle(element.closest('.status-dock') ?? element).position
			)
		).toBe('fixed');
		await page.evaluate(() => window.scrollTo(0, document.documentElement.scrollHeight));
		await page.waitForTimeout(100);
		const transportBox = await page.locator('.now .transport').boundingBox();
		const nowPlayBox = await page.locator('.now .transport .play').boundingBox();
		expect(transportBox).not.toBeNull();
		expect(nowPlayBox).not.toBeNull();
		expect(transportBox!.y + transportBox!.height).toBeLessThanOrEqual(844 - 34 + 0.5);
		expect(nowPlayBox!.x).toBeGreaterThanOrEqual(0);
		expect(nowPlayBox!.x + nowPlayBox!.width).toBeLessThanOrEqual(390);
		await expect(page.locator('.status-card')).toHaveCount(0);
	});
});

test.describe('now playing safe areas', () => {
	test.use({ viewport: { width: 844, height: 390 } });

	test('keeps rail-width controls above the player and status', async ({ page, context }) => {
		await signIn(page);
		await playAlbum(page);
		await page.locator('.player .meta').click();
		await page.waitForURL('**/now-playing');
		await expect(page.getByRole('heading', { level: 1, name: 'Now Playing' })).toBeVisible();
		await waitForAppBoot(page);
		await applyInsets(page, { top: 0, right: 44, bottom: 21, left: 44 });

		await page.evaluate(() => window.scrollTo(0, document.documentElement.scrollHeight));
		await page.waitForTimeout(100);
		const player = page.locator('.player');
		const playerBox = await player.boundingBox();
		const transportBox = await page.locator('.now .transport').boundingBox();
		const playBox = await page.locator('.now .transport .play').boundingBox();
		const playerPlayBox = await page.locator('.player .play').boundingBox();
		expect(playerBox).not.toBeNull();
		expect(transportBox).not.toBeNull();
		expect(playBox).not.toBeNull();
		expect(playerPlayBox).not.toBeNull();
		expect(playerBox!.y).toBeCloseTo(390 - (64 + 21), 0);
		for (const box of [transportBox!, playBox!]) {
			expect(box.x).toBeGreaterThanOrEqual(44 - 0.5);
			expect(box.x + box.width).toBeLessThanOrEqual(844 - 44 + 0.5);
			expect(box.y + box.height).toBeLessThanOrEqual(playerBox!.y + 0.5);
		}
		expect(playerPlayBox!.x).toBeGreaterThanOrEqual(44 - 0.5);
		expect(playerPlayBox!.x + playerPlayBox!.width).toBeLessThanOrEqual(844 - 44 + 0.5);
		expect(playerPlayBox!.y + playerPlayBox!.height).toBeLessThanOrEqual(390 - 21 + 0.5);

		await context.setOffline(true);
		const offlineLine = page.locator('.offline-line');
		await expect(offlineLine).toBeVisible();
		expect(
			await offlineLine.evaluate(
				(element) => getComputedStyle(element.closest('.status-dock') ?? element).position
			)
		).toBe('fixed');
		const lineBox = await offlineLine.boundingBox();
		expect(lineBox).not.toBeNull();
		expect(lineBox!.x).toBeGreaterThanOrEqual(44 - 0.5);
		expect(lineBox!.x + lineBox!.width).toBeLessThanOrEqual(844 - 44 + 0.5);
		await page.evaluate(() => window.scrollTo(0, document.documentElement.scrollHeight));
		await page.waitForTimeout(100);
		const transportAfter = await page.locator('.now .transport').boundingBox();
		expect(transportAfter).not.toBeNull();
		expect(transportAfter!.y + transportAfter!.height).toBeLessThanOrEqual(
			playerBox!.y + 0.5
		);
		await expect(page.locator('.status-card')).toHaveCount(0);
	});
});

test('marks Settings as current and gives the shell horizontal safe-area room', async ({
	page
}) => {
	await page.setViewportSize({ width: 390, height: 844 });
	await signIn(page);

	// Phone width: Settings is the fourth item in the upper nav list.
	const settingsLink = page
		.locator('nav.app-nav .nav-list')
		.getByRole('link', { name: 'Settings', exact: true });
	await settingsLink.click();
	await page.waitForURL('**/settings');
	await expect(settingsLink).toHaveAttribute('aria-current', 'page');

	await page.goto('/');
	await expect(settingsLink).not.toHaveAttribute('aria-current', 'page');

	// env() insets cannot be driven from Playwright, so verify the layout honours
	// the custom properties that carry them on a notched device.
	await applyInsets(page, { top: 0, right: 36, bottom: 0, left: 36 });
	const mainPadding = await page.locator('main').evaluate((element) => {
		const style = getComputedStyle(element);
		return { left: parseFloat(style.paddingLeft), right: parseFloat(style.paddingRight) };
	});
	const navLinks = page.getByRole('navigation', { name: 'Main' }).getByRole('link');
	expect(mainPadding.left).toBeGreaterThanOrEqual(36);
	expect(mainPadding.right).toBeGreaterThanOrEqual(36);
	await expect(navLinks).toHaveCount(4);
	const firstLink = await navLinks.first().boundingBox();
	const lastLink = await navLinks.last().boundingBox();
	expect(firstLink).not.toBeNull();
	expect(lastLink).not.toBeNull();
	expect(firstLink!.x).toBeGreaterThanOrEqual(36);
	expect(lastLink!.x + lastLink!.width).toBeLessThanOrEqual(390 - 36 + 0.5);
	expect(
		await page.evaluate(
			() => document.documentElement.scrollWidth - document.documentElement.clientWidth
		)
	).toBeLessThanOrEqual(0);
});

interface Insets {
	top: number;
	right: number;
	bottom: number;
	left: number;
}

interface ShellBox {
	x: number;
	y: number;
	width: number;
	height: number;
	right: number;
	bottom: number;
	display: string;
	paddingLeft: number;
	paddingRight: number;
	marginLeft: number;
}

interface ShellMetrics {
	width: number;
	height: number;
	scrollWidth: number;
	nav: ShellBox | null;
	navLinks: ShellBox[];
	main: ShellBox | null;
	player: ShellBox | null;
}

async function applyInsets(
	page: Page,
	insets: Insets,
	options: { fontSize?: number } = {}
): Promise<void> {
	await page.evaluate(
		({ top, right, bottom, left, fontSize }) => {
			const root = document.documentElement;
			root.style.setProperty('--safe-top', `${top}px`);
			root.style.setProperty('--safe-right', `${right}px`);
			root.style.setProperty('--safe-bottom', `${bottom}px`);
			root.style.setProperty('--safe-left', `${left}px`);
			if (fontSize) root.style.fontSize = `${fontSize}px`;
		},
		{ ...insets, fontSize: options.fontSize }
	);
	await page.waitForTimeout(60);
}

async function shellMetrics(page: Page): Promise<ShellMetrics> {
	return page.evaluate(() => {
		const measure = (element: Element | null) => {
			if (!element) return null;
			const box = element.getBoundingClientRect();
			const style = getComputedStyle(element);
			return {
				x: box.x,
				y: box.y,
				width: box.width,
				height: box.height,
				right: box.right,
				bottom: box.bottom,
				display: style.display,
				paddingLeft: parseFloat(style.paddingLeft),
				paddingRight: parseFloat(style.paddingRight),
				marginLeft: parseFloat(style.marginLeft)
			};
		};
		return {
			width: window.innerWidth,
			height: window.innerHeight,
			scrollWidth: document.documentElement.scrollWidth,
			nav: measure(document.querySelector('nav.app-nav')),
			navLinks: Array.from(document.querySelectorAll("nav.app-nav .nav-list a"))
				.filter((link) => link.getClientRects().length > 0)
				.map((link) => measure(link)) as ShellBox[],
			main: measure(document.querySelector('main')),
			player: measure(document.querySelector('.player'))
		};
	});
}

function fixedBox(box: ShellBox | null) {
	if (!box) return null;
	return [Math.round(box.x), Math.round(box.y), Math.round(box.width), Math.round(box.height)];
}

// These scenarios sign in per test. The fixture allows 10 logins per account,
// so run the safe-area groups against fresh fixture instances.
const safeCases = [
	{
		name: 'small phone',
		width: 320,
		height: 568,
		insets: { top: 20, right: 0, bottom: 0, left: 0 }
	},
	{
		name: 'notched phone',
		width: 390,
		height: 844,
		insets: { top: 47, right: 0, bottom: 34, left: 0 }
	},
	{
		name: 'small landscape',
		width: 568,
		height: 320,
		insets: { top: 0, right: 44, bottom: 21, left: 44 }
	},
	{
		name: 'phone landscape',
		width: 844,
		height: 390,
		insets: { top: 0, right: 44, bottom: 21, left: 44 }
	},
	{
		name: 'rail breakpoint',
		width: 600,
		height: 900,
		insets: { top: 24, right: 0, bottom: 24, left: 0 }
	},
	{
		name: 'tablet',
		width: 768,
		height: 1024,
		insets: { top: 20, right: 0, bottom: 20, left: 0 }
	},
	{
		name: 'tablet landscape',
		width: 1024,
		height: 768,
		insets: { top: 24, right: 44, bottom: 20, left: 44 }
	},
	{
		name: 'desktop',
		width: 1440,
		height: 900,
		insets: { top: 0, right: 0, bottom: 0, left: 0 }
	}
] as const;

for (const safeCase of safeCases) {
	test.describe(`safe areas: ${safeCase.name}`, () => {
		test.use({ viewport: { width: safeCase.width, height: safeCase.height } });

		test('keeps the shell inside the insets and keeps chrome stable', async ({
			page,
			context
		}) => {
			if (safeCase.width >= 1024) {
				// This geometry check pins the expanded sidebar at desktop widths.
				await page.addInitScript(() => localStorage.setItem('music.sidebar.collapsed', '0'));
			}
			await signIn(page);
			await playAlbum(page);
			await page.goto('/library/songs');
			await expect(page.getByRole('heading', { level: 1, name: 'Songs' })).toBeVisible();
			await applyInsets(page, safeCase.insets);

			const metrics = await shellMetrics(page);
			const mobile = safeCase.width < 600;
			// Landscape phones (<600 wide, <500 tall) use compact 48/52 px bars so the
			// fixed chrome stays near 30% of the height; everything else is 60/64.
			const compactPhone = mobile && safeCase.height < 500;
			const tabsHeight = compactPhone ? 48 : 60;
			const miniHeight = compactPhone ? 52 : 64;
			expect(metrics.scrollWidth).toBeLessThanOrEqual(safeCase.width);
			expect(metrics.main).not.toBeNull();
			expect(metrics.nav).not.toBeNull();
			expect(metrics.player).not.toBeNull();

			await expect(page.locator('.topbar, .fixed-brand, .utilities')).toHaveCount(0);
			// Upper menu: four items under 1024 px, three (no Settings) at desktop.
			expect(metrics.navLinks).toHaveLength(safeCase.width >= 1024 ? 3 : 4);
			if (mobile) {
				expect(metrics.main!.paddingLeft).toBeGreaterThanOrEqual(safeCase.insets.left);
				expect(metrics.main!.paddingRight).toBeGreaterThanOrEqual(safeCase.insets.right);
				expect(metrics.nav!.bottom).toBeCloseTo(safeCase.height, 0);
				expect(metrics.nav!.height).toBeCloseTo(tabsHeight + safeCase.insets.bottom, 0);
				expect(metrics.navLinks[0].x).toBeGreaterThanOrEqual(safeCase.insets.left - 0.5);
				expect(metrics.navLinks.at(-1)!.right).toBeLessThanOrEqual(
					safeCase.width - safeCase.insets.right + 0.5
				);
				expect(metrics.player!.bottom).toBeCloseTo(metrics.nav!.y, 0);
				expect(metrics.player!.height).toBeCloseTo(miniHeight, 0);
				expect(metrics.player!.x).toBeCloseTo(safeCase.insets.left, 0);
				expect(metrics.player!.right).toBeCloseTo(safeCase.width - safeCase.insets.right, 0);
			} else {
				expect(metrics.main!.marginLeft).toBeGreaterThanOrEqual(safeCase.insets.left - 0.5);
				expect(metrics.main!.paddingRight).toBeGreaterThanOrEqual(safeCase.insets.right);
				expect(metrics.nav!.x).toBeCloseTo(safeCase.insets.left, 0);
				expect(metrics.nav!.width).toBeCloseTo(safeCase.width >= 1024 ? 232 : 72, 0);
				expect(metrics.main!.marginLeft).toBeCloseTo(metrics.nav!.right, 0);
				expect(metrics.player!.bottom).toBeCloseTo(safeCase.height, 0);
				expect(metrics.player!.height).toBeCloseTo(
					(safeCase.width >= 1024 ? 96 : 64) + safeCase.insets.bottom,
					0
				);
				expect(metrics.nav!.bottom).toBeCloseTo(metrics.player!.y, 0);
				expect(metrics.player!.right).toBeCloseTo(
					safeCase.width - safeCase.insets.right,
					0
				);
				if (safeCase.width >= 1024) {
					expect(metrics.player!.x).toBeCloseTo(safeCase.insets.left, 0);
				} else {
					expect(metrics.player!.x).toBeCloseTo(metrics.nav!.right, 0);
				}
			}

			const controlBox = await page.locator('.player .play').boundingBox();
			expect(controlBox).not.toBeNull();
			expect(controlBox!.x).toBeGreaterThanOrEqual(safeCase.insets.left - 0.5);
			expect(controlBox!.x + controlBox!.width).toBeLessThanOrEqual(
				safeCase.width - safeCase.insets.right + 0.5
			);
			if (mobile) {
				expect(controlBox!.y + controlBox!.height).toBeLessThanOrEqual(
					metrics.nav!.y + 0.5
				);
			} else {
				expect(controlBox!.y + controlBox!.height).toBeLessThanOrEqual(
					safeCase.height - safeCase.insets.bottom + 0.5
				);
			}

			const navBefore = fixedBox(metrics.nav);
			const playerBefore = fixedBox(metrics.player);
			await context.setOffline(true);
			const offlineLine = page.locator('.offline-line');
			await expect(offlineLine).toBeVisible();
			expect(
				await offlineLine.evaluate(
				(element) => getComputedStyle(element.closest('.status-dock') ?? element).position
			)
			).toBe('fixed');

			const lineBox = await offlineLine.boundingBox();
			expect(lineBox).not.toBeNull();
			expect(lineBox!.x).toBeGreaterThanOrEqual(safeCase.insets.left - 0.5);
			expect(lineBox!.x + lineBox!.width).toBeLessThanOrEqual(
				safeCase.width - safeCase.insets.right + 0.5
			);

			const afterLine = await shellMetrics(page);
			expect(fixedBox(afterLine.nav)).toEqual(navBefore);
			expect(fixedBox(afterLine.player)).toEqual(playerBefore);
			await expect(page.locator('.status-card')).toHaveCount(0);

			await page.evaluate(() => window.scrollTo(0, document.documentElement.scrollHeight));
			await page.waitForTimeout(100);
			const lastRow = await page.locator('.track-row').last().boundingBox();
			expect(lastRow).not.toBeNull();
			expect(lastRow!.y + lastRow!.height).toBeLessThanOrEqual(metrics.player!.y + 0.5);
		});
	});
}

test('large text keeps focus, buttons, and status inside the safe shell', async ({
	page,
	context
}) => {
	await page.setViewportSize({ width: 320, height: 568 });
	await signIn(page);
	await playAlbum(page);
	await page.goto('/search');
	await waitForAppBoot(page);
	await applyInsets(page, { top: 20, right: 0, bottom: 20, left: 0 }, { fontSize: 24 });

	expect(
		await page.evaluate(
			() => document.documentElement.scrollWidth - document.documentElement.clientWidth
		)
	).toBeLessThanOrEqual(0);

	const input = page.getByLabel('Search your library');
	await input.fill('glass');
	await page.waitForTimeout(350);
	await input.focus();
	await page.keyboard.press('Control+A');
	await page.keyboard.press('Control+C');
	await expect(input).toBeFocused();
	await expect(input).toHaveValue('glass');
	const inputBox = await input.boundingBox();
	const shell = await shellMetrics(page);
	expect(inputBox).not.toBeNull();
	expect(shell.nav).not.toBeNull();
	expect(inputBox!.x).toBeGreaterThanOrEqual(0);
	expect(inputBox!.x + inputBox!.width).toBeLessThanOrEqual(320);
	expect(inputBox!.y).toBeGreaterThanOrEqual(20);
	expect(inputBox!.y + inputBox!.height).toBeLessThanOrEqual(shell.nav!.y);

	const skipLink = page.locator('.skip-link');
	await skipLink.focus();
	await expect(skipLink).toBeVisible();
	const skipBox = await skipLink.boundingBox();
	expect(skipBox).not.toBeNull();
	expect(skipBox!.x).toBeGreaterThanOrEqual(0);
	expect(skipBox!.y).toBeGreaterThanOrEqual(20);
	expect(skipBox!.y + skipBox!.height).toBeLessThanOrEqual(568);

	await page.locator('nav.app-nav .nav-list').getByRole('link', { name: 'Settings', exact: true }).click();
	await page.waitForURL('**/settings');
	await expect(page.getByRole('heading', { level: 1, name: 'Settings' })).toBeVisible();
	expect(
		await page.evaluate(
			() => document.documentElement.scrollWidth - document.documentElement.clientWidth
		)
	).toBeLessThanOrEqual(0);
	const buttons = page.locator('main .button');
	for (let index = 0; index < (await buttons.count()); index += 1) {
		const button = await buttons.nth(index).boundingBox();
		expect(button).not.toBeNull();
		expect(button!.x).toBeGreaterThanOrEqual(0);
		expect(button!.x + button!.width).toBeLessThanOrEqual(320);
	}

	const removeDownloads = page.getByRole('button', { name: 'Remove downloads' });
	await removeDownloads.focus();
	await expect(removeDownloads).toBeFocused();
	const removeBox = await removeDownloads.boundingBox();
	const playerBox = await page.locator('.player').boundingBox();
	const playerControlBox = await page.locator('.player .play').boundingBox();
	const navBox = await page.locator('nav.app-nav').boundingBox();
	expect(removeBox).not.toBeNull();
	expect(playerBox).not.toBeNull();
	expect(playerControlBox).not.toBeNull();
	expect(navBox).not.toBeNull();
	expect(removeBox!.y + removeBox!.height).toBeLessThanOrEqual(playerBox!.y + 0.5);
	expect(playerControlBox!.y + playerControlBox!.height).toBeLessThanOrEqual(
		navBox!.y + 0.5
	);

	await page.evaluate(() => window.scrollTo(0, 0));
	await context.setOffline(true);
	const offlineLine = page.locator('.offline-line');
	await expect(offlineLine).toBeVisible();
	expect(
		await offlineLine.evaluate(
				(element) => getComputedStyle(element.closest('.status-dock') ?? element).position
			)
	).toBe('fixed');
	const lineBox = await offlineLine.boundingBox();
	expect(lineBox).not.toBeNull();
	expect(lineBox!.x).toBeGreaterThanOrEqual(0);
	expect(lineBox!.x + lineBox!.width).toBeLessThanOrEqual(320);
	expect(lineBox!.y).toBeGreaterThanOrEqual(20);
	await expect(page.locator('.status-card')).toHaveCount(0);
	expect(
		await page.evaluate(
			() => document.documentElement.scrollWidth - document.documentElement.clientWidth
		)
	).toBeLessThanOrEqual(0);
});

test('rotation recomputes safe insets and rail geometry', async ({ page, context }) => {
	await page.setViewportSize({ width: 390, height: 844 });
	await signIn(page);
	await playAlbum(page);
	await page.goto('/library/songs');
	await expect(page.getByRole('heading', { level: 1, name: 'Songs' })).toBeVisible();
	await applyInsets(page, { top: 47, right: 0, bottom: 34, left: 0 });

	const portrait = await shellMetrics(page);
	expect(portrait.nav!.height).toBeCloseTo(94, 0);
	expect(portrait.navLinks).toHaveLength(4);

	await page.setViewportSize({ width: 844, height: 390 });
	await applyInsets(page, { top: 0, right: 44, bottom: 21, left: 44 });
	const landscape = await shellMetrics(page);
	expect(landscape.scrollWidth).toBeLessThanOrEqual(844);
	expect(landscape.navLinks).toHaveLength(4);
	expect(landscape.nav!.x).toBeCloseTo(44, 0);
	expect(landscape.main!.marginLeft).toBeCloseTo(44 + 72, 0);
	expect(landscape.player!.x).toBeCloseTo(44 + 72, 0);
	expect(landscape.player!.right).toBeCloseTo(844 - 44, 0);
	expect(landscape.player!.height).toBeCloseTo(64 + 21, 0);
	expect(landscape.player!.bottom).toBeCloseTo(390, 0);
	const landscapePlay = await page.locator('.player .play').boundingBox();
	expect(landscapePlay).not.toBeNull();
	expect(landscapePlay!.x).toBeGreaterThanOrEqual(44);
	expect(landscapePlay!.x + landscapePlay!.width).toBeLessThanOrEqual(844 - 44);
	expect(landscapePlay!.y + landscapePlay!.height).toBeLessThanOrEqual(390 - 21 + 0.5);

	await context.setOffline(true);
	const offlineLine = page.locator('.offline-line');
	await expect(offlineLine).toBeVisible();
	expect(
		await offlineLine.evaluate(
				(element) => getComputedStyle(element.closest('.status-dock') ?? element).position
			)
	).toBe('fixed');
	const lineBox = await offlineLine.boundingBox();
	expect(lineBox).not.toBeNull();
	expect(lineBox!.x).toBeGreaterThanOrEqual(44);
	expect(lineBox!.x + lineBox!.width).toBeLessThanOrEqual(844 - 44);
	await expect(page.locator('.status-card')).toHaveCount(0);

	await page.setViewportSize({ width: 390, height: 844 });
	await applyInsets(page, { top: 47, right: 0, bottom: 34, left: 0 });
	const rotatedBack = await shellMetrics(page);
	expect(rotatedBack.nav!.bottom).toBeCloseTo(844, 0);
	expect(rotatedBack.nav!.height).toBeCloseTo(94, 0);
	expect(rotatedBack.player!.bottom).toBeCloseTo(rotatedBack.nav!.y, 0);
	expect(rotatedBack.player!.height).toBeCloseTo(64, 0);
});
