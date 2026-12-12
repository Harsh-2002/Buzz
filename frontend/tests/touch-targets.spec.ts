import { expect, test, type Page } from '@playwright/test';
import { e2ePassword, e2eUsername, isComposed } from './e2e-env.ts';

test.skip(isComposed, 'Touch emulation against the fixture app.');

// Small inline links (the artist under a song, album and artist chips) are
// drawn small but must hit-test as a 44 px target on a touch screen without
// moving the layout and without taking the row's own play tap.

async function signIn(page: Page): Promise<void> {
	await page.goto('/setup');
	await page.getByLabel('Username').fill(e2eUsername);
	await page.getByLabel('Password').fill(e2ePassword);
	await page.getByRole('button', { name: 'Sign in' }).click();
	await page.waitForURL('/');
	await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
}

/** The vertical span, in px, around an element that still hit-tests to it. */
async function hitHeight(page: Page, selector: string, index: number): Promise<{ box: number; hit: number }> {
	return page.evaluate(
		({ selector, index }) => {
			const el = document.querySelectorAll(selector)[index] as HTMLElement;
			el.scrollIntoView({ block: 'center' });
			const r = el.getBoundingClientRect();
			const x = r.left + r.width / 2;
			const owns = (node: Element | null) => Boolean(node && (node === el || el.contains(node)));
			const step = 0.5;
			let up = 0;
			while (up < 40 && owns(document.elementFromPoint(x, r.top - up - step))) up += step;
			let down = 0;
			while (down < 40 && owns(document.elementFromPoint(x, r.bottom + down + step))) down += step;
			return { box: r.height, hit: r.height + up + down };
		},
		{ selector, index }
	);
}

for (const viewport of [
	{ width: 390, height: 844 },
	{ width: 320, height: 568 }
]) {
	test.describe(`touch targets at ${viewport.width}px`, () => {
		test.use({ viewport, hasTouch: true, isMobile: true });

		test('artist links in song rows hit-test as 44 px and leave the row play tap alone', async ({
			page
		}) => {
			await signIn(page);
			await page.goto('/library/songs');
			const links = page.locator('.track-row .artist-link');
			await expect(links.first()).toBeVisible();
			const count = Math.min(await links.count(), 5);
			expect(count).toBeGreaterThan(1);

			for (let index = 0; index < count; index += 1) {
				const { box, hit } = await hitHeight(page, '.track-row .artist-link', index);
				// The drawn line stays small; the target is 44 px (half a pixel of
				// sampling slack).
				expect(box).toBeLessThan(24);
				expect(hit, `artist link ${index}`).toBeGreaterThanOrEqual(43.5);
			}

			// Row play stays primary: the title and the row's left edge belong to
			// the play button; only the artist text and its margin belong to the link.
			const probe = await page.evaluate(() => {
				const link = document.querySelectorAll('.track-row .artist-link')[1] as HTMLElement;
				link.scrollIntoView({ block: 'center' });
				const row = link.closest('.track-row') as HTMLElement;
				const next = row.nextElementSibling as HTMLElement | null;
				const lr = link.getBoundingClientRect();
				const title = row.querySelector('.title-label') as HTMLElement;
				const tr = title.getBoundingClientRect();
				const owner = (x: number, y: number) => {
					const node = document.elementFromPoint(x, y);
					if (node?.closest('a.artist-link')) return 'link';
					if (node?.closest('.row-play')) return 'play';
					return node?.className?.toString() ?? 'none';
				};
				const x = lr.left + Math.min(lr.width, 40) / 2;
				const nextTitle = next?.querySelector('.title-label')?.getBoundingClientRect();
				return {
					artistText: owner(lr.left + lr.width / 2, lr.top + lr.height / 2),
					titleCentre: owner(x, tr.top + tr.height / 2),
					titleAboveLink: owner(x, lr.top - 11),
					rowLeft: owner(row.getBoundingClientRect().left + 14, lr.top + lr.height / 2),
					nextTitle: nextTitle ? owner(x, nextTitle.top + nextTitle.height / 2) : 'play'
				};
			});
			expect(probe).toEqual({
				artistText: 'link',
				titleCentre: 'play',
				titleAboveLink: 'play',
				rowLeft: 'play',
				nextTitle: 'play'
			});

			// Tapping just under the text, inside the extended area, opens the artist.
			const target = await page.evaluate(() => {
				const link = document.querySelectorAll('.track-row .artist-link')[0] as HTMLElement;
				link.scrollIntoView({ block: 'center' });
				const r = link.getBoundingClientRect();
				return { x: r.left + r.width / 2, y: r.bottom + 10 };
			});
			await page.touchscreen.tap(target.x, target.y);
			await expect(page).toHaveURL(/\/artist\/art-/);
		});

		test('album and genre chips hit-test as 44 px', async ({ page }) => {
			await signIn(page);
			for (const route of ['/album/alb-1', '/artist/art-1']) {
				await page.goto(route);
				const chip = page.locator('a.chip').first();
				await expect(chip).toBeVisible();
				const { box, hit } = await hitHeight(page, 'a.chip', 0);
				expect(box, `${route} chip visual`).toBe(32);
				expect(hit, `${route} chip target`).toBeGreaterThanOrEqual(43.5);
			}
		});
	});
}
