import { expect, test, type Locator, type Page } from '@playwright/test';
import { e2ePassword, e2eUsername, isComposed } from './e2e-env.ts';

test.skip(isComposed, 'Requires the fixture app for touch emulation and Party rooms.');

type Styles = {
	background: string;
	color: string;
	borderColor: string;
	boxShadow: string;
	scale: string;
	transform: string;
	outlineStyle: string;
	outlineWidth: string;
};

async function signIn(page: Page): Promise<void> {
	await page.goto('/setup');
	await page.getByLabel('Username').fill(e2eUsername);
	await page.getByLabel('Password').fill(e2ePassword);
	await page.getByRole('button', { name: 'Sign in' }).click();
	await page.waitForURL('/');
	await expect(page.locator('#music-boot')).toHaveCount(0);
	await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
}

async function styles(locator: Locator): Promise<Styles> {
	return locator.evaluate((element) => {
		const style = getComputedStyle(element);
		return {
			background: style.backgroundColor,
			color: style.color,
			borderColor: style.borderColor,
			boxShadow: style.boxShadow,
			scale: style.scale,
			transform: style.transform,
			outlineStyle: style.outlineStyle,
			outlineWidth: style.outlineWidth
		};
	});
}

async function expectIdle(
	locator: Locator,
	baseline: Styles,
	keys: Array<keyof Styles> = ['background', 'color', 'scale', 'transform', 'boxShadow']
): Promise<void> {
	for (const key of keys) {
		await expect
			.poll(async () => (await styles(locator))[key], { message: key, timeout: 2_000 })
			.toBe(baseline[key]);
	}
	await expect.poll(async () => (await styles(locator)).outlineStyle, { message: 'outline style' }).toBe(
		'none'
	);
}

async function token(page: Page, name: string): Promise<string> {
	return page.evaluate((tokenName) => {
		const probe = document.createElement('span');
		probe.style.background = `var(${tokenName})`;
		document.body.append(probe);
		const value = getComputedStyle(probe).backgroundColor;
		probe.remove();
		return value;
	}, name);
}

function waitForFavoriteWrite(page: Page): Promise<import('@playwright/test').Response> {
	return page.waitForResponse(
		(response) =>
			/\/api\/v1\/tracks\/[^/]+\/favorite$/.test(new URL(response.url()).pathname) &&
			response.request().method() !== 'GET'
	);
}

test.describe('touch input', () => {
	test.use({
		viewport: { width: 390, height: 844 },
		hasTouch: true,
		isMobile: true,
		deviceScaleFactor: 2
	});

	test('a tap does not leave hover or focus styling behind', async ({ page }) => {
		test.setTimeout(120_000);
		await signIn(page);

		expect(
			await page.evaluate(() => ({
				hover: matchMedia('(hover: hover)').matches,
				anyHover: matchMedia('(any-hover: hover)').matches,
				fine: matchMedia('(pointer: fine)').matches,
				coarse: matchMedia('(pointer: coarse)').matches
			}))
		).toEqual({ hover: false, anyHover: false, fine: false, coarse: true });

		await page.goto('/album/alb-1');
		const row = page.locator('.track-row').first();
		await expect(row).toBeVisible();

		expect(
			await row.evaluate((element) =>
				getComputedStyle(element).getPropertyValue('-webkit-tap-highlight-color')
			)
		).toBe('rgba(0, 0, 0, 0)');
		expect(await row.locator('.heart').evaluate((element) => getComputedStyle(element).touchAction)).toBe(
			'manipulation'
		);

		// HeartButton is a real toggle: the colour must follow aria-pressed, not hover.
		const rowIdle = await styles(row);
		const heart = row.locator('.heart');
		const heartIdle = await styles(heart);
		const wasPressed = (await heart.getAttribute('aria-pressed')) === 'true';
		const liked = waitForFavoriteWrite(page);
		await heart.tap();
		expect((await liked).ok()).toBe(true);
		await expect(heart).toHaveAttribute('aria-pressed', wasPressed ? 'false' : 'true');
		await page.waitForTimeout(250);
		const heartAfter = await styles(heart);
		await expect
			.poll(async () => (await styles(heart)).background, { message: 'heart background' })
			.toBe(heartIdle.background);
		expect(heartAfter.color, 'heart colour').not.toBe(await token(page, '--ink'));
		expect(heartAfter.outlineStyle).toBe('none');
		expect(await styles(row)).toMatchObject({
			background: rowIdle.background,
			scale: rowIdle.scale,
			transform: rowIdle.transform,
			boxShadow: rowIdle.boxShadow
		});

		// Put the like back: the fixture account is shared by later specs.
		const restoredLike = waitForFavoriteWrite(page);
		await heart.tap();
		expect((await restoredLike).ok()).toBe(true);
		await expect(heart).toHaveAttribute('aria-pressed', wasPressed ? 'true' : 'false');

		// The row menu keeps its trigger free of the hover fill after the sheet closes.
		const trigger = row.locator('summary');
		const triggerIdle = await styles(trigger);
		await trigger.tap();
		await expect(page.locator('dialog[open]')).toBeVisible();
		await expect(trigger).toHaveCSS('background-color', triggerIdle.background);
		await page.getByRole('button', { name: 'Close track options' }).tap();
		await expect(page.locator('dialog[open]')).toHaveCount(0);
		await page.waitForTimeout(250);
		await expectIdle(trigger, triggerIdle);
		expect(await trigger.evaluate((element) => document.activeElement === element)).toBe(true);
		expect(await trigger.evaluate((element) => element.matches(':focus-visible'))).toBe(false);

		// Play a track, then check the full-screen transport on a playing track.
		await row.locator('.row-play').tap();
		await expect(page.locator('.player .title')).not.toHaveText('');
		await page.locator('.player .meta').tap();
		await page.waitForURL('**/now-playing');
		await expect(page.locator('.now .play')).toBeVisible();

		const play = page.locator('.now .play');
		const playIdle = await styles(play);
		await play.tap();
		await expect(play).toHaveAttribute('aria-label', 'Play');
		await page.waitForTimeout(250);
		await expectIdle(play, playIdle);
		await play.tap();
		await expect(play).toHaveAttribute('aria-label', 'Pause');
		await page.waitForTimeout(250);
		await expectIdle(play, playIdle);

		const next = page.locator('.now .transport button[aria-label="Next"]');
		const nextIdle = await styles(next);
		await next.tap();
		await page.waitForTimeout(300);
		await expectIdle(next, nextIdle);

		const similar = page.locator('.now .transport button[aria-label="Play similar"]');
		const similarIdle = await styles(similar);
		await similar.tap();
		await page.waitForTimeout(400);
		await expectIdle(similar, similarIdle);

		const nowHeart = page.locator('.now .transport .heart');
		const nowHeartIdle = await styles(nowHeart);
		const nowWasPressed = (await nowHeart.getAttribute('aria-pressed')) === 'true';
		const nowLiked = waitForFavoriteWrite(page);
		await nowHeart.tap();
		expect((await nowLiked).ok()).toBe(true);
		await expect(nowHeart).toHaveAttribute('aria-pressed', nowWasPressed ? 'false' : 'true');
		await page.waitForTimeout(300);
		const nowHeartAfter = await styles(nowHeart);
		await expect
			.poll(async () => (await styles(nowHeart)).background, { message: 'now playing heart background' })
			.toBe(nowHeartIdle.background);
		expect(nowHeartAfter.color).not.toBe(await token(page, '--ink'));
		expect(nowHeartAfter.outlineStyle).toBe('none');

		// Put this like back too: the fixture account is shared by later specs.
		const restoredNow = waitForFavoriteWrite(page);
		await nowHeart.tap();
		expect((await restoredNow).ok()).toBe(true);
		await expect(nowHeart).toHaveAttribute('aria-pressed', nowWasPressed ? 'true' : 'false');

		// Bottom navigation: the selected tab keeps the idle selected fill, not its hover value.
		await page.goto('/');
		const homeTab = page.locator('nav[aria-label="Main"] a[aria-label="Home"]');
		await expect(homeTab).toHaveAttribute('aria-current', 'page');
		const selectedTab = await styles(homeTab);
		// Phone width: Settings is the fourth upper-nav tab.
		const settingsTab = page.locator('nav[aria-label="Main"] .nav-list a[aria-label="Settings"]');
		await settingsTab.tap();
		await expect(page).toHaveURL(/\/settings$/);
		await expect(page.getByRole('heading', { level: 1, name: 'Settings' })).toBeVisible();
		await page.waitForTimeout(300);
		const settingsAfter = await styles(settingsTab);
		expect(settingsAfter.background).toBe(selectedTab.background);
		expect(settingsAfter.color).toBe(selectedTab.color);
		expect(settingsAfter.outlineStyle).toBe('none');

		// Palette selection survives a tap and the previous option returns to muted.
		const nightPalette = page.locator('.palette-picker').nth(1);
		const classic = nightPalette.locator('label', { hasText: 'Classic' });
		const ocean = nightPalette.locator('label', { hasText: 'Ocean' });
		await expect(nightPalette.locator('label.selected')).toContainText('Mono (default)');
		const paletteInk = async (): Promise<string> =>
			(await styles(page.locator('.theme-choice label.selected'))).color;
		const paletteMuted = async (): Promise<string> =>
			(await styles(page.locator('.theme-choice label:not(.selected)').first())).color;
		await ocean.tap();
		await expect(nightPalette.locator('label.selected')).toContainText('Ocean');
		await expect(page.locator('.palette-status')).not.toContainText('Saving palettes');
		await page.waitForTimeout(400);
		expect((await styles(ocean)).color).toBe(await paletteInk());
		expect((await styles(classic)).color).toBe(await paletteMuted());
		await classic.tap();
		await expect(nightPalette.locator('label.selected')).toContainText('Classic');
		await expect(page.locator('.palette-status')).not.toContainText('Saving palettes');
		await page.waitForTimeout(400);
		expect((await styles(classic)).color).toBe(await paletteInk());
		expect((await styles(ocean)).color).toBe(await paletteMuted());
		expect((await styles(classic)).background).toBe('rgba(0, 0, 0, 0)');
		expect((await styles(classic)).outlineStyle).toBe('none');
		// Restore the Mono default so later specs in this run see it.
		const mono = nightPalette.locator('label', { hasText: 'Mono (default)' });
		await mono.tap();
		await expect(nightPalette.locator('label.selected')).toContainText('Mono (default)');
		await expect(page.locator('.palette-status')).not.toContainText('Saving palettes');
		expect(
			await page.evaluate(() =>
				Array.from(
					document.querySelectorAll<HTMLInputElement>('.palette-picker input, .theme-choice input')
				).some((input) => input.matches(':focus-visible'))
			)
		).toBe(false);

		// Party controls: the room play button and Listen keep their idle fill after a tap.
		const origin = new URL(page.url()).origin;
		const state = (await (await page.request.get('/api/v1/auth/state')).json()) as {
			csrfToken: string;
		};
		const headers = { Origin: origin, 'X-CSRF-Token': state.csrfToken };
		const created = (await (
			await page.request.post('/api/v1/party/rooms', {
				headers,
				data: { name: 'Touch room' }
			})
		).json()) as { room: { id: string; revision: number } };
		const roomId = created.room.id;
		try {
			const queued = (await (
				await page.request.post(`/api/v1/party/rooms/${roomId}/queue`, {
					headers,
					data: { trackId: 'trk-101', revision: created.room.revision }
				})
			).json()) as {
				revision: number;
				entries: Array<{ id: string }>;
			};
			expect(queued.entries).toHaveLength(1);
			const playback = await page.request.put(`/api/v1/party/rooms/${roomId}/playback`, {
				headers,
				data: {
					entryId: queued.entries[0].id,
					playing: true,
					positionMs: 0,
					revision: queued.revision
				}
			});
			expect(playback.ok()).toBe(true);

			await page.goto(`/party?room=${roomId}`);
			await expect(page.getByRole('heading', { name: 'Queue', exact: true })).toBeVisible();
			const roomPlay = page.locator('.room-play');
			await expect(roomPlay).toBeEnabled();
			const roomPlayIdle = await styles(roomPlay);
			await roomPlay.tap();
			await expect(roomPlay).toHaveAttribute('aria-label', 'Play party');
			await page.waitForTimeout(350);
			await expectIdle(roomPlay, roomPlayIdle);

			const listen = page.locator('.listen-actions .button--primary').first();
			await expect(listen).toBeEnabled();
			await listen.tap();
			await page.waitForTimeout(800);
			const accent = await token(page, '--accent');
			const surface = await token(page, '--surface');
			const accentHover = await token(page, '--accent-hover');
			const surfaceHover = await token(page, '--surface-hover');
			const visibleListenButtons = page.locator('.listen-actions button:visible');
			const count = await visibleListenButtons.count();
			expect(count).toBeGreaterThan(0);
			for (let index = 0; index < count; index += 1) {
				const button = visibleListenButtons.nth(index);
				const classes = (await button.getAttribute('class')) ?? '';
				const current = await styles(button);
				if (classes.includes('button--primary')) {
					expect(current.background, 'primary idle fill').toBe(accent);
					expect(current.background).not.toBe(accentHover);
				} else if (classes.includes('button--secondary')) {
					expect(current.background, 'secondary idle fill').toBe(surface);
					expect(current.background).not.toBe(surfaceHover);
				} else if (classes.includes('button--quiet')) {
					expect(current.background, 'quiet idle fill').toBe('rgba(0, 0, 0, 0)');
				}
				expect(current.outlineStyle).toBe('none');
				expect(current.scale).toBe('none');
			}
		} finally {
			await page.request.delete(`/api/v1/party/rooms/${roomId}`, { headers });
		}
	});
});

test.describe('desktop pointer', () => {
	test('hover styling still applies where a real hover exists', async ({ page }) => {
		test.setTimeout(90_000);
		await signIn(page);
		expect(
			await page.evaluate(() => ({
				hover: matchMedia('(hover: hover)').matches,
				fine: matchMedia('(pointer: fine)').matches
			}))
		).toEqual({ hover: true, fine: true });

		await page.goto('/album/alb-1');
		const row = page.locator('.track-row').first();
		const rowIdle = await styles(row);
		await row.hover();
		expect((await styles(row)).background).not.toBe(rowIdle.background);

		const heart = row.locator('.heart');
		const heartIdle = await styles(heart);
		await heart.hover();
		await page.waitForTimeout(250);
		const heartHover = await styles(heart);
		expect(heartHover.background).not.toBe(heartIdle.background);
		expect(heartHover.color).not.toBe(heartIdle.color);
		await page.mouse.move(2, 2);
		await page.waitForTimeout(250);
		expect((await styles(heart)).background).toBe(heartIdle.background);

		await row.locator('.row-play').click();
		await expect(page.locator('.player .title')).not.toHaveText('');
		await page.locator('.player .meta').click();
		await page.waitForURL('**/now-playing');
		const play = page.locator('.player .play');
		const playIdle = await styles(play);
		await play.hover();
		await page.waitForTimeout(250);
		const playHover = await styles(play);
		expect(playHover.background).not.toBe(playIdle.background);

	});
});
