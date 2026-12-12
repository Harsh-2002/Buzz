import { expect, test, type Browser, type BrowserContext, type Page } from '@playwright/test';
import { e2ePassword, e2eUsername, isComposed } from './e2e-env.ts';

/**
 * Right-edge geometry for the Library card grids (Albums, Artists, Genres,
 * Playlists and scoped Library search results). Every card — and every box
 * inside it, cover art included — must end at or inside the content frame's
 * right edge. The items carry long unbroken names and no artwork, so cards
 * must shrink to their track instead of pushing past it, at every width and
 * at 200% text. Fixture API only: the items are route-mocked, never the
 * checked-in seed.
 */
test.skip(isComposed, 'Requires the fixture catalog; the composed run covers the Go API.');

const LONG = 'Averylongnamewithoutanyspacesandmorecharacters expansion';
const syncedAt = '2026-12-08T10:00:00Z';

function items(count: number, make: (index: number) => Record<string, unknown>): unknown[] {
	return Array.from({ length: count }, (_, index) => make(index + 1));
}

function album(index: number): Record<string, unknown> {
	return {
		id: `alb-geo-${index}`,
		title: `${LONG} ${index}`,
		artist: { id: 'art-geo', name: LONG },
		year: 2020,
		genres: [],
		trackCount: 1,
		durationMs: 180_000,
		favorite: false,
		artUrl: null,
		addedAt: syncedAt,
		played: false,
		playCount: 0
	};
}

function artist(index: number): Record<string, unknown> {
	return { id: `art-geo-${index}`, name: `${LONG} ${index}`, albumCount: 1, trackCount: 1, artUrl: null };
}

function genre(index: number): Record<string, unknown> {
	return { id: `gen-geo-${index}`, name: `${LONG} ${index}`, albumCount: 1, trackCount: 1 };
}

function playlist(index: number): Record<string, unknown> {
	return {
		id: `pl-geo-${index}`,
		name: `${LONG} ${index}`,
		trackCount: 3,
		owner: 'editable',
		canEdit: true,
		canDelete: true,
		isPublic: null,
		artUrls: [],
		updatedAt: syncedAt
	};
}

async function mockList(page: Page, endpoint: string, values: unknown[]): Promise<void> {
	await page.route(`**/api/v1/${endpoint}*`, async (route) => {
		const url = new URL(route.request().url());
		if (url.pathname !== `/api/v1/${endpoint}`) {
			await route.continue();
			return;
		}
		const offset = Number(url.searchParams.get('offset') ?? 0);
		const limit = Math.min(Number(url.searchParams.get('limit') ?? 60), 100);
		await route.fulfill({
			status: 200,
			headers: { 'Content-Type': 'application/json' },
			body: JSON.stringify({
				items: values.slice(offset, offset + limit),
				offset,
				limit,
				total: values.length,
				hasMore: offset + limit < values.length,
				syncedAt
			})
		});
	});
}

async function signedIn(
	browser: Browser,
	baseURL: string | undefined,
	viewport: { width: number; height: number }
): Promise<{ ctx: BrowserContext; page: Page }> {
	if (!baseURL) throw new Error('Fixture base URL is required.');
	const origin = new URL(baseURL).origin;
	const ctx = await browser.newContext({ baseURL, viewport });
	const login = await ctx.request.post('/api/v1/auth/password', {
		headers: { Origin: origin },
		data: {
			username: e2eUsername,
			password: e2ePassword,
			deviceId: `grid-geometry-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 8)}`
		}
	});
	expect(login.ok(), 'sign in for grid geometry').toBe(true);
	return { ctx, page: await ctx.newPage() };
}

/** Every box inside the grid (cards, covers, titles, subtitles, artwork
 * geometry) ends at or inside the content frame's right edge. */
async function expectGridInsideFrame(page: Page, grid: string, label: string): Promise<void> {
	const report = await page.evaluate((selector) => {
		const frame = document.querySelector('.page-frame')?.getBoundingClientRect();
		const gridEl = document.querySelector(selector);
		if (!frame || !gridEl) return { frameRight: 0, gridRight: 0, violators: ['missing grid'] };
		const frameRight = frame.right;
		const violators: string[] = [];
		for (const el of gridEl.querySelectorAll('*')) {
			const rect = el.getBoundingClientRect();
			if (rect.width === 0 || rect.height === 0) continue;
			const over = rect.right - frameRight;
			if (over > 0.5) {
				const cls =
					typeof (el as HTMLElement).className === 'string'
						? (el as HTMLElement).className
						: el.tagName;
				violators.push(
					`${el.tagName.toLowerCase()}${cls ? `.${cls}` : ''} +${over.toFixed(1)}px "${(el.textContent ?? '').trim().slice(0, 40)}"`
				);
			}
		}
		return { frameRight, gridRight: gridEl.getBoundingClientRect().right, violators };
	}, grid);
	expect(report.violators, `${label}: ${report.violators.slice(0, 6).join(' | ')}`).toEqual([]);
	expect(report.gridRight, `${label}: grid right edge`).toBeLessThanOrEqual(report.frameRight + 0.5);
}

const VIEWPORTS: Array<{ width: number; height: number }> = [
	{ width: 320, height: 568 },
	{ width: 390, height: 844 },
	{ width: 768, height: 1024 },
	{ width: 1024, height: 768 },
	{ width: 1440, height: 900 },
	{ width: 1920, height: 1080 }
];

test('library grid cards end inside the content frame at every width and at 200% text', async ({
	browser,
	baseURL
}) => {
	// Seven width/text combinations, each visiting seven grid routes.
	test.setTimeout(300_000);
	for (const viewport of VIEWPORTS) {
		for (const scale of viewport.width === 320 ? [100, 200] : [100]) {
			const label = `${viewport.width}px @${scale}%`;
			const { ctx, page } = await signedIn(browser, baseURL, viewport);
			try {
				await mockList(page, 'albums', items(24, album));
				await mockList(page, 'artists', items(24, artist));
				await mockList(page, 'genres', items(24, genre));
				await mockList(page, 'playlists', items(24, playlist));
				if (scale === 200) {
					await page.addInitScript(() => {
						const style = document.createElement('style');
						style.textContent = 'html{font-size:200% !important}';
						document.addEventListener('DOMContentLoaded', () => document.head.append(style));
					});
				}

				const routes: Array<{ path: string; grid: string; card: string }> = [
					{ path: '/library/albums', grid: '.album-grid', card: '.album-card' },
					{ path: '/library/artists', grid: '.artist-grid', card: '.artist-card' },
					{ path: '/library/genres', grid: '.genre-grid', card: '.genre-card' },
					{ path: '/library/playlists', grid: '.playlist-grid', card: '.playlist-card' },
					{ path: '/search?q=synthetic&type=albums', grid: '.album-grid', card: '.album-card' },
					{ path: '/search?q=synthetic&type=artists', grid: '.artist-grid', card: '.artist-card' },
					{ path: '/search?q=synthetic&type=genres', grid: '.genre-grid', card: '.genre-card' }
				];
				for (const route of routes) {
					await page.goto(route.path);
					await expect(page.locator(route.card).first(), `${label} ${route.path}`).toBeVisible();
					await expectGridInsideFrame(page, route.grid, `${label} ${route.path}`);
				}
			} finally {
				await ctx.close();
			}
		}
	}
});
