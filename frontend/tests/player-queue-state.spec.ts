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

function playerBar(page: Page) {
	return page.getByRole('region', { name: 'Player', exact: true });
}

function startRequests(page: Page): string[] {
	const starts: string[] = [];
	page.on('request', (request) => {
		if (new URL(request.url()).pathname !== '/api/v1/playback/start') return;
		try {
			starts.push((request.postDataJSON() as { trackId?: string }).trackId ?? '');
		} catch {
			// A malformed body is the server's problem, not this assertion helper's.
		}
	});
	return starts;
}

async function openTrackMenu(page: Page, title: string): Promise<void> {
	const row = page.locator('.track-row', { hasText: title }).first();
	await row.locator('summary').click();
	await expect(page.getByRole('menuitem', { name: 'Play', exact: true })).toBeVisible();
}

async function storedTitles(page: Page): Promise<string[]> {
	return page.evaluate(() => {
		const key = Object.keys(localStorage).find((entry) => entry.startsWith('music.queue.'));
		if (!key) return [];
		const stored = JSON.parse(localStorage.getItem(key) ?? '{}') as {
			items?: Array<{ title?: string }>;
		};
		return (stored.items ?? []).map((item) => item.title ?? '');
	});
}

test.describe('shuffle order', () => {
	test.use({ viewport: { width: 1440, height: 900 } });

	test('a queue started while shuffle is on restores its original order when shuffle turns off', async ({
		page
	}) => {
		await page.addInitScript(() => {
			const zeros = (values: Uint8Array | Uint16Array | Uint32Array) => {
				values.fill(0);
				return values;
			};
			Object.defineProperty(crypto, 'getRandomValues', {
				configurable: true,
				value: zeros
			});
		});
		await signIn(page);
		await page.goto('/album/alb-1');
		await page.locator('.album-hero .button--primary', { hasText: 'Play' }).click();
		const bar = playerBar(page);
		const shuffle = bar.getByRole('button', { name: 'Shuffle', exact: true });
		await shuffle.click();
		await expect(shuffle).toHaveAttribute('aria-pressed', 'true');

		// Shuffle is already on when the next queue starts, so the new album's
		// original upcoming order must be captured for the off toggle.
		await page.goto('/album/alb-2');
		await expect(page.locator('.track-row').first()).toBeVisible();
		const order = await page.locator('.track-row .title-label').allTextContents();
		expect(order.length).toBeGreaterThan(1);
		await page.locator('.album-hero .button--primary', { hasText: 'Play' }).click();
		await expect(bar.locator('.title')).toHaveText(order[0]);
		await expect(shuffle).toHaveAttribute('aria-pressed', 'true');
		await expect.poll(async () => (await storedTitles(page)).length).toBe(order.length);
		const shuffled = await storedTitles(page);
		expect(shuffled[0]).toBe(order[0]);
		expect([...shuffled].sort()).toEqual([...order].sort());
		expect(shuffled).not.toEqual(order);

		await shuffle.click();
		await expect(shuffle).toHaveAttribute('aria-pressed', 'false');
		await expect.poll(async () => (await storedTitles(page))).toEqual(order);
	});
});

test.describe('queue persistence', () => {
	test.use({ viewport: { width: 1440, height: 900 } });

	test('saves the selected queue before its first stream starts', async ({ page }) => {
		await signIn(page);
		const gate = Promise.withResolvers<void>();
		await page.route('**/api/v1/playback/start', async (route) => {
			await gate.promise;
			await route.continue();
		});
		await page.goto('/album/alb-1');
		await page.locator('.album-hero .button--primary', { hasText: 'Play' }).click();

		// The title and selection update while the start request is still
		// pending; storage must already describe the new queue, not the empty
		// queue persisted when the previous session stopped.
		const bar = playerBar(page);
		await expect(bar.locator('.title')).toHaveText('Glass Meridian');
		expect(await storedTitles(page)).toEqual([
			'Glass Meridian',
			'Paper Orbit',
			'Low Tide Letters',
			'Meridian Reprise'
		]);

		gate.resolve();
		await expect
			.poll(() => page.locator('audio').evaluate((audio: HTMLAudioElement) => !audio.paused), {
				timeout: 10_000
			})
			.toBe(true);
	});
});

test.describe('queue additions with nothing playing', () => {
	test.use({ viewport: { width: 1440, height: 900 } });

	test('Play next becomes the paused current track and survives reload', async ({ page }) => {
		const starts = startRequests(page);
		const errors: string[] = [];
		page.on('pageerror', (error) => errors.push(error.message));
		await signIn(page);
		await page.goto('/album/alb-1');
		await openTrackMenu(page, 'Paper Orbit');
		await page.getByRole('menuitem', { name: 'Play next', exact: true }).click();

		const bar = playerBar(page);
		await expect(bar.locator('.title')).toHaveText('Paper Orbit');
		await expect(bar.getByRole('button', { name: 'Play', exact: true })).toBeVisible();
		await expect
			.poll(() => page.locator('audio').evaluate((audio: HTMLAudioElement) => audio.paused))
			.toBe(true);
		expect(starts).toEqual([]);

		await bar.getByRole('link', { name: 'Queue', exact: true }).click();
		await expect(page.getByRole('heading', { level: 1, name: 'Queue' })).toBeVisible();
		await expect(page.locator('.current h2')).toHaveText('Paper Orbit');
		await expect(page.getByText('Queue is empty')).toHaveCount(0);

		await page.reload();
		await expect(bar.locator('.title')).toHaveText('Paper Orbit');
		await expect(bar.getByRole('button', { name: 'Play', exact: true })).toBeVisible();
		await expect
			.poll(() => page.locator('audio').evaluate((audio: HTMLAudioElement) => audio.paused))
			.toBe(true);
		expect(starts).toEqual([]);
		expect(errors).toEqual([]);

		await bar.locator('.meta').click();
		await page.waitForURL('**/now-playing');
		await expect(page.getByRole('heading', { level: 1, name: 'Paper Orbit' })).toBeVisible();
		await expect(bar.getByRole('button', { name: 'Play', exact: true })).toBeVisible();
	});

	test('Add to queue makes the first added song current, paused, and ready to play', async ({
		page
	}) => {
		const starts = startRequests(page);
		await signIn(page);
		await page.goto('/album/alb-1');
		await openTrackMenu(page, 'Paper Orbit');
		await page.getByRole('menuitem', { name: 'Add to queue', exact: true }).click();

		const bar = playerBar(page);
		await expect(bar.locator('.title')).toHaveText('Paper Orbit');
		await expect(bar.getByRole('button', { name: 'Play', exact: true })).toBeVisible();
		expect(starts).toEqual([]);

		await openTrackMenu(page, 'Low Tide Letters');
		await page.getByRole('menuitem', { name: 'Add to queue', exact: true }).click();
		await expect(bar.locator('.title')).toHaveText('Paper Orbit');
		await expect(bar.getByRole('link', { name: 'Queue', exact: true })).toBeVisible();

		await bar.getByRole('link', { name: 'Queue', exact: true }).click();
		await expect(page.locator('.current h2')).toHaveText('Paper Orbit');
		await expect(page.getByText('Low Tide Letters', { exact: true })).toBeVisible();

		await bar.getByRole('button', { name: 'Play', exact: true }).click();
		await expect.poll(() => starts).toEqual(['trk-102']);
		await expect
			.poll(() => page.locator('audio').evaluate((audio: HTMLAudioElement) => !audio.paused), {
				timeout: 10_000
			})
			.toBe(true);
		await expect(bar.getByRole('button', { name: 'Pause', exact: true })).toBeVisible();
	});

	test('a corrupted stored queue is sanitized instead of crashing the player', async ({ page }) => {
		await signIn(page);
		const accountKey = await page.evaluate(async () => {
			const state = (await (await fetch('/api/v1/auth/state')).json()) as { accountKey: string };
			return state.accountKey;
		});
		await page.addInitScript((key) => {
			const item = {
				id: 'trk-101',
				title: 'Glass Meridian',
				subtitle: 'Aster Vale · Glass Meridian',
				artUrl: '/api/v1/art/alb-1?w=320',
				durationMs: 214_000,
				artistId: 'art-1',
				albumId: 'alb-1',
				track: null,
				source: 'album',
				offline: false,
				unavailable: false,
				disc: 1,
				no: 1
			};
			localStorage.setItem(
				`music.queue.${key}`,
				JSON.stringify({
					items: [
						null,
						{ id: 'broken', title: '' },
						item,
						{ title: 'Missing identity' },
						{ id: 'trk-102', title: 'Paper Orbit', albumId: 42, positionMs: 'later' }
					],
					index: 1,
					positionMs: 'later',
					trackEnded: 'yes'
				})
			);
		}, accountKey);

		await page.reload();
		const bar = playerBar(page);
		await expect(bar.locator('.title')).toHaveText('Glass Meridian');
		await expect(bar.getByRole('button', { name: 'Play', exact: true })).toBeVisible();
		await expect
			.poll(() => page.locator('audio').evaluate((audio: HTMLAudioElement) => audio.paused))
			.toBe(true);

		await bar.getByRole('link', { name: 'Queue', exact: true }).click();
		await expect(page.locator('.current h2')).toHaveText('Glass Meridian');
		await expect(page.getByText('Paper Orbit', { exact: true })).toBeVisible();
	});
});

test.describe('reload during a pending device report', () => {
	test.use({ viewport: { width: 1440, height: 900 } });

	test('a queue advanced and paused inside the debounce window survives reload', async ({
		page
	}) => {
		// Abort every Devices state report: the server keeps the first track
		// while the reload happens, so only a freshness-aware restore
		// (never regress to the older server state) can keep the advanced
		// track. (A pagehide keepalive flush that slips past interception
		// syncs the same state forward instead — either leg keeps Paper
		// Orbit; the pre-fix player regressed to Glass Meridian.) The boot
		// claim afterwards converges the server to the same track.
		await page.route('**/api/v1/devices/me/state', (route) => route.abort());
		await signIn(page);
		await page.goto('/album/alb-1');
		await page.locator('.album-hero .button--primary', { hasText: 'Play' }).click();
		const bar = playerBar(page);
		await expect(bar.locator('.title')).toHaveText('Glass Meridian');
		await bar.getByRole('button', { name: 'Next', exact: true }).click();
		await expect(bar.locator('.title')).toHaveText('Paper Orbit');
		await bar.getByRole('button', { name: 'Pause', exact: true }).click();
		await expect
			.poll(() => page.locator('audio').evaluate((audio: HTMLAudioElement) => audio.paused))
			.toBe(true);

		await page.reload();
		// State reports were aborted: the reloaded player must show its own
		// fresher local state, never the older server queue.
		await expect(bar.locator('.title')).toHaveText('Paper Orbit');
		await expect(bar.getByRole('button', { name: 'Play', exact: true })).toBeVisible();

		await expect
			.poll(async () =>
				page.evaluate(async () => {
					const snap = (await (await fetch('/api/v1/devices')).json()) as {
						playback?: {
							entryId?: string | null;
							queue?: Array<{ entryId: string; trackId: string }>;
						} | null;
					};
					const pb = snap.playback;
					return pb?.queue?.find((entry) => entry.entryId === pb.entryId)?.trackId ?? null;
				})
			)
			.toBe('trk-102');
	});
});
