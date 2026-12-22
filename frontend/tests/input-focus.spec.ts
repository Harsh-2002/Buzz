import { expect, test, type Page } from '@playwright/test';
import { e2ePassword, e2eUsername, isComposed } from './e2e-env.ts';

test.skip(isComposed, 'Needs the fixture library.');

// Nothing focuses a text field by itself. A focused field keeps its quiet local
// indicator — border steps to --muted and fill to --surface-hover — with no
// outer ring, glow or accent halo.

async function signIn(page: Page): Promise<void> {
	await page.goto('/setup');
	await page.getByLabel('Username').fill(e2eUsername);
	await page.getByLabel('Password').fill(e2ePassword);
	await page.getByRole('button', { name: 'Sign in' }).click();
	await page.waitForURL('/');
	await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
	// The one splash hands focus to the heading when it leaves.
	await expect(page.locator('#music-boot')).toHaveCount(0);
}

const activeTag = (page: Page) =>
	page.evaluate(() => {
		const element = document.activeElement;
		return element ? `${element.tagName.toLowerCase()}:${element.getAttribute('type') ?? ''}` : '';
	});

async function fieldLook(page: Page, selector: string) {
	await page.locator(selector).first().waitFor();
	return page.evaluate((query) => {
		const element = document.querySelector(query) as HTMLElement;
		const own = getComputedStyle(element);
		const wrap = element.closest('form, label, .search-row, .field') as HTMLElement | null;
		const outer = wrap ? getComputedStyle(wrap) : null;
		return {
			outline: own.outlineStyle,
			shadow: own.boxShadow,
			border: own.borderColor,
			background: own.backgroundColor,
			wrapBorder: outer?.borderColor ?? '',
			wrapShadow: outer?.boxShadow ?? '',
			wrapOutline: outer?.outlineStyle ?? ''
		};
	}, selector);
}

test.describe('no auto-focus and quiet field focus', () => {
	test.use({ viewport: { width: 1440, height: 900 } });

	test('opening Search, from the sidebar or the URL, leaves focus off the field', async ({
		page
	}) => {
		await signIn(page);
		await page.locator('nav.app-nav .nav-list').getByRole('link', { name: 'Search' }).click();
		await page.waitForURL('/search');
		await page.waitForTimeout(400);
		expect(await activeTag(page)).not.toMatch(/^input/);
		await page.goto('/search');
		await page.waitForTimeout(400);
		expect(await activeTag(page)).not.toMatch(/^input/);
	});

	test('a focused Search field steps its border quietly and shows no ring', async ({ page }) => {
		await signIn(page);
		await page.goto('/search');
		const before = await fieldLook(page, '#search-input');
		await page.locator('#search-input').click();
		await expect(page.locator('#search-input')).toBeFocused();
		const after = await fieldLook(page, '#search-input');
		expect(after.outline).toBe('none');
		expect(after.shadow).toBe('none');
		expect(after.wrapShadow).toBe('none');
		expect(after.wrapOutline).toBe('none');
		// The search shell gains a quiet muted border instead of an accent ring.
		expect(after.wrapBorder).not.toBe(before.wrapBorder);
		// Keyboard focus shows the same quiet local indicator.
		await page.locator('body').click({ position: { x: 700, y: 500 } });
		await page.keyboard.press('Tab');
		const tabbed = await page.evaluate(() => document.activeElement?.id);
		if (tabbed === 'search-input') {
			const keyboard = await fieldLook(page, '#search-input');
			expect(keyboard.outline).toBe('none');
			expect(keyboard.wrapBorder).toBe(after.wrapBorder);
		}
	});

	test('buttons and links keep their visible keyboard focus ring', async ({ page }) => {
		await signIn(page);
		await page.keyboard.press('Tab');
		await page.keyboard.press('Tab');
		await page.keyboard.press('Tab');
		const ring = await page.evaluate(() => {
			const element = document.activeElement as HTMLElement;
			const style = getComputedStyle(element);
			return { width: style.outlineWidth, style: style.outlineStyle, tag: element.tagName };
		});
		expect(ring.style).toBe('solid');
		expect(Number.parseFloat(ring.width)).toBeGreaterThanOrEqual(2);
	});

	test('the new-playlist dialog focuses its heading, restores focus, and the field takes a click', async ({
		page
	}) => {
		await signIn(page);
		const create = page.locator('nav.app-nav').getByRole('button', { name: 'New playlist' });
		await create.click();
		const dialog = page.getByRole('dialog');
		await expect(dialog.getByRole('heading', { name: 'New playlist' })).toBeFocused();
		expect(await activeTag(page)).not.toMatch(/^input/);
		const field = dialog.getByLabel('Name');
		const idle = await fieldLook(page, '.playlist-dialog input[type="text"]');
		await field.click();
		await expect(field).toBeFocused();
		const look = await fieldLook(page, '.playlist-dialog input[type="text"]');
		expect(look.outline).toBe('none');
		expect(look.shadow).toBe('none');
		expect(look.border).not.toBe(idle.border);
		expect(look.background).not.toBe(idle.background);
		await page.keyboard.press('Escape');
		await expect(dialog).toBeHidden();
		await expect(create).toBeFocused();
	});

	test('the playlist picker focuses its heading and its search takes a click', async ({
		page
	}) => {
		await signIn(page);
		await page.goto('/album/alb-1');
		await page.locator('.track-row').first().locator('summary').click();
		await page.getByRole('menuitem', { name: 'Add to playlist…' }).click();
		const picker = page.getByRole('dialog');
		await expect(picker.getByRole('heading', { name: 'Add to playlist' })).toBeFocused();
		const search = picker.getByRole('combobox', { name: 'Search playlists' });
		await expect(search).not.toBeFocused();
		const idle = await fieldLook(page, '#playlist-picker-search');
		await search.click();
		await expect(search).toBeFocused();
		const look = await fieldLook(page, '#playlist-picker-search');
		expect(look.outline).toBe('none');
		expect(look.shadow).toBe('none');
		expect(look.border).not.toBe(idle.border);
		expect(look.background).not.toBe(idle.background);
	});

	test('the sign-in form does not focus a field on arrival', async ({ page }) => {
		await page.goto('/setup');
		await expect(page.getByLabel('Username')).toBeVisible();
		await page.waitForTimeout(500);
		expect(await activeTag(page)).not.toMatch(/^input/);
		const field = page.getByLabel('Username');
		const selector = 'input[autocomplete="username"], #username, input[name="username"]';
		const idle = await fieldLook(page, selector);
		await field.click();
		const look = await fieldLook(page, selector);
		expect(look.outline).toBe('none');
		expect(look.shadow).toBe('none');
		expect(look.border).not.toBe(idle.border);
		expect(look.background).not.toBe(idle.background);
	});
});
