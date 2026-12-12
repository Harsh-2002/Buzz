import { expect, test, type Page } from '@playwright/test';
import { isComposed } from './e2e-env.ts';

// The redesigned sign-in page: one primary password flow, Quick Connect as a
// quiet secondary, no server line, errors in a reserved slot so the submit
// button never moves. Fixture API only.
test.skip(isComposed, 'Requires the fixture sign-in routes.');

test('empty submit uses inline validation and focuses the missing field', async ({ page }) => {
	await page.goto('/setup');
	await expect(page.getByRole('heading', { name: 'Sign in with Jellyfin' })).toBeVisible();
	// novalidate: the browser's native bubble never appears.
	await expect(page.locator('form.form')).toHaveAttribute('novalidate', '');
	await page.getByRole('button', { name: 'Sign in', exact: true }).click();
	await expect(page.getByRole('alert')).toHaveText('Enter your username.');
	await expect(page.getByLabel('Username')).toBeFocused();

	await page.getByLabel('Username').fill('demo-a');
	await page.getByRole('button', { name: 'Sign in', exact: true }).click();
	await expect(page.getByRole('alert')).toHaveText('Enter your password.');
	await expect(page.getByLabel('Password')).toBeFocused();
});

test('password toggle flips the field type and aria-pressed', async ({ page }) => {
	await page.goto('/setup');
	const password = page.getByLabel('Password');
	const toggle = page.getByRole('button', { name: 'Show' });
	await expect(toggle).toHaveAttribute('aria-pressed', 'false');
	await password.fill('fixture');
	await toggle.click();
	await expect(password).toHaveAttribute('type', 'text');
	await expect(page.getByRole('button', { name: 'Hide' })).toHaveAttribute(
		'aria-pressed',
		'true'
	);
	await page.getByRole('button', { name: 'Hide' }).click();
	await expect(password).toHaveAttribute('type', 'password');
	await expect(page.getByRole('button', { name: 'Show' })).toHaveAttribute(
		'aria-pressed',
		'false'
	);
});

test('a failed sign-in announces in the reserved slot without moving the button', async ({
	page
}) => {
	test.setTimeout(60_000);
	await page.setViewportSize({ width: 390, height: 844 });
	await page.goto('/setup');
	await page.getByLabel('Username').fill('demo-a');
	await page.getByLabel('Password').fill('wrong-password');
	const submit = page.getByRole('button', { name: 'Sign in', exact: true });
	await submit.scrollIntoViewIfNeeded();
	await page.waitForTimeout(300);
	const before = await submit.boundingBox();
	expect(before).not.toBeNull();

	await submit.click();
	await expect(page.getByRole('alert')).toHaveText('Check your username and password.');
	const after = await submit.boundingBox();
	expect(after).not.toBeNull();
	expect(Math.abs(after!.y - before!.y)).toBeLessThanOrEqual(0.5);
	// The slot reserves exactly two 0.875rem lines (1.45 line-height), and
	// that reserve is the only empty space above the button: the gap from
	// the Password field to the button stays tight.
	const slotBox = await page.locator('.alert-slot').boundingBox();
	expect(slotBox).not.toBeNull();
	expect(Math.abs(slotBox!.height - 0.875 * 16 * 1.45 * 2)).toBeLessThanOrEqual(1);
	const passwordBox = await page.getByLabel('Password').boundingBox();
	expect(passwordBox).not.toBeNull();
	expect(after!.y - (passwordBox!.y + passwordBox!.height)).toBeLessThanOrEqual(64);
	// Focus lands on the alert slot, never dropped to <body>.
	await expect(page.locator('.alert-slot')).toBeFocused();
});

test('an expired Quick Connect code offers Get a new code and restarts in place', async ({
	page
}) => {
	await page.goto('/setup');
	let starts = 0;
	// One handler for the whole flow: Playwright runs only the last matching
	// route, so counting starts and forcing expiry must live together.
	await page.route('**/api/v1/auth/quick-connect/**', async (route) => {
		const request = route.request();
		if (request.method() === 'POST' && request.url().endsWith('/start')) {
			starts += 1;
			await route.continue();
			return;
		}
		if (request.method() === 'GET') {
			await route.fulfill({
				status: 200,
				contentType: 'application/json',
				body: JSON.stringify({
					state: 'expired',
					expiresAt: new Date(Date.now() - 1000).toISOString()
				})
			});
			return;
		}
		await route.continue();
	});

	await page.getByRole('button', { name: 'Use Quick Connect' }).click();
	await expect(page.getByRole('heading', { name: 'Sign in with Quick Connect' })).toBeVisible();
	await expect(page.locator('.code')).toBeVisible();
	await expect(page.getByText('Code expired.')).toBeVisible();
	const restart = page.getByRole('button', { name: 'Get a new code' });
	await expect(restart).toBeVisible();
	await restart.click();
	await expect.poll(() => starts).toBe(2);
	await expect(page.locator('.code')).toBeVisible();

	await page.getByRole('button', { name: 'Back' }).click();
	await expect(page.getByLabel('Password')).toBeVisible();
});

async function stateWith(page: Page, patch: Record<string, unknown>): Promise<void> {
	await page.route('**/api/v1/auth/state*', async (route) => {
		const response = await route.fetch();
		const body = (await response.json()) as Record<string, unknown>;
		await route.fulfill({
			status: response.status(),
			contentType: 'application/json',
			body: JSON.stringify({ ...body, ...patch })
		});
	});
}

test('Quick Connect off hides the secondary unless Jellyfin Web must stay reachable', async ({
	browser,
	baseURL
}) => {
	if (!baseURL) throw new Error('Fixture base URL is required.');
	// Disabled with no web URL: no divider, no secondary at all.
	const off = await browser.newContext({ baseURL, viewport: { width: 390, height: 844 } });
	try {
		const page = await off.newPage();
		await stateWith(page, { quickConnectEnabled: false, jellyfinWebUrl: null });
		await page.goto('/setup');
		await expect(page.getByRole('heading', { name: 'Sign in with Jellyfin' })).toBeVisible();
		await expect(page.getByRole('button', { name: 'Use Quick Connect' })).toHaveCount(0);
		await expect(page.locator('.divider')).toHaveCount(0);
	} finally {
		await off.close();
	}

	// Disabled but a web URL exists: the Pocket ID / SSO bootstrap stays as
	// the secondary (a link, not a code flow).
	const sso = await browser.newContext({ baseURL, viewport: { width: 390, height: 844 } });
	try {
		const page = await sso.newPage();
		await stateWith(page, {
			quickConnectEnabled: false,
			jellyfinWebUrl: 'https://jellyfin.example.invalid/'
		});
		await page.goto('/setup');
		const link = page.getByRole('link', { name: 'Open Jellyfin Web' });
		await expect(link).toBeVisible();
		await expect(link).toHaveAttribute('href', 'https://jellyfin.example.invalid/');
		await expect(page.getByRole('button', { name: 'Use Quick Connect' })).toHaveCount(0);
	} finally {
		await sso.close();
	}
});

test('the header left-aligns the mark, title and subtitle with the fields', async ({ page }) => {
	const assertLeftAligned = async () => {
		// The boot shell hands off to the sign-in mark with a 280 ms FLIP
		// glide (scale and travel included), so the settled 56 px geometry
		// is only measurable once the glide lands at its left anchor.
		await expect
			.poll(async () => {
				const box = await page.locator('[data-signin-mark]').boundingBox();
				return box ? Math.abs(box.width - 56) : Number.POSITIVE_INFINITY;
			})
			.toBeLessThanOrEqual(1);
		// Width settles a few frames before the glide's last pixel of travel,
		// so poll the left-edge delta against the (static) heading itself.
		await expect
			.poll(async () => {
				const [markBox, titleBox] = await Promise.all([
					page.locator('[data-signin-mark]').boundingBox(),
					page.getByRole('heading', { name: 'Sign in with Jellyfin' }).boundingBox()
				]);
				return markBox && titleBox
					? Math.abs(markBox.x - titleBox.x)
					: Number.POSITIVE_INFINITY;
			})
			.toBeLessThanOrEqual(0.5);
		const mark = await page.locator('[data-signin-mark]').boundingBox();
		const title = await page
			.getByRole('heading', { name: 'Sign in with Jellyfin' })
			.boundingBox();
		const subtitle = await page.locator('.intro p').boundingBox();
		const label = await page
			.locator('.intro')
			.locator('..')
			.locator('label.field')
			.first()
			.boundingBox();
		const input = await page.getByLabel('Username').boundingBox();
		for (const box of [mark, title, subtitle, label, input]) expect(box).not.toBeNull();
		// Mark, title, subtitle, label and input share the column's left edge.
		for (const box of [title, subtitle, label, input]) {
			expect(Math.abs(box!.x - mark!.x)).toBeLessThanOrEqual(0.5);
		}
		// Fields stay full width: the input spans its label's column width.
		expect(Math.abs(input!.width - label!.width)).toBeLessThanOrEqual(1);
		expect(Math.abs(mark!.width - 56)).toBeLessThanOrEqual(1);
	};

	for (const width of [320, 360, 390, 600, 1440]) {
		await page.setViewportSize({ width, height: width >= 1440 ? 900 : 844 });
		await page.goto('/setup');
		await expect(page.getByRole('heading', { name: 'Sign in with Jellyfin' })).toBeVisible();
		await assertLeftAligned();
	}

	// 320px at 200% text keeps the same shared left edge.
	await page.setViewportSize({ width: 320, height: 700 });
	await page.goto('/setup');
	await expect(page.getByRole('heading', { name: 'Sign in with Jellyfin' })).toBeVisible();
	await page.evaluate(() => {
		document.documentElement.style.fontSize = '32px';
	});
	await page.waitForTimeout(200);
	await assertLeftAligned();
});

test('320 px at 200% text has no horizontal overflow and keeps 44 px targets', async ({
	page
}) => {
	await page.setViewportSize({ width: 320, height: 700 });
	await page.goto('/setup');
	await expect(page.getByRole('heading', { name: 'Sign in with Jellyfin' })).toBeVisible();
	await page.evaluate(() => {
		document.documentElement.style.fontSize = '32px';
	});
	await page.waitForTimeout(200);
	expect(await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)).toBeLessThanOrEqual(0);
	const secondary = page.getByRole('button', { name: 'Use Quick Connect' });
	await expect(secondary).toBeVisible();
	expect((await secondary.boundingBox())!.height).toBeGreaterThanOrEqual(44);
	const toggle = page.getByRole('button', { name: 'Show' });
	expect((await toggle.boundingBox())!.height).toBeGreaterThanOrEqual(44);
});

test('keyboard-open short viewport keeps the password field and Sign in reachable', async ({
	page
}) => {
	await page.setViewportSize({ width: 390, height: 500 });
	await page.goto('/setup');
	await page.getByLabel('Password').fill('fixture');
	const submit = page.getByRole('button', { name: 'Sign in', exact: true });
	const box = await submit.boundingBox();
	expect(box).not.toBeNull();
	expect(box!.y).toBeGreaterThanOrEqual(0);
	expect(box!.y + box!.height).toBeLessThanOrEqual(500);
	const field = await page.getByLabel('Password').boundingBox();
	expect(field).not.toBeNull();
	expect(field!.y).toBeGreaterThanOrEqual(0);
	expect(field!.y + field!.height).toBeLessThanOrEqual(500);
});
