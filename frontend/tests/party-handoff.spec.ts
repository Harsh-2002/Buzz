import { expect, test, type APIRequestContext, type Page } from '@playwright/test';
import { isComposed } from './e2e-env.ts';

test.skip(isComposed, 'Requires the fixture Party and playback APIs.');

async function signIn(context: APIRequestContext, origin: string, username: string): Promise<void> {
	const response = await context.post('/api/v1/auth/password', {
		headers: { Origin: origin },
		data: { username, password: 'fixture', deviceId: `party-handoff-${Date.now()}` }
	});
	expect(response.ok()).toBe(true);
}

async function startPersonalPlayback(page: Page): Promise<void> {
	await page.goto('/album/alb-1');
	await page.locator('.album-hero .button--primary', { hasText: 'Play' }).click();
	await expect(page.locator('.player .title')).toHaveText('Glass Meridian');
	await expect.poll(() => page.evaluate(() => document.querySelector('audio')?.paused)).toBe(false);
	await expect
		.poll(() => page.evaluate(() => document.querySelector('audio')?.getAttribute('src') ?? ''))
		.not.toBe('');
}

async function audioState(page: Page): Promise<{ src: string | null; paused: boolean }> {
	return page.evaluate(() => {
		const audio = document.querySelector('audio');
		if (!audio) throw new Error('audio element missing');
		return { src: audio.getAttribute('src'), paused: audio.paused };
	});
}

test('starting a party keeps the current song audible until the party stream is ready', async ({
	page,
	baseURL
}) => {
	const origin = new URL(baseURL!).origin;
	await signIn(page.request, origin, 'demo-a');
	await startPersonalPlayback(page);
	const stops: string[] = [];
	page.on('request', (request) => {
		const path = new URL(request.url()).pathname;
		if (path.startsWith('/api/v1/playback/')) stops.push(path);
	});

	let releasePlan!: () => void;
	const planGate = new Promise<void>((resolve) => (releasePlan = resolve));
	let notifyRequested!: () => void;
	const planRequested = new Promise<void>((resolve) => (notifyRequested = resolve));
	await page.route('**/api/v1/party/rooms/*/entries/*/audio*', async (route) => {
		notifyRequested();
		await planGate;
		await route.continue();
	});
	try {
		await page.locator('summary[aria-label="More player options"]').click();
		await page.getByRole('menuitem', { name: 'Start a party' }).click();
		await planRequested;
		// While the party audio plan is still resolving, the personal song is
		// untouched: the same source keeps playing and no personal stop fired.
		const during = await audioState(page);
		expect(during.paused).toBe(false);
		expect(during.src ?? '').not.toContain('/api/v1/party/');
		expect(stops).not.toContain('/api/v1/playback/stop');
		releasePlan();
		await expect
			.poll(() => page.evaluate(() => document.querySelector('audio')?.getAttribute('src') ?? ''))
			.toContain('/api/v1/party/rooms/');
		await expect.poll(() => page.evaluate(() => document.querySelector('audio')?.paused)).toBe(false);
	} finally {
		releasePlan();
	}
});

test('ending a paused party hands the queue back paused', async ({ page, baseURL }) => {
	const origin = new URL(baseURL!).origin;
	await signIn(page.request, origin, 'demo-a');
	await startPersonalPlayback(page);
	await page.locator('summary[aria-label="More player options"]').click();
	await page.getByRole('menuitem', { name: 'Start a party' }).click();
	await expect
		.poll(() => page.evaluate(() => document.querySelector('audio')?.getAttribute('src') ?? ''))
		.toContain('/api/v1/party/rooms/');
	await expect.poll(() => page.evaluate(() => document.querySelector('audio')?.paused)).toBe(false);
	await page.locator('.player .play').click();
	await expect.poll(() => page.evaluate(() => document.querySelector('audio')?.paused)).toBe(true);
	await page.getByRole('button', { name: 'End party', exact: true }).click();
	await page.getByRole('button', { name: 'End party for everyone', exact: true }).click();
	await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
	await expect
		.poll(() => page.evaluate(() => document.querySelector('audio')?.getAttribute('src') ?? ''))
		.toContain('/api/v1/tracks/');
	expect(await page.evaluate(() => document.querySelector('audio')?.paused)).toBe(true);
	await expect(page.locator('.player .title')).toHaveText('Glass Meridian');
});

test('ending a party negotiates the personal stream while party audio keeps playing', async ({
	page,
	baseURL
}) => {
	const origin = new URL(baseURL!).origin;
	await signIn(page.request, origin, 'demo-a');
	await startPersonalPlayback(page);
	await page.locator('summary[aria-label="More player options"]').click();
	await page.getByRole('menuitem', { name: 'Start a party' }).click();
	await expect
		.poll(() => page.evaluate(() => document.querySelector('audio')?.getAttribute('src') ?? ''))
		.toContain('/api/v1/party/rooms/');
	await expect.poll(() => page.evaluate(() => document.querySelector('audio')?.paused)).toBe(false);
	await expect(page.locator('.party-hub')).toBeVisible();

	let releasePersonal!: () => void;
	const personalGate = new Promise<void>((resolve) => (releasePersonal = resolve));
	let notifyPersonal!: () => void;
	const personalRequested = new Promise<void>((resolve) => (notifyPersonal = resolve));
	await page.route('**/api/v1/playback/start', async (route) => {
		notifyPersonal();
		await personalGate;
		await route.continue();
	});
	try {
		await page.getByRole('button', { name: 'End party', exact: true }).click();
		await page.getByRole('button', { name: 'End party for everyone', exact: true }).click();
		await personalRequested;
		// The Party stream remains audible while /playback/start is still in
		// flight; the source swap happens only once the personal plan returns.
		const during = await audioState(page);
		expect(during.paused).toBe(false);
		expect(during.src ?? '').toContain('/api/v1/party/rooms/');
		releasePersonal();
		await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
		await expect
			.poll(() => page.evaluate(() => document.querySelector('audio')?.getAttribute('src') ?? ''))
			.toContain('/api/v1/tracks/');
		await expect.poll(() => page.evaluate(() => document.querySelector('audio')?.paused)).toBe(false);
		await expect(page.locator('.player .title')).toHaveText('Glass Meridian');
	} finally {
		releasePersonal();
	}
});
