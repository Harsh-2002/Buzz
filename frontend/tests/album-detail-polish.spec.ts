import { expect, test, type Page } from '@playwright/test';
import type { AlbumDetail } from '../src/lib/api/types.ts';
import { e2ePassword, e2eUsername } from './e2e-env.ts';

async function signIn(page: Page): Promise<void> {
	await page.goto('/setup');
	await page.getByLabel('Username').fill(e2eUsername);
	await page.getByLabel('Password').fill(e2ePassword);
	await page.getByRole('button', { name: 'Sign in' }).click();
	await page.waitForURL('/');
	await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
}

async function settleLayout(page: Page): Promise<void> {
	await page.evaluate(
		() =>
			new Promise<void>((resolve) => {
				requestAnimationFrame(() => requestAnimationFrame(() => resolve()));
			})
	);
}

test.describe('album detail polish', () => {
	test('hides missing track numbers and keeps numbered rows aligned', async ({ page }) => {
		await page.setViewportSize({ width: 390, height: 844 });
		await signIn(page);
		await page.route(/\/api\/v1\/albums\/alb-[16](?:\?|$)/, async (route) => {
			const response = await route.fetch();
			const body: AlbumDetail = await response.json();
			body.tracks[0].trackNumber = 0;
			if (body.id === 'alb-1') {
				body.tracks = body.tracks.slice(0, 1);
				body.trackCount = 1;
			} else {
				body.tracks[1].trackNumber = 7;
			}
			await route.fulfill({ response, json: body });
		});

		await page.goto('/album/alb-1');
		const rows = page.locator('.track-row');
		await expect(rows).toHaveCount(1);
		await expect(rows.first()).toHaveClass(/no-index/);
		await expect(rows.first().locator('.index')).toHaveCount(0);

		await page.goto('/album/alb-6');
		await expect(rows).toHaveCount(4);
		await expect(rows.first().locator('.index')).toHaveText('');
		await expect(rows.nth(1).locator('.index')).toHaveText('7');
		await expect(rows.nth(1).locator('.index')).toBeVisible();
	});

	test('composes artwork, title, actions, and discs at phone, desktop, and landscape sizes', async ({
		page
	}) => {
		await page.setViewportSize({ width: 390, height: 844 });
		await signIn(page);
		await page.goto('/album/alb-6');

		await expect(page.getByRole('heading', { level: 1, name: 'Circuit Bloom' })).toBeVisible();
		await expect(page.locator('.album-hero .meta')).toContainText('2 discs');
		await expect(page.getByRole('heading', { level: 2, name: 'Disc 1' })).toBeVisible();
		await expect(page.getByRole('heading', { level: 2, name: 'Disc 2' })).toBeVisible();
		await expect(page.locator('.track-row')).toHaveCount(4);
		expect(
			(await page.locator('.track-row .title').allTextContents()).map((title) => title.trim())
		).toEqual(['Circuit Bloom', 'Copper Rain', 'Copper Rain (Reprise)', 'Signal Moss']);

		const layouts = [
			{ width: 390, height: 844, layout: 'stacked' as const },
			{ width: 320, height: 568, layout: 'stacked' as const },
			{ width: 1440, height: 1000, layout: 'side' as const },
			{ width: 844, height: 390, layout: 'side' as const }
		];

		for (const layout of layouts) {
			await page.setViewportSize({ width: layout.width, height: layout.height });
			await settleLayout(page);
			const metrics = await page.evaluate(() => {
				const box = (selector: string) => {
					const element = document.querySelector<HTMLElement>(selector);
					if (!element) return null;
					const rect = element.getBoundingClientRect();
					return {
						x: rect.x,
						y: rect.y,
						width: rect.width,
						height: rect.height,
						right: rect.right,
						bottom: rect.bottom
					};
				};
				const heading = document.querySelector<HTMLElement>('.album-hero h1');
				const download = document.querySelector<HTMLElement>('.actions .download-action');
				const main = document.querySelector<HTMLElement>('main');
				const tracks = box('.tracks');
				const related = box('.related');
				return {
					overflow: document.documentElement.scrollWidth - document.documentElement.clientWidth,
					art: box('.album-hero .art'),
					copy: box('.album-hero .copy'),
					actions: box('.actions'),
					statusRow: box('.download-state'),
					play: box('.actions .button--primary'),
					heart: box('.actions .heart'),
					download: box('.actions .download-action'),
					tracks,
					related,
					headingOutline: heading ? getComputedStyle(heading).outlineStyle : null,
					headingSize: heading ? parseFloat(getComputedStyle(heading).fontSize) : 0,
					downloadText: download?.textContent?.trim() ?? '',
					mainPaddingRight: main ? parseFloat(getComputedStyle(main).paddingRight) : 0
				};
			});

			expect(metrics.overflow, `${layout.width}px overflow`).toBeLessThanOrEqual(0);
			expect(metrics.art, `${layout.width}px art`).not.toBeNull();
			expect(metrics.copy, `${layout.width}px copy`).not.toBeNull();
			expect(metrics.actions, `${layout.width}px actions`).not.toBeNull();
			expect(metrics.statusRow, `${layout.width}px status row`).not.toBeNull();
			expect(metrics.play, `${layout.width}px play`).not.toBeNull();
			expect(metrics.heart, `${layout.width}px heart`).not.toBeNull();
			expect(metrics.download, `${layout.width}px download`).not.toBeNull();
			expect(metrics.tracks, `${layout.width}px tracks`).not.toBeNull();
			expect(metrics.related, `${layout.width}px related`).not.toBeNull();

			expect(
				Math.abs(metrics.art!.width - metrics.art!.height),
				`${layout.width}px artwork aspect`
			).toBeLessThan(1.5);

			if (layout.layout === 'stacked') {
				expect(
					metrics.copy!.y,
					`${layout.width}px stacked copy starts below artwork`
				).toBeGreaterThanOrEqual(metrics.art!.bottom - 1);
			} else {
				expect(
					metrics.copy!.x,
					`${layout.width}px copy sits beside artwork`
				).toBeGreaterThanOrEqual(metrics.art!.right - 1);
			}

			expect(metrics.play!.height, `${layout.width}px play target`).toBeGreaterThanOrEqual(44);
			expect(metrics.heart!.height, `${layout.width}px heart target`).toBeGreaterThanOrEqual(44);
			expect(metrics.download!.height, `${layout.width}px download target`).toBeGreaterThanOrEqual(
				44
			);
			expect(metrics.download!.height, `${layout.width}px download is one line`).toBeLessThan(50);
			expect(metrics.downloadText).toBe('Download album');
			// One reserved text line, not a 44 px row: no dead gap under the actions, and
			// the line below it (the hero's bottom padding) is the only space left.
			expect(metrics.statusRow!.height, `${layout.width}px status reserve`).toBeGreaterThanOrEqual(
				17
			);
			expect(metrics.statusRow!.height, `${layout.width}px status reserve is one line`).toBeLessThan(
				24
			);
			expect(
				metrics.statusRow!.y - (metrics.download!.y + metrics.download!.height),
				`${layout.width}px status sits right under the actions`
			).toBeLessThanOrEqual(12);
			expect(
				metrics.actions!.right,
				`${layout.width}px actions stay inside copy`
			).toBeLessThanOrEqual(metrics.copy!.right + 1);
			expect(metrics.headingOutline, `${layout.width}px heading focus ring`).toBe('none');
			// Detail pages share the page-title token (28 px phone, 36 px tablet, 40 px desktop).
			expect(metrics.headingSize, `${layout.width}px title size`).toBeGreaterThanOrEqual(28);
			expect(metrics.headingSize, `${layout.width}px title size is the page title`).toBeLessThanOrEqual(40);
			expect(
				metrics.related!.y - metrics.tracks!.bottom,
				`${layout.width}px related shelf spacing`
			).toBeGreaterThanOrEqual(20);
		}
	});

	test('uses album initials for missing art and fades decoded artwork in', async ({
		browser,
		page
	}) => {
		await page.setViewportSize({ width: 390, height: 844 });
		await signIn(page);
		await page.goto('/album/alb-4');

		const fallbackArt = page.locator('.album-hero .artwork');
		await expect(page.getByRole('heading', { level: 1, name: 'Quiet Geometry' })).toBeVisible();
		await expect(fallbackArt.locator('img')).toHaveCount(0);
		await expect(fallbackArt.locator('.fallback-text')).toHaveText('QG');
		await expect(fallbackArt).toHaveAttribute('aria-label', 'No artwork for Quiet Geometry');

		const origin = new URL(page.url()).origin;
		const state = await page.context().storageState();
		const fresh = await browser.newContext({
			storageState: state,
			viewport: { width: 390, height: 844 }
		});
		try {
			const album = await fresh.newPage();
			await album.route('**/api/v1/art/alb-1*', async (route) => {
				await new Promise((resolve) => setTimeout(resolve, 800));
				await route.continue();
			});
			await album.goto(`${origin}/album/alb-1`);
			const art = album.locator('.album-hero .artwork');
			await expect(album.getByRole('heading', { level: 1, name: 'Glass Meridian' })).toBeVisible();
			await expect(art.locator('img')).toHaveCount(0);
			await expect(art.locator('.fallback-text')).toHaveText('GM');
			await expect(art.locator('img')).toHaveCount(1, { timeout: 5000 });
			await expect(art.locator('img')).toHaveClass(/loaded/);

			const imageStyle = await art.locator('img').evaluate((element) => {
				const style = getComputedStyle(element);
				return {
					objectFit: style.objectFit,
					objectPosition: style.objectPosition,
					transitionDuration: style.transitionDuration
				};
			});
			expect(imageStyle.objectFit).toBe('cover');
			expect(imageStyle.objectPosition).toBe('50% 50%');
			expect(parseFloat(imageStyle.transitionDuration)).toBeGreaterThan(0.1);

			await album.emulateMedia({ reducedMotion: 'reduce' });
			const reducedDuration = await art.locator('img').evaluate((element) => {
				return parseFloat(getComputedStyle(element).transitionDuration);
			});
			expect(reducedDuration).toBeLessThan(0.01);
		} finally {
			await fresh.close();
		}
	});

	test('keeps transfer geometry stable and confirms download removal', async ({ page }) => {
		await page.setViewportSize({ width: 390, height: 844 });
		await signIn(page);
		await page.goto('/album/alb-1');

		const actions = page.locator('.actions');
		const statusRow = page.locator('.download-state');
		const tracks = page.locator('.tracks');
		const beforeActions = await actions.boundingBox();
		const beforeStatus = await statusRow.boundingBox();
		const beforeTracks = await tracks.boundingBox();
		expect(beforeActions).not.toBeNull();
		expect(beforeStatus).not.toBeNull();
		expect(beforeTracks).not.toBeNull();

		let transfers = 0;
		await page.route('**/api/v1/downloads/renditions/*/file', async (route) => {
			transfers += 1;
			if (transfers === 1) await route.abort('failed');
			else await route.continue();
		});

		await page.getByRole('button', { name: 'Download album' }).click();
		await expect(page.getByRole('button', { name: 'Retry download' })).toBeVisible({
			timeout: 30_000
		});
		await expect(page.locator('.download-status')).toContainText('Download failed');
		const failedActions = await actions.boundingBox();
		expect(failedActions).not.toBeNull();
		expect(Math.abs(failedActions!.height - beforeActions!.height)).toBeLessThan(1);
		// The single reserved line absorbs every transfer status: the songs never move.
		expect(Math.abs((await tracks.boundingBox())!.y - beforeTracks!.y)).toBeLessThan(1);

		await page.getByRole('button', { name: 'Retry download' }).click();
		await expect(page.getByText('Downloaded · 4 songs')).toBeVisible({ timeout: 60_000 });

		const afterActions = await actions.boundingBox();
		const afterStatus = await statusRow.boundingBox();
		expect(afterActions).not.toBeNull();
		expect(afterStatus).not.toBeNull();
		expect(Math.abs(afterActions!.height - beforeActions!.height)).toBeLessThan(1);
		expect(Math.abs(afterStatus!.height - beforeStatus!.height)).toBeLessThan(1);
		expect(Math.abs((await tracks.boundingBox())!.y - beforeTracks!.y)).toBeLessThan(1);

		const messages: string[] = [];
		page.on('dialog', async (dialog) => {
			messages.push(dialog.message());
			if (messages.length === 1) await dialog.dismiss();
			else await dialog.accept();
		});

		await page.getByRole('button', { name: 'Remove download' }).click();
		await expect(page.getByText('Downloaded · 4 songs')).toBeVisible();
		expect(messages).toHaveLength(1);
		expect(messages[0]).toContain('Glass Meridian');

		await page.getByRole('button', { name: 'Remove download' }).click();
		await expect(page.getByRole('button', { name: 'Download album' })).toBeVisible({
			timeout: 10_000
		});
		// Idle albums say nothing: the Download album button already does.
		await expect(page.locator('.download-status')).toHaveText(/^\s*$/);
		await expect(page.locator('.status-card')).toHaveCount(0);
		expect(messages).toHaveLength(2);
		await expect(page.getByRole('button', { name: 'Download album' })).toBeFocused();
	});

	test('clamps album actions at 200% text without horizontal overflow', async ({ page }) => {
		await page.setViewportSize({ width: 390, height: 844 });
		await signIn(page);
		await page.goto('/album/alb-1');
		await expect(page.getByRole('heading', { level: 1, name: 'Glass Meridian' })).toBeVisible();
		await page.evaluate(() => {
			document.documentElement.style.fontSize = '32px';
		});
		await settleLayout(page);

		const measure = () =>
			page.evaluate(() => {
				const rect = (selector: string) => {
					const element = document.querySelector<HTMLElement>(selector);
					if (!element) return null;
					const box = element.getBoundingClientRect();
					return {
						left: box.left,
						right: box.right,
						top: box.top,
						bottom: box.bottom,
						width: box.width,
						height: box.height
					};
				};
				return {
					overflow:
						document.documentElement.scrollWidth - document.documentElement.clientWidth,
					copy: rect('.album-hero .copy'),
					actions: rect('.actions'),
					play: rect('.actions .button--primary'),
					download: rect('.actions .download-action'),
					status: rect('.download-status'),
					statusRow: rect('.download-state')
				};
			});

		let metrics = await measure();
		expect(metrics.overflow, 'initial 200% text overflow').toBeLessThanOrEqual(0);
		expect(metrics.copy).not.toBeNull();
		expect(metrics.play).not.toBeNull();
		expect(metrics.download).not.toBeNull();
		expect(metrics.play!.left).toBeGreaterThanOrEqual(metrics.copy!.left - 1);
		expect(metrics.download!.left).toBeGreaterThanOrEqual(metrics.copy!.left - 1);
		expect(metrics.download!.right).toBeLessThanOrEqual(metrics.copy!.right + 1);
		expect(metrics.actions!.right).toBeLessThanOrEqual(metrics.copy!.right + 1);
		expect(metrics.statusRow!.right).toBeLessThanOrEqual(metrics.copy!.right + 1);

		let transfers = 0;
		await page.route('**/api/v1/downloads/renditions/*/file', async (route) => {
			transfers += 1;
			if (transfers === 1) await route.abort('failed');
			else await route.continue();
		});
		await page.getByRole('button', { name: 'Download album' }).click();
		await expect(page.getByRole('button', { name: 'Retry download' })).toBeVisible({
			timeout: 30_000
		});
		await expect(page.locator('.download-status')).toContainText('Download failed');
		metrics = await measure();
		expect(metrics.overflow, 'failed 200% text overflow').toBeLessThanOrEqual(0);
		expect(metrics.status!.right).toBeLessThanOrEqual(metrics.copy!.right + 1);
		expect(metrics.statusRow!.right).toBeLessThanOrEqual(metrics.copy!.right + 1);

		await page.getByRole('button', { name: 'Retry download' }).click();
		await expect(page.getByText('Downloaded · 4 songs')).toBeVisible({ timeout: 60_000 });
		metrics = await measure();
		expect(metrics.overflow, 'downloaded 200% text overflow').toBeLessThanOrEqual(0);
		expect(metrics.status!.right).toBeLessThanOrEqual(metrics.copy!.right + 1);
		expect(metrics.statusRow!.right).toBeLessThanOrEqual(metrics.copy!.right + 1);
	});

	test('shows the album artist once and preserves guest credits', async ({ page }) => {
		await page.setViewportSize({ width: 390, height: 844 });
		await signIn(page);
		await page.route('**/api/v1/albums/alb-1*', async (route) => {
			const response = await route.fetch();
			const body = await response.json();
			const guest = body.tracks.find((track: { id: string }) => track.id === 'trk-102');
			const missing = body.tracks.find((track: { id: string }) => track.id === 'trk-104');
			guest.artist = { id: 'art-2', name: 'Brine Harbor' };
			missing.artist = null;
			await route.fulfill({ response, json: body });
		});

		await page.goto('/album/alb-1');
		await expect(page.getByRole('heading', { level: 1, name: 'Glass Meridian' })).toBeVisible();
		const rows = page.locator('.track-row');
		await expect(rows.filter({ hasText: 'Glass Meridian' }).first().locator('.meta')).toHaveCount(0);
		await expect(rows.filter({ hasText: 'Paper Orbit' }).first().locator('.meta')).toContainText(
			'Brine Harbor'
		);
		await expect(
			rows.filter({ hasText: 'Meridian Reprise' }).first().locator('.meta')
		).toHaveCount(0);
		await expect(page.locator('.track-row .meta')).toHaveCount(1);
	});

	test('shows an album like failure inline instead of a global popover', async ({ page }) => {
		await page.setViewportSize({ width: 390, height: 844 });
		await signIn(page);
		await page.goto('/album/alb-1');
		await page.route('**/api/v1/albums/alb-1/favorite', async (route) => {
			await route.fulfill({
				status: 500,
				headers: { 'content-type': 'application/json' },
				body: JSON.stringify({
					error: { code: 'server_error', message: 'Could not update this like.', retryable: true }
				})
			});
		});

		const heart = page.locator('.album-hero .heart');
		const status = page.locator('.album-hero .download-status');
		const initialPressed = (await heart.getAttribute('aria-pressed')) === 'true';
		await heart.click();
		await expect(status).toHaveText('Like couldn’t be updated. Try again.');
		await expect(heart).toHaveClass(/failed/);
		await expect(heart).toHaveAttribute('aria-label', /Like couldn’t be updated/);
		await expect(page.locator('.status-card')).toHaveCount(0);

		await page.unroute('**/api/v1/albums/alb-1/favorite');
		await heart.click();
		await expect(status).toHaveText(/^\s*$/);
		// Put the album like back for later specs sharing this fixture account.
		const restored = page.waitForResponse(
			(response) =>
				response.url().endsWith('/api/v1/albums/alb-1/favorite') &&
				response.request().method() !== 'GET'
		);
		await heart.click();
		expect((await restored).ok()).toBe(true);
		await expect(heart).toHaveAttribute('aria-pressed', String(initialPressed));
	});

	test('does not substitute another track when an offline download is partial', async ({ page }) => {
		await page.setViewportSize({ width: 390, height: 844 });
		await signIn(page);
		await page.goto('/album/alb-6');
		await page.getByRole('button', { name: 'Download album' }).click();
		await expect(page.getByText('Partial · 3 of 4 songs')).toBeVisible({ timeout: 60_000 });

		await page.context().setOffline(true);
		await expect(page.getByText('Partial · 3 of 4 songs')).toBeVisible();
		await page.getByRole('button', { name: 'Play Signal Moss' }).click();
		await expect(page.locator('.album-hero .download-status')).toHaveText(
			"This song isn't downloaded."
		);
		await expect(page.locator('.status-card', { hasText: "This song isn't downloaded." })).toHaveCount(0);
		await expect(page.locator('.player .title')).toHaveText('Nothing playing');
		await page.context().setOffline(false);
	});

	test('states offline availability truthfully and handles an empty album', async ({ page }) => {
		await page.setViewportSize({ width: 390, height: 844 });
		await signIn(page);
		await page.goto('/album/alb-2');
		await expect(page.getByRole('heading', { level: 1, name: 'Tidal Notions' })).toBeVisible();

		await page.context().setOffline(true);
		await expect(page.getByText('Not downloaded. Connect to play or download.')).toBeVisible();
		await expect(page.getByRole('button', { name: 'Play', exact: true })).toBeDisabled();
		await expect(page.getByRole('button', { name: 'Download album' })).toBeDisabled();
		const offlineStatus = await page.locator('.download-state').boundingBox();
		expect(offlineStatus).not.toBeNull();
		expect(offlineStatus!.height).toBeGreaterThanOrEqual(17);

		await page.context().setOffline(false);
		await expect(page.locator('.download-status')).toHaveText(/^\s*$/);

		await page.setViewportSize({ width: 320, height: 568 });
		await page.route('**/api/v1/albums/alb-4*', async (route) => {
			const response = await route.fetch();
			const body = await response.json();
			body.title = 'Quiet Geometry Across the Long Blue Corridor';
			body.artist = null;
			body.year = null;
			body.genres = [];
			body.durationMs = 0;
			body.trackCount = 0;
			body.discCount = 0;
			body.tracks = [];
			await route.fulfill({ response, json: body });
		});
		await page.goto('/album/alb-4');
		await expect(
			page.getByRole('heading', { level: 1, name: 'Quiet Geometry Across the Long Blue Corridor' })
		).toBeVisible();
		await expect(page.getByText('Unknown artist')).toBeVisible();
		await expect(page.locator('.genres')).toHaveCount(0);
		await expect(page.locator('.album-hero .meta')).toHaveText('0 songs');
		await expect(page.getByText('No songs in this album.')).toHaveCount(2);
		await expect(page.getByRole('button', { name: 'Play', exact: true })).toBeDisabled();
		await expect(page.getByRole('button', { name: 'Download album' })).toBeDisabled();
		const overflow = await page.evaluate(
			() => document.documentElement.scrollWidth - document.documentElement.clientWidth
		);
		expect(overflow).toBeLessThanOrEqual(0);
		const geometry = await page.evaluate(() => {
			const rect = (selector: string) => {
				const element = document.querySelector<HTMLElement>(selector);
				if (!element) return null;
				const box = element.getBoundingClientRect();
				return { y: box.y, height: box.height, bottom: box.bottom };
			};
			return {
				heading: rect('.album-hero h1'),
				artist: rect('.album-hero .artist'),
				meta: rect('.album-hero .meta')
			};
		});
		expect(geometry.heading).not.toBeNull();
		expect(geometry.artist).not.toBeNull();
		expect(geometry.meta).not.toBeNull();
		expect(geometry.heading!.height).toBeGreaterThan(30);
		expect(geometry.artist!.y).toBeGreaterThanOrEqual(geometry.heading!.bottom - 1);
		expect(geometry.meta!.y).toBeGreaterThanOrEqual(geometry.artist!.bottom - 1);
	});
});
