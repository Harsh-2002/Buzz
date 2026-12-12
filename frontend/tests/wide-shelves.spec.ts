import { expect, test, type Page } from '@playwright/test';
import { e2ePassword, e2eUsername } from './e2e-env.ts';

// Runs only under playwright.wide.config.ts, against the derived wide-seed
// library: 28 extra single-track albums newer than the canonical seed, so
// Home's Recently added shelf carries a full 24 items. Wide windows must
// show a full first row of whole cards (no dead space on the right) and
// scroll the remainder sideways with arrows, keys, or touch.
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

function recentlyAdded(page: Page) {
	return page.locator('section.shelf', {
		has: page.getByRole('heading', { level: 2, name: 'Recently added' })
	});
}

for (const width of [1440, 1680, 1920, 2560]) {
	test.describe(`${width}px window`, () => {
		test.use({ viewport: { width, height: 950 } });

		test('the first shelf row fills the content frame', async ({ page }) => {
			await signIn(page);
			const shelf = recentlyAdded(page);
			const cards = shelf.locator('.rail > *');
			await expect(cards).toHaveCount(24);
			const { left, right } = await page.locator('.page-frame').evaluate((node) => {
				const box = node.getBoundingClientRect();
				return { left: box.left, right: box.right };
			});
			const geo = await shelf.locator('.rail').evaluate((rail) => {
				const style = getComputedStyle(rail);
				return {
					cardRects: [...rail.querySelectorAll(':scope > *')].map((node) => {
						const rect = node.getBoundingClientRect();
						return { left: rect.left, right: rect.right, width: rect.width };
					}),
					gap: parseFloat(style.columnGap)
				};
			});
			const fullyVisible = geo.cardRects.filter(
				(rect) => rect.right <= right + 2 && rect.left >= left - 2
			);
			expect(fullyVisible.length).toBeGreaterThanOrEqual(3);
			const lastRight = Math.max(...fullyVisible.map((rect) => rect.right));
			// The row is full: the last whole card ends at the content edge,
			// allowing only the next card's worth of peek.
			expect(right - lastRight).toBeLessThanOrEqual(geo.cardRects[0].width + geo.gap + 2);
			expect(right - lastRight).toBeGreaterThanOrEqual(-2);
			const overflow = await page.evaluate(
				() => document.documentElement.scrollWidth - document.documentElement.clientWidth
			);
			expect(overflow).toBeLessThanOrEqual(0);
		});
	});
}

test.describe('1920px scrolling', () => {
	test.use({ viewport: { width: 1920, height: 950 } });

	test('arrows scroll the rail, hide at the ends, and keys scroll too', async ({ page }) => {
		await signIn(page);
		const shelf = recentlyAdded(page);
		await expect(shelf.locator('.rail > *')).toHaveCount(24);
		await shelf.scrollIntoViewIfNeeded();
		const rail = shelf.locator('.rail');
		const scrollRight = shelf.getByRole('button', { name: 'Scroll right' });
		const scrollLeft = shelf.getByRole('button', { name: 'Scroll left' });
		// At the start: left is hidden (disabled), right is armed but quiet.
		await expect(scrollLeft).toBeDisabled();
		await expect(scrollRight).toBeEnabled();
		await page.mouse.move(8, 8);
		await expect
			.poll(() => scrollRight.evaluate((node) => getComputedStyle(node).opacity))
			.toBe('0');
		await shelf.hover();
		await expect
			.poll(() => scrollRight.evaluate((node) => getComputedStyle(node).opacity))
			.toBe('1');
		await scrollRight.click();
		await expect.poll(() => rail.evaluate((node) => node.scrollLeft)).toBeGreaterThan(0);
		await expect(scrollLeft).toBeEnabled();

		for (let i = 0; i < 6; i += 1) {
			if (await scrollRight.isDisabled()) break;
			await scrollRight.click();
			await page.waitForTimeout(350);
		}
		await expect
			.poll(() =>
				rail.evaluate(
					(node) => node.scrollLeft + node.clientWidth >= node.scrollWidth - 4
				)
			)
			.toBe(true);
		await expect(scrollRight).toBeDisabled();

		await rail.focus();
		const before = await rail.evaluate((node) => node.scrollLeft);
		await page.keyboard.press('ArrowLeft');
		await expect
			.poll(() => rail.evaluate((node) => node.scrollLeft))
			.toBeLessThan(before);

		// No visible scrollbar on the rail.
		expect(await rail.evaluate((node) => getComputedStyle(node).scrollbarWidth)).toBe('none');
	});

	test('load keeps CLS near zero and defers off-screen art', async ({ page }) => {
		const artRequests: string[] = [];
		page.on('request', (request) => {
			if (request.url().includes('/art/alb-2')) artRequests.push(request.url());
		});
		await page.addInitScript(() => {
			const holder = window as unknown as { __cls: number };
			holder.__cls = 0;
			new PerformanceObserver((list) => {
				for (const entry of list.getEntries()) {
					const shift = entry as PerformanceEntry & {
						value: number;
						hadRecentInput: boolean;
					};
					if (!shift.hadRecentInput) holder.__cls += shift.value;
				}
			}).observe({ type: 'layout-shift', buffered: false });
		});
		await signIn(page);
		await expect(recentlyAdded(page).locator('.rail > *')).toHaveCount(24);
		await page.waitForTimeout(800);
		const cls = await page.evaluate(
			() => (window as unknown as { __cls: number }).__cls
		);
		expect(cls).toBeLessThanOrEqual(0.001);
		const fetched = new Set(
			artRequests.map((url) => url.match(/alb-2\d\d/)?.[0]).filter(Boolean)
		);
		// Only the visible (plus near) cards fetched art; the far end did not.
		expect(fetched.size).toBeLessThan(24);
		expect(fetched.has('alb-228')).toBe(false);
	});
});

test.describe('phone 390px', () => {
	test.use({ viewport: { width: 390, height: 844 } });

	test('the rail keeps peeking cards, scrolls, and shows no arrows', async ({ page }) => {
		await signIn(page);
		const shelf = recentlyAdded(page);
		await expect(shelf.locator('.rail > *')).toHaveCount(24);
		const cardWidth = await shelf
			.locator('.rail > *')
			.first()
			.evaluate((node) => node.getBoundingClientRect().width);
		expect(cardWidth).toBe(144);
		const arrowDisplay = await shelf.evaluate((section) => {
			const button = section.querySelector<HTMLButtonElement>('.rail-arrow-next');
			return button ? getComputedStyle(button).display : 'missing';
		});
		expect(arrowDisplay).toBe('none');
		const rail = shelf.locator('.rail');
		await rail.evaluate((node) => {
			node.scrollLeft = 300;
		});
		await expect.poll(() => rail.evaluate((node) => node.scrollLeft)).toBeGreaterThan(0);
	});
});
