import { expect, test } from '@playwright/test';
import { e2ePassword, e2eUsername } from './e2e-env.ts';

test('uses the current cover for the local backdrop and ignores a late cover', async ({ page }) => {
	// The last track's cover 404s by track id; the backdrop retries a
	// failing cover for a while before settling on the neutral tone.
	test.setTimeout(120_000);
	// The cover tints below are the dark-resolved values; System mode (the
	// account default) follows the emulated device scheme.
	await page.emulateMedia({ colorScheme: 'dark' });
	await page.setViewportSize({ width: 390, height: 844 });
	await page.goto('/setup');
	const covers = await page.evaluate(() => {
		const canvas = document.createElement('canvas');
		canvas.width = canvas.height = 4;
		const context = canvas.getContext('2d')!;
		return Object.fromEntries(
			[
				['black', '#181818'],
				['blue', '#2846c0'],
				['green', '#20a060']
			].map(([name, color]) => {
				context.fillStyle = color;
				context.fillRect(0, 0, 4, 4);
				return [name, canvas.toDataURL().split(',')[1]];
			})
		);
	});
	await page.getByLabel('Username').fill(e2eUsername);
	await page.getByLabel('Password').fill(e2ePassword);
	await page.getByRole('button', { name: 'Sign in' }).click();
	await page.waitForURL('/');

	let releaseBlue = () => {};
	const blueReady = new Promise<void>((resolve) => {
		releaseBlue = resolve;
	});
	const requests: string[] = [];
	await page.route('**/api/v1/art/palette-*', async (route) => {
		const color = new URL(route.request().url()).pathname.split('-').at(-1)!;
		requests.push(color);
		if (color === 'blue') await blueReady;
		await route.fulfill({
			contentType: 'image/png',
			body: Buffer.from(covers[color], 'base64')
		});
	});
	// The album-less fourth track asks for art by its track id; with no
	// image there either (404) it is the coverless song this test ends on.
	await page.route('**/api/v1/art/trk-104*', async (route) => {
		await route.fulfill({
			status: 404,
			contentType: 'application/json',
			body: JSON.stringify({ error: { code: 'not_found', message: 'Not found.' } })
		});
	});
	await page.route('**/api/v1/albums/alb-1', async (route) => {
		const response = await route.fetch();
		const album = await response.json();
		for (const [index, color] of ['black', 'blue', 'green'].entries()) {
			album.tracks[index].album.id = `palette-${color}`;
		}
		album.tracks[3].album = null;
		await route.fulfill({ response, json: album });
	});

	await page.goto('/album/alb-1');
	await page
		.getByRole('group', { name: 'Album actions' })
		.getByRole('button', { name: 'Play', exact: true })
		.click();
	await page.locator('.player .meta').click();
	await page.waitForURL('**/now-playing');
	const backdrop = page.locator('.art-ambient');
	const color = '--music-cover-tone';
	const chrome = page.locator('meta[name="theme-color"]');
	const next = page.getByRole('button', { name: 'Next', exact: true });
	await expect(backdrop).toHaveCSS(color, 'rgb(23, 23, 23)');
	await expect(chrome).toHaveAttribute('content', '#161616');
	await expect(backdrop).toHaveCSS('background-image', /linear-gradient/);
	await expect(backdrop).toHaveCSS('mask-image', 'none');
	expect(requests.filter((entry) => entry === 'black')).toHaveLength(1);
	await expect(backdrop).toHaveCSS('transition-duration', '0.55s');
	const wash = await backdrop.boundingBox();
	const controls = await page.locator('.now .panel').boundingBox();
	expect(wash!.width).toBeGreaterThanOrEqual(390);
	expect(wash!.y + wash!.height).toBeGreaterThan(controls!.y + controls!.height);

	await next.click();
	try {
		await expect.poll(() => requests.includes('blue')).toBe(true);
		await expect(backdrop).toHaveCSS(color, 'rgb(23, 23, 23)');
		await next.click();
		await expect(backdrop).toHaveCSS(color, 'rgb(16, 62, 39)');
	} finally {
		releaseBlue();
	}
	await expect(page.locator('.now .art .artwork img.loaded')).toBeVisible();
	await expect(backdrop).toHaveCSS(color, 'rgb(16, 62, 39)');
	await expect(chrome).toHaveAttribute('content', '#113322');
	await expect(page.locator('html')).toHaveCSS('background-color', 'rgb(17, 51, 34)');

	// Check the painted canvas, including the simulated notch and both side edges.
	await page.addStyleTag({
		content: 'html { --safe-top: 47px; --safe-left: 16px; --safe-right: 16px; --safe-bottom: 34px; }'
	});
	const screenshot = (await page.screenshot()).toString('base64');
	const pixels = await page.evaluate(async (png) => {
		const image = new Image();
		image.src = `data:image/png;base64,${png}`;
		await image.decode();
		const canvas = document.createElement('canvas');
		canvas.width = image.width;
		canvas.height = image.height;
		const context = canvas.getContext('2d')!;
		context.drawImage(image, 0, 0);
		const scale = image.width / window.innerWidth;
		const pixel = (x: number, y: number) =>
			Array.from(context.getImageData(Math.round(x * scale), Math.round(y * scale), 1, 1).data);
		return {
			top: pixel(195, 0),
			bottom: pixel(195, window.innerHeight - 1),
			left: pixel(2, 75),
			right: pixel(387, 75)
		};
	}, screenshot);
	for (const [index, value] of [17, 51, 34].entries()) {
		expect(Math.abs(pixels.top[index] - value)).toBeLessThanOrEqual(2);
		expect(Math.abs(pixels.bottom[index] - value)).toBeLessThanOrEqual(2);
		expect(Math.abs(pixels.left[index] - pixels.right[index])).toBeLessThanOrEqual(2);
	}

	await page.locator('.now .top').getByRole('link', { name: 'Queue' }).click();
	await expect(chrome).toHaveAttribute('content', '#141414');
	await page.locator('.player .meta').click();
	await expect(chrome).toHaveAttribute('content', '#113322');

	await page.emulateMedia({ reducedMotion: 'reduce' });
	await expect(backdrop).toHaveCSS('transition-property', 'none');
	await next.click();
	await expect(backdrop).toHaveCSS(color, 'rgb(20, 20, 20)', { timeout: 60_000 });
	await expect(chrome).toHaveAttribute('content', '#141414');
	await expect(page.getByRole('slider', { name: 'Seek' })).toHaveCSS('height', '44px');
	const similar = await page.getByRole('button', { name: 'Play similar' }).boundingBox();
	expect(similar!.height).toBeGreaterThanOrEqual(44);
	await page.goto('/queue');
	await expect(backdrop).toHaveCount(0);
});

test('the desktop backdrop follows the collapsed sidebar like the main column', async ({ page }) => {
	await page.setViewportSize({ width: 1440, height: 900 });
	await page.goto('/setup');
	await page.getByLabel('Username').fill(e2eUsername);
	await page.getByLabel('Password').fill(e2ePassword);
	await page.getByRole('button', { name: 'Sign in' }).click();
	await page.waitForURL('/');

	await page.goto('/album/alb-1');
	await page
		.getByRole('group', { name: 'Album actions' })
		.getByRole('button', { name: 'Play', exact: true })
		.click();
	await page.locator('.player .meta').click();
	await page.waitForURL('**/now-playing');

	const backdrop = page.locator('.art-ambient');
	const main = page.locator('main');
	const left = async (locator: typeof backdrop) => Math.round((await locator.boundingBox())!.x);
	await expect.poll(() => left(backdrop)).toBe(232);
	expect(await left(main)).toBe(232);

	await page.getByRole('button', { name: 'Collapse sidebar' }).click();
	await expect(page.locator('html')).toHaveClass(/sidebar-collapsed/);
	await expect.poll(() => left(backdrop)).toBe(72);
	await expect.poll(() => left(main)).toBe(72);

	await page.getByRole('button', { name: 'Expand sidebar' }).click();
	await expect.poll(() => left(backdrop)).toBe(232);
	await expect.poll(() => left(main)).toBe(232);
});
