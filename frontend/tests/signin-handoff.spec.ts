import { expect, test, type Page } from '@playwright/test';
import { e2ePassword, e2eUsername } from './e2e-env.ts';

// The first sign-in can wait several seconds for the server to build the
// library projection. The sign-in → "Preparing your music…" → Home handoff is
// the one place the page used to jump, so it carries its own layout-shift gate.

function projectionBuilding(): { status: number; headers: Record<string, string>; body: string } {
	return {
		status: 503,
		headers: { 'Content-Type': 'application/json', 'Retry-After': '0' },
		body: JSON.stringify({
			error: { code: 'projection_building', message: 'Preparing your music…', retryable: true }
		})
	};
}

async function observeShifts(page: Page): Promise<void> {
	await page.addInitScript(() => {
		const w = window as unknown as {
			__shifts: { value: number; at: number; sources: string[] }[];
		};
		w.__shifts = [];
		const label = (node: Node | null): string => {
			if (!(node instanceof Element)) return String(node?.nodeName ?? 'unknown');
			const cls = typeof node.className === 'string' ? node.className.trim().split(/\s+/)[0] : '';
			return `${node.tagName.toLowerCase()}${node.id ? `#${node.id}` : ''}${cls ? `.${cls}` : ''}`;
		};
		new PerformanceObserver((list) => {
			for (const entry of list.getEntries() as unknown as {
				hadRecentInput: boolean;
				value: number;
				startTime: number;
				sources?: { node: Node | null }[];
			}[]) {
				if (entry.hadRecentInput) continue;
				w.__shifts.push({
					value: entry.value,
					at: entry.startTime,
					sources: (entry.sources ?? []).map((source) => label(source.node))
				});
			}
		}).observe({ type: 'layout-shift', buffered: true });
	});
}

for (const viewport of [
	// 320 × 568: the form is taller than the screen and scrolls to the focused
	// field; the mark must still stay put when the form is replaced.
	{ name: 'short phone', width: 320, height: 568 },
	{ name: 'phone', width: 390, height: 844 },
	{ name: 'desktop', width: 1440, height: 900 }
]) {
	test(`sign-in handoff through a slow projection build does not shift (${viewport.name})`, async ({
		page
	}) => {
		test.setTimeout(60_000);
		await page.setViewportSize({ width: viewport.width, height: viewport.height });
		await observeShifts(page);

		let homeCalls = 0;
		await page.route('**/api/v1/home*', async (route) => {
			homeCalls += 1;
			if (homeCalls <= 4) {
				await route.fulfill(projectionBuilding());
				return;
			}
			await route.continue();
		});

		await page.goto('/setup');
		const submit = page.getByRole('button', { name: 'Sign in' });
		await submit.waitFor({ state: 'visible' });
		await page.getByLabel('Username').fill(e2eUsername);
		await page.getByLabel('Password').fill(e2ePassword);
		// Playwright scrolls the button into view before it clicks; a person's
		// tap is already there. Do it now so the swap is the only thing measured.
		await submit.scrollIntoViewIfNeeded();
		await page.waitForTimeout(300);
		const baseline = await page.evaluate(() => performance.now());
		const markBefore = await page.locator('.music-mark').boundingBox();
		// The short phone really is scrolled by now; that is what this guards.
		if (viewport.height < 700) {
			expect(await page.evaluate(() => window.scrollY)).toBeGreaterThan(0);
		}
		await submit.click();

		const preparing = page.getByRole('heading', { level: 1, name: 'Preparing your music…' });
		await expect(preparing).toBeVisible();
		// The form → Preparing swap keeps the mark where it was.
		const markAfter = await page.locator('.music-mark').boundingBox();
		expect(markBefore).not.toBeNull();
		expect(markAfter).not.toBeNull();
		expect(Math.abs(markAfter!.y - markBefore!.y)).toBeLessThanOrEqual(1);
		const mark = { before: markBefore!.y, after: markAfter!.y };
		await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible({
			timeout: 30_000
		});
		await page.waitForTimeout(800);
		expect(homeCalls).toBeGreaterThanOrEqual(5);

		const shifts = await page.evaluate(
			(since) =>
				(window as unknown as { __shifts: { value: number; at: number; sources: string[] }[] })
					.__shifts.filter((entry) => entry.at >= since),
			baseline
		);
		const total = shifts.reduce((sum, entry) => sum + entry.value, 0);
		expect(total, JSON.stringify({ mark, shifts })).toBeLessThanOrEqual(0.0001);
	});
}
