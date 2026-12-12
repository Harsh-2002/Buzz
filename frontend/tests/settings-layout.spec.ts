import { expect, test, type Page } from '@playwright/test';
import { e2ePassword, e2eUsername } from './e2e-env.ts';

async function signIn(page: Page): Promise<void> {
	await page.goto('/setup');
	await page.getByLabel('Username').fill(e2eUsername);
	await page.getByLabel('Password').fill(e2ePassword);
	await page.getByRole('button', { name: 'Sign in', exact: true }).click();
	await page.waitForURL('/');
}

async function openSettings(page: Page): Promise<void> {
	await page.goto('/settings');
	await expect(page.getByRole('heading', { name: 'Account' })).toBeVisible();
	// The profile name and library values have filled in.
	await expect(page.getByTestId('last-refreshed').locator('time')).toBeVisible();
}

interface Geometry {
	main: { left: number; right: number; contentWidth: number };
	sections: { left: number; right: number; width: number };
	columns: number;
	cards: Array<{ id: string; left: number; top: number; index: number }>;
	overflow: number;
}

async function measure(page: Page): Promise<Geometry> {
	return page.evaluate(() => {
		const main = document.querySelector('main#main-content') as HTMLElement;
		const style = getComputedStyle(main);
		const box = main.getBoundingClientRect();
		const pad = parseFloat(style.paddingLeft) + parseFloat(style.paddingRight);
		const sections = document.querySelector('.sections') as HTMLElement;
		const rect = sections.getBoundingClientRect();
		const cards = [...sections.querySelectorAll(':scope > .section')].map((el, index) => {
			const r = el.getBoundingClientRect();
			return { id: el.querySelector('h2')?.textContent?.trim() ?? '', left: Math.round(r.left), top: r.top + scrollY, index };
		});
		return {
			main: { left: box.left, right: box.right, contentWidth: box.width - pad },
			sections: { left: rect.left, right: rect.right, width: rect.width },
			columns: new Set(cards.map((card) => card.left)).size,
			cards,
			overflow: document.documentElement.scrollWidth - document.documentElement.clientWidth
		};
	});
}

// One sign-in per group, one page, and the window resized between checks: the
// production login limiter allows only a few sign-ins per user every 5 minutes,
// and these tests also run against the Go server.
test.describe.serial('settings layout on wide windows', () => {
	let page: Page;

	test.beforeAll(async ({ browser, baseURL }) => {
		const context = await browser.newContext({ baseURL, ignoreHTTPSErrors: true, viewport: { width: 1440, height: 900 } });
		page = await context.newPage();
		await page.addInitScript(() => {
			(window as unknown as { __cls: number }).__cls = 0;
			new PerformanceObserver((list) => {
				for (const entry of list.getEntries() as unknown as Array<{ value: number; hadRecentInput: boolean }>) {
					if (!entry.hadRecentInput) (window as unknown as { __cls: number }).__cls += entry.value;
				}
			}).observe({ type: 'layout-shift', buffered: true });
		});
		await signIn(page);
	});

	test.afterAll(async () => {
		await page.context().close();
	});

	for (const [width, columns] of [
		[1280, 2],
		[1440, 2],
		[1760, 3],
		[1920, 3],
		[2560, 3]
	] as const) {
		test(`${width}px: ${columns} columns use the width with equal gutters`, async () => {
			await page.setViewportSize({ width, height: 1000 });
			await openSettings(page);
			const g = await measure(page);

			expect(g.columns).toBe(columns);
			expect(g.overflow).toBeLessThanOrEqual(0);
			// The content spans most of the main area (the 1920 px frame caps it).
			expect(g.sections.width / g.main.contentWidth).toBeGreaterThanOrEqual(0.85);
			expect(g.sections.width).toBeLessThanOrEqual(1920 + 1);
			// Right gutter equals left gutter: from the main area's edges.
			const left = g.sections.left - g.main.left;
			const right = g.main.right - g.sections.right;
			expect(Math.abs(left - right)).toBeLessThanOrEqual(2);
			// Right gutter of the page = the window edge minus the content.
			expect(Math.abs(width - g.sections.right - right)).toBeLessThanOrEqual(1);
		});
	}

	test('the DOM order is the reading order down each column, and Account leads', async () => {
		await page.setViewportSize({ width: 1760, height: 1000 });
		await openSettings(page);
		const g = await measure(page);
		expect(g.cards.map((card) => card.id)).toEqual([
			'Account',
			'Appearance',
			'Playback',
			'Devices',
			'Library',
			'Offline',
			'Downloads',
			'About'
		]);
		const byLeft = new Map<number, typeof g.cards>();
		for (const card of g.cards) byLeft.set(card.left, [...(byLeft.get(card.left) ?? []), card]);
		for (const column of byLeft.values()) {
			const tops = column.map((card) => card.top);
			expect(tops).toEqual([...tops].sort((a, b) => a - b));
			const indices = column.map((card) => card.index);
			expect(indices).toEqual([...indices].sort((a, b) => a - b));
		}
		// Account is the first card of the first column.
		expect(g.cards[0].left).toBe(Math.min(...g.cards.map((card) => card.left)));
		expect(g.cards[0].top).toBe(Math.min(...g.cards.map((card) => card.top)));
		await page.goto('/settings#account');
		await expect(page.locator('#account')).toBeInViewport();
	});

	test('the cards are quiet outlined surfaces, with no nested frames', async () => {
		await page.setViewportSize({ width: 1440, height: 900 });
		await openSettings(page);
		const styles = await page.evaluate(() => {
			const card = document.querySelector('.sections > .section') as HTMLElement;
			const row = card.querySelector(':scope > .row') as HTMLElement;
			const cs = getComputedStyle(card);
			const rs = getComputedStyle(row);
			return {
				cardBorder: cs.borderTopWidth,
				cardRadius: cs.borderTopLeftRadius,
				cardPad: cs.paddingLeft,
				rowBorder: rs.borderTopWidth,
				rowBackground: rs.backgroundColor
			};
		});
		expect(styles.cardBorder).toBe('1px');
		expect(parseFloat(styles.cardRadius)).toBeGreaterThan(0);
		expect(parseFloat(styles.cardPad)).toBeGreaterThanOrEqual(16);
		expect(styles.rowBorder).toBe('0px');
		expect(styles.rowBackground).toBe('rgba(0, 0, 0, 0)');
	});

	test('desktop Settings is the current account row, not an upper item', async () => {
		await page.setViewportSize({ width: 1440, height: 900 });
		await openSettings(page);
		await expect(page.locator('nav.app-nav .nav-list a[href="/settings"]')).toBeHidden();
		const account = page.locator('nav.app-nav .sidebar-foot a.account');
		await expect(account).toBeVisible();
		await expect(account).toHaveAttribute('aria-label', 'Settings');
		await expect(account).toHaveAttribute('aria-current', 'page');
	});

	test('nothing shifts while the account and library values load', async () => {
		await page.setViewportSize({ width: 1440, height: 900 });
		await page.goto('/library/albums');
		await page.goto('/settings');
		await expect(page.getByTestId('last-refreshed').locator('time')).toBeVisible();
		await page.waitForTimeout(800);
		const cls = await page.evaluate(() => (window as unknown as { __cls: number }).__cls);
		expect(cls).toBeLessThan(0.01);
	});
});

test.describe.serial('settings layout on small windows', () => {
	let page: Page;

	test.beforeAll(async ({ browser, baseURL }) => {
		const context = await browser.newContext({ baseURL, ignoreHTTPSErrors: true, viewport: { width: 390, height: 844 } });
		page = await context.newPage();
		await signIn(page);
	});

	test.afterAll(async () => {
		await page.context().close();
	});

	for (const [width, height] of [
		[320, 640],
		[390, 844],
		[768, 1024],
		[1023, 768],
		[1024, 768]
	] as const) {
		test(`${width}px: no horizontal overflow`, async () => {
			await page.setViewportSize({ width, height });
			await openSettings(page);
			const g = await measure(page);
			expect(g.overflow).toBeLessThanOrEqual(0);
			for (const card of g.cards) {
				expect(card.left).toBeGreaterThanOrEqual(0);
			}
			// Phones and tablets keep the single column; 1024 and up use two.
			expect(g.columns).toBe(width >= 1024 ? 2 : 1);
			expect(g.sections.right).toBeLessThanOrEqual(width);
		});
	}

	test('1023px keeps Settings in the upper menu, 1024px moves it to the account row', async () => {
		await page.setViewportSize({ width: 1023, height: 768 });
		await openSettings(page);
		const upper = page.locator('nav.app-nav .nav-list a[href="/settings"]');
		await expect(upper).toBeVisible();
		await expect(upper).toHaveAttribute('aria-current', 'page');
		await expect(page.locator('nav.app-nav .sidebar-foot a.account')).toBeHidden();

		await page.setViewportSize({ width: 1024, height: 768 });
		await expect(upper).toBeHidden();
		const account = page.locator('nav.app-nav .sidebar-foot a.account');
		await expect(account).toBeVisible();
		await expect(account).toHaveAttribute('aria-current', 'page');
	});

	test('large text at 320px does not overflow either', async () => {
		await page.setViewportSize({ width: 320, height: 568 });
		await openSettings(page);
		await page.addStyleTag({ content: 'html { font-size: 200%; --safe-left: 12px; --safe-right: 12px; }' });
		const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
		expect(overflow).toBeLessThanOrEqual(0);
	});

	test('phones keep the plain single-column sections without card frames', async () => {
		await page.setViewportSize({ width: 390, height: 844 });
		await page.goto('/settings');
		await expect(page.getByRole('heading', { name: 'Account' })).toBeVisible();
		const border = await page.evaluate(
			() => getComputedStyle(document.querySelector('.sections > .section') as HTMLElement).borderTopWidth
		);
		expect(border).toBe('0px');
	});
});
