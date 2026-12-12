import { expect, test, type Page } from '@playwright/test';
import { e2ePassword, e2eUsername } from './e2e-env.ts';

async function signIn(page: Page): Promise<void> {
	await page.goto('/setup');
	await page.getByLabel('Username').fill(e2eUsername);
	await page.getByLabel('Password').fill(e2ePassword);
	await page.getByRole('button', { name: 'Sign in' }).click();
	await page.waitForURL('/');
	await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
	await expect(page.locator('#music-boot')).toHaveCount(0);
}

// The OS lock screen and Control Centre load Media Session artwork themselves.
// iOS cannot read a page's blob: URL (it shows a generic note), so the cover
// is a few small embedded JPEGs with their sizes, made from the cover the
// player already fetched (no second request).
test('the lock-screen cover is an embedded image with its size and type', async ({ page }) => {
	await signIn(page);
	await page.goto('/album/alb-1');
	await page.locator('.album-hero .button--primary', { hasText: 'Play' }).click();
	await expect
		.poll(
			() =>
				page.evaluate(() =>
					(navigator.mediaSession.metadata?.artwork ?? []).map((art) => ({
						jpeg: art.src.startsWith('data:image/jpeg'),
						type: art.type,
						width: Number(/^(\d+)x\1$/.exec(art.sizes ?? '')?.[1] ?? 0)
					}))
				),
			{ timeout: 10_000 }
		)
		.not.toEqual([]);

	// Small first (iOS shows the first image, and older versions only a small
	// one), ascending, every entry a JPEG of a declared size.
	const art = await page.evaluate(() =>
		(navigator.mediaSession.metadata?.artwork ?? []).map((a) => ({
			jpeg: a.src.startsWith('data:image/jpeg'),
			type: a.type,
			width: Number(/^(\d+)x\1$/.exec(a.sizes ?? '')?.[1] ?? 0)
		}))
	);
	expect(art.length).toBeGreaterThanOrEqual(1);
	for (const entry of art) {
		expect(entry.jpeg).toBe(true);
		expect(entry.type).toBe('image/jpeg');
		expect(entry.width).toBeGreaterThan(0);
	}
	expect(art.map((entry) => entry.width)).toEqual([...art.map((entry) => entry.width)].sort((x, y) => x - y));
	expect(art[0].width).toBeLessThanOrEqual(128);

	const meta = await page.evaluate(() => ({
		title: navigator.mediaSession.metadata?.title,
		artist: navigator.mediaSession.metadata?.artist,
		blobs: navigator.mediaSession.metadata?.artwork.filter((a) => a.src.startsWith('blob:')).length
	}));
	expect(meta.title).toBeTruthy();
	expect(meta.artist).toBeTruthy();
	expect(meta.blobs).toBe(0);
});
