import { expect, test, type Page } from '@playwright/test';
import { e2ePassword, e2eUsername, isComposed } from './e2e-env.ts';

test.skip(isComposed, 'Geometry against the fixture app.');

// The sidebar's pinned block is divider, New playlist, Liked Songs. The space
// above New playlist (below the divider) must equal the space below it.

async function signIn(page: Page): Promise<void> {
	await page.goto('/setup');
	await page.getByLabel('Username').fill(e2eUsername);
	await page.getByLabel('Password').fill(e2ePassword);
	await page.getByRole('button', { name: 'Sign in' }).click();
	await page.waitForURL('/');
	await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
}

for (const viewport of [
	{ width: 1440, height: 900 },
	{ width: 1280, height: 800 }
]) {
	test(`the sidebar spaces New playlist evenly (${viewport.width}px)`, async ({ page }) => {
		await page.setViewportSize(viewport);
		await signIn(page);
		const gaps = await page.evaluate(() => {
			const box = (selector: string) =>
				document.querySelector(selector)?.getBoundingClientRect() ?? null;
			const divider = box('.sidebar-pins .divider');
			const create = box('.sidebar-pins .new-playlist');
			const liked = box('.sidebar-pins .liked');
			if (!divider || !create || !liked) return null;
			return {
				above: create.top - divider.bottom,
				below: liked.top - create.bottom
			};
		});
		expect(gaps).not.toBeNull();
		expect(gaps!.above).toBeGreaterThan(0);
		expect(Math.abs(gaps!.above - gaps!.below)).toBeLessThanOrEqual(0.5);
	});
}
