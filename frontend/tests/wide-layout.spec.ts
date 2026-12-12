import { expect, test, type Page } from '@playwright/test';
import { e2ePassword, e2eUsername } from './e2e-env.ts';

// Wide desktop windows use the width between the sidebar and the window edge
// with equal, modest gutters (32 px up to 1919, 48 px from 1920). The content
// frame only caps at 1920 px of content and then centres, so a 1440-2160 px
// window has no dead strip beside the content. The fixture library has 6 albums
// and 24 songs; Home's "Recently added" shelf fills from those 24.
const SIDEBAR = 232;
const RAIL = 72;
const CAP = 1920;

async function signIn(page: Page): Promise<void> {
	await page.goto('/setup');
	const button = page.getByRole('button', { name: 'Sign in' });
	await button.waitFor({ state: 'visible' });
	await page.getByLabel('Username').fill(e2eUsername);
	await page.getByLabel('Password').fill(e2ePassword);
	await button.click();
	await page.waitForURL('/');
	await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
}

function gutterFor(width: number): number {
	return width >= 1920 ? 48 : 32;
}

/** Left and right edges of the content frame, and the viewport width. */
async function frameEdges(page: Page): Promise<{ left: number; right: number; vw: number }> {
	return page.locator('.page-frame').evaluate((node) => {
		const box = node.getBoundingClientRect();
		return { left: box.left, right: box.right, vw: document.documentElement.clientWidth };
	});
}

async function expectNoOverflow(page: Page): Promise<void> {
	const overflow = await page.evaluate(
		() => document.documentElement.scrollWidth - document.documentElement.clientWidth
	);
	expect(overflow).toBeLessThanOrEqual(0);
}

for (const width of [1440, 1680, 1920, 2560]) {
	test.describe(`${width}px window`, () => {
		test.use({ viewport: { width, height: 900 } });

		test('the content frame fills the width with equal gutters; only a wide window centres it', async ({
			page
		}) => {
			await signIn(page);
			for (const path of ['/', '/library/albums', '/library/songs', '/search', '/queue']) {
				if (path !== '/') await page.goto(path);
				await expect(page.locator('.page-frame')).toBeVisible();
				const { left, right, vw } = await frameEdges(page);
				const gutter = gutterFor(width);
				const available = vw - SIDEBAR - 2 * gutter;
				if (available <= CAP) {
					expect(Math.abs(left - (SIDEBAR + gutter)), path).toBeLessThanOrEqual(2);
					expect(Math.abs(vw - right - gutter), path).toBeLessThanOrEqual(2);
				} else {
					// Wider than the cap: centred, so both sides have the same strip.
					expect(Math.abs(right - left - CAP), path).toBeLessThanOrEqual(2);
					expect(Math.abs(left - SIDEBAR - (vw - right)), path).toBeLessThanOrEqual(2);
				}
				await expectNoOverflow(page);
			}
		});

		test('Home: See all ends on the gutter and the shelf shows whole cards', async ({ page }) => {
			await signIn(page);
			const { left, right } = await frameEdges(page);
			const shelf = page.locator('section.shelf', {
				has: page.getByRole('heading', { level: 2, name: 'Recently added' })
			});
			const seeAll = shelf.getByRole('link', { name: 'See all' });
			// The link's box grows 12 px past its text for the hit area; the
			// text itself sits on the frame's right edge.
			const edge = await seeAll.evaluate((node) => {
				const style = getComputedStyle(node);
				return node.getBoundingClientRect().right - parseFloat(style.paddingRight);
			});
			expect(Math.abs(edge - right)).toBeLessThanOrEqual(2);
			const title = await shelf
				.getByRole('heading', { level: 2 })
				.evaluate((node) => node.getBoundingClientRect().left);
			expect(Math.abs(title - left)).toBeLessThanOrEqual(2);

			// Cards: a whole number of columns spans the shelf's full width.
			const card = await shelf
				.locator('.rail > *')
				.first()
				.evaluate((node) => {
					const rail = node.parentElement as HTMLElement;
					const style = getComputedStyle(rail);
					const cols = Number(style.getPropertyValue('--cols'));
					const gap = parseFloat(style.columnGap);
					const inner =
						rail.getBoundingClientRect().width -
						parseFloat(style.paddingLeft) -
						parseFloat(style.paddingRight);
					return { width: node.getBoundingClientRect().width, cols, gap, inner };
				});
			expect(card.cols).toBeGreaterThanOrEqual(5);
			expect(card.width).toBeGreaterThanOrEqual(190);
			expect(card.width).toBeLessThanOrEqual(270);
			expect(Math.abs(card.width * card.cols + card.gap * (card.cols - 1) - card.inner)).toBeLessThanOrEqual(2);
			await expectNoOverflow(page);
		});

		test('Songs rows: the album is its own column and the actions end on the gutter', async ({
			page
		}) => {
			await signIn(page);
			await page.goto('/library/songs');
			const row = page.locator('.track-row').first();
			await expect(row).toBeVisible();
			const { right } = await frameEdges(page);
			const geometry = await row.evaluate((node) => {
				const box = node.getBoundingClientRect();
				const style = getComputedStyle(node);
				const title = node.querySelector('.title-label')!.getBoundingClientRect();
				const album = node.querySelector('.album')!.getBoundingClientRect();
				const duration = node.querySelector('.duration')!.getBoundingClientRect();
				const artist = node.querySelector('.artist-link')!.getBoundingClientRect();
				return {
					rowLeft: box.left,
					rowRight: box.right,
					pad: parseFloat(style.paddingRight),
					titleLeft: title.left,
					titleTop: title.top,
					artistLeft: artist.left,
					artistTop: artist.top,
					albumLeft: album.left,
					albumRight: album.right,
					durationRight: duration.right
				};
			});
			expect(Math.abs(geometry.rowRight - right)).toBeLessThanOrEqual(2);
			expect(Math.abs(geometry.durationRight - (right - geometry.pad))).toBeLessThanOrEqual(2);
			// Artist sits under the title; the album is a column well to the right.
			expect(Math.abs(geometry.artistLeft - geometry.titleLeft)).toBeLessThanOrEqual(1);
			expect(geometry.artistTop).toBeGreaterThan(geometry.titleTop);
			expect(geometry.albumLeft).toBeGreaterThan(
				geometry.rowLeft + (geometry.rowRight - geometry.rowLeft) * 0.4
			);
			expect(geometry.albumRight).toBeLessThan(geometry.durationRight - 100);

			// Every row has the same album column.
			const lefts = await page
				.locator('.track-row .album')
				.evaluateAll((nodes) =>
					nodes.slice(0, 8).map((node) => Math.round(node.getBoundingClientRect().left))
				);
			expect(new Set(lefts).size).toBe(1);
		});

		test('Albums grid fills the frame and opening Songs does not shift the page', async ({
			page
		}) => {
			await signIn(page);
			await page.goto('/library/albums');
			const grid = page.locator('.album-grid');
			await expect(grid).toBeVisible();
			const { left, right } = await frameEdges(page);
			const box = await grid.evaluate((node) => {
				const rect = node.getBoundingClientRect();
				return { left: rect.left, right: rect.right };
			});
			expect(Math.abs(box.left - left)).toBeLessThanOrEqual(2);
			expect(Math.abs(box.right - right)).toBeLessThanOrEqual(2);

			await page.evaluate(() => {
				const holder = window as unknown as { __cls: number };
				holder.__cls = 0;
				new PerformanceObserver((list) => {
					for (const entry of list.getEntries()) {
						const shift = entry as PerformanceEntry & { value: number; hadRecentInput: boolean };
						if (!shift.hadRecentInput) holder.__cls += shift.value;
					}
				}).observe({ type: 'layout-shift', buffered: false });
			});
			await page.getByRole('link', { name: 'Songs', exact: true }).first().click();
			await expect(page.locator('.track-row').first()).toBeVisible();
			await page.waitForTimeout(500);
			expect(await page.evaluate(() => (window as unknown as { __cls: number }).__cls)).toBe(0);
		});
	});
}

test.describe('collapsed sidebar', () => {
	test.use({ viewport: { width: 1680, height: 900 } });

	test('the gutters stay equal beside the 72 px rail', async ({ page }) => {
		await page.addInitScript(() => localStorage.setItem('music.sidebar.collapsed', '1'));
		await signIn(page);
		for (const path of ['/', '/library/songs']) {
			if (path !== '/') await page.goto(path);
			const { left, right, vw } = await frameEdges(page);
			expect(Math.abs(left - (RAIL + 32))).toBeLessThanOrEqual(2);
			expect(Math.abs(vw - right - 32)).toBeLessThanOrEqual(2);
		}
	});
});
