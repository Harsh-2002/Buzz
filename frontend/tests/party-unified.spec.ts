import { expect, test, type Page } from '@playwright/test';
import {
	e2ePassword,
	e2eSecondPassword,
	e2eSecondUsername,
	e2eUsername,
	isComposed
} from './e2e-env.ts';

test.skip(isComposed, 'Requires the fixture Party rooms.');

async function signIn(page: Page, username = e2eUsername, password = e2ePassword): Promise<void> {
	await page.goto('/setup');
	await page.getByLabel('Username').fill(username);
	await page.getByLabel('Password').fill(password);
	await page.getByRole('button', { name: 'Sign in', exact: true }).click();
	await page.waitForURL('/');
	await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
	await expect(page.locator('#music-boot')).toHaveCount(0);
}

function personalBar(page: Page) {
	return page.getByRole('region', { name: 'Player', exact: true });
}

test('Party promotes the current queue into the shared player and a member controls it', async ({
	page,
	browser,
	baseURL
}) => {
	await page.setViewportSize({ width: 1280, height: 900 });
	await signIn(page);
	await page.goto('/album/alb-1');
	await page.locator('.album-hero .button--primary', { hasText: 'Play' }).click();
	await expect(personalBar(page).locator('.title')).toHaveText('Glass Meridian');
	await expect.poll(() => page.evaluate(() => document.querySelector('audio')?.paused)).toBe(false);

	// Start from the real player menu: the current album keeps playing as it
	// becomes the shared queue, without a reload or a second Play tap.
	await page.locator('summary[aria-label="More player options"]').click();
	const createdResponse = page.waitForResponse(
		(response) =>
			response.url().endsWith('/api/v1/party/rooms') && response.request().method() === 'POST'
	);
	await page.getByRole('menuitem', { name: 'Start a party' }).click();
	const created = (await (await createdResponse).json()) as {
		room: {
			id: string;
			name: string;
			source: string;
			settings: { membersCanControl: boolean; membersCanAdd: boolean };
			entries: Array<{ id: string; track: { id: string } | null }>;
			playback: { entryId: string | null; playing: boolean };
			context: { kind: string; title: string } | null;
		};
		invite: string;
	};
	expect(created.room.entries.map((entry) => entry.track?.id)).toEqual([
		'trk-101',
		'trk-102',
		'trk-103',
		'trk-104'
	]);
	expect(created.room.playback.playing).toBe(true);
	expect(created.room.settings.membersCanControl).toBe(true);
	expect(created.room.context?.title).toBe('Glass Meridian');

	const roomId = created.room.id;
	await expect(page.locator('.party-hub')).toBeVisible();
	await expect(page.locator('.room-layout')).toHaveCount(0);
	await expect(page.getByRole('button', { name: 'Listen on this device' })).toHaveCount(0);
	await expect(page.getByRole('heading', { level: 2, name: 'Invite' })).toBeVisible();
	await expect(personalBar(page).locator('.title')).toHaveText('Glass Meridian');
	await expect
		.poll(() => page.evaluate(() => document.querySelector('audio')?.getAttribute('src') ?? ''))
		.toContain(`/api/v1/party/rooms/${roomId}/`);

	// The shared queue is the normal Queue page, seeded with the album onward.
	await page.locator('.player .queue-link').click();
	await expect(page).toHaveURL(/\/queue$/);
	await expect(page.getByRole('heading', { level: 1, name: 'Queue' })).toBeVisible();
	await expect(page.locator('.queue-root')).toContainText('Paper Orbit');
	await expect(page.locator('.queue-root')).toContainText('Low Tide Letters');

	const memberContext = await browser.newContext({
		baseURL,
		viewport: { width: 1280, height: 900 }
	});
	const member = await memberContext.newPage();
	try {
		await signIn(member, e2eSecondUsername, e2eSecondPassword);
		await member.goto(`/party?room=${roomId}#${created.invite}`);
		await expect(member.getByRole('heading', { level: 1, name: 'Join this party' })).toBeVisible();
		await member.getByRole('button', { name: 'Join this party', exact: true }).click();
		await member.waitForURL('**/now-playing');
		await expect(personalBar(member).locator('.title')).toHaveText('Glass Meridian');
		await expect(member.locator('.title-frame h2')).toHaveText('Glass Meridian');

		// One member Next click moves both players; no separate party transport.
		await personalBar(member).getByRole('button', { name: 'Next' }).click();
		await expect(personalBar(member).locator('.title')).toHaveText('Paper Orbit');
		await expect(personalBar(page).locator('.title')).toHaveText('Paper Orbit');

		// Playing an album uses the normal library UI and replaces the shared queue.
		await member.locator('.player .meta').click();
		await member.waitForURL('**/now-playing');
		await member.evaluate(() => {
			// Client-side navigation to the album (full reloads suspend audio).
			const link = document.createElement('a');
			link.href = '/album/alb-2';
			document.body.append(link);
			link.click();
		});
		await member.waitForURL('**/album/alb-2');
		await member.locator('.album-hero .button--primary', { hasText: 'Play' }).click();
		await expect(personalBar(member).locator('.title')).toHaveText('Tidal Notions');
		await expect(personalBar(page).locator('.title')).toHaveText('Tidal Notions');

		// Revoking playback control updates the member's controls live.
		await page.goto('/party');
		const controlSwitch = page.getByRole('switch', { name: 'Members can control playback' });
		await expect(controlSwitch).toHaveAttribute('aria-checked', 'true');
		await controlSwitch.click();
		await expect(controlSwitch).toHaveAttribute('aria-checked', 'false');
		await expect(personalBar(member).getByRole('button', { name: 'Next' })).toBeDisabled();
		await member.goto('/album/alb-3');
		await expect(member.locator('.track-row').first().locator('.row-play')).toBeDisabled();

		// Reloading the host reattaches to the same room instead of showing the lobby.
		await page.reload();
		await expect(page.locator('.party-hub')).toBeVisible();
		await expect(page.getByRole('heading', { level: 1, name: created.room.name })).toBeVisible();
		await expect(personalBar(page).locator('.title')).toBeVisible();
	} finally {
		await memberContext.close();
	}
});
