import { expect, test, type Page } from '@playwright/test';
import { e2ePassword, e2eUsername, isComposed } from './e2e-env.ts';

// The sort pills on Albums and Playlists are native <select>s dressed by the
// shared `.select-pill` class in global.css: the wrapper paints a token-
// coloured chevron (mask on ::after) clear of the pill edge, and the select
// keeps the platform picker. These specs pin geometry, chevron contrast in
// every palette, and the no-focus-border owner rule in fixture mode.

const PAGES = [
	{ path: '/library/albums', label: 'Sort albums', heading: 'Albums' },
	{ path: '/library/playlists', label: 'Sort playlists', heading: 'Playlists' }
] as const;

async function signIn(page: Page): Promise<void> {
	await page.goto('/setup');
	const button = page.getByRole('button', { name: 'Sign in' });
	await button.waitFor({ state: 'visible' });
	await page.getByLabel('Username').fill(e2eUsername);
	// The password input itself, not its label: the sign-in page's
	// "Show password" toggle also matches a substring label query.
	await page.locator('input[name="password"]').fill(e2ePassword);
	await button.click();
	await page.waitForURL('/');
	await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
}

// The Playlists sort only renders when the library has a playlist; the
// fixture account starts with none, so create one through the API (the same
// write path playlists.spec.ts uses).
async function ensurePlaylist(page: Page): Promise<void> {
	const created = await page.evaluate(async () => {
		const list = await (await fetch('/api/v1/playlists')).json();
		if (list?.total > 0) return true;
		const state = await (await fetch('/api/v1/auth/state')).json();
		const response = await fetch('/api/v1/playlists', {
			method: 'POST',
			headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': state.csrfToken },
			body: JSON.stringify({ name: 'Select pill sort fixture', trackIds: ['trk-101'] })
		});
		return response.status === 201;
	});
	expect(created).toBe(true);
}

type PillGeometry = {
	labelHeight: number;
	selectHeight: number;
	fontSize: number;
	appearance: string;
	paddingInlineEnd: number;
	afterDisplay: string;
	afterWidth: number;
	// Distance from the pill's outer inline-end edge to the chevron box.
	insetInlineEnd: number;
	pointerEvents: string;
	opacity: string;
};

async function pillGeometry(page: Page): Promise<PillGeometry> {
	return page.locator('.select-pill').evaluate((label) => {
		const select = label.querySelector('select')!;
		const after = getComputedStyle(label, '::after');
		const selectStyle = getComputedStyle(select);
		const logical =
			(after as unknown as Record<string, string>).insetInlineEnd ||
			after.getPropertyValue('inset-inline-end');
		// In the LTR contexts measured here inset-inline-end is `right`; the
		// computed used value is the same distance either way.
		const inset = parseFloat(logical || after.right);
		return {
			labelHeight: label.getBoundingClientRect().height,
			selectHeight: select.getBoundingClientRect().height,
			fontSize: parseFloat(selectStyle.fontSize),
			appearance: selectStyle.appearance,
			paddingInlineEnd: parseFloat(selectStyle.paddingRight),
			afterDisplay: after.display,
			afterWidth: parseFloat(after.width),
			insetInlineEnd: inset,
			pointerEvents: after.pointerEvents,
			opacity: selectStyle.opacity
		};
	});
}

// The mask path spans x=3.5..12.5 in its 16px box with a 0.9px round cap, so
// visible ink ends 2.6px inside the box's inline-end edge.
function chevronGap(geometry: PillGeometry): number {
	return geometry.insetInlineEnd + (geometry.afterWidth - 12.5 - 0.9);
}

function parseRgb(value: string): [number, number, number] {
	const match = value.match(/[\d.]+/g);
	if (!match || match.length < 3) throw new Error(`Cannot parse colour: ${value}`);
	return [Number(match[0]), Number(match[1]), Number(match[2])];
}

function luminance([r, g, b]: [number, number, number]): number {
	const channel = (c: number) => {
		const s = c / 255;
		return s <= 0.03928 ? s / 12.92 : ((s + 0.055) / 1.055) ** 2.4;
	};
	return 0.2126 * channel(r) + 0.7152 * channel(g) + 0.0722 * channel(b);
}

function contrast(one: string, two: string): number {
	const a = luminance(parseRgb(one));
	const b = luminance(parseRgb(two));
	const [hi, lo] = a >= b ? [a, b] : [b, a];
	return (hi + 0.05) / (lo + 0.05);
}

async function pillColours(page: Page): Promise<{ chevron: string; pill: string; ink: string }> {
	return page.locator('.select-pill').evaluate((label) => {
		const select = label.querySelector('select')!;
		return {
			chevron: getComputedStyle(label, '::after').backgroundColor,
			pill: getComputedStyle(select).backgroundColor,
			ink: getComputedStyle(select).color
		};
	});
}

async function expectNoHorizontalOverflow(page: Page, width: number): Promise<void> {
	const scrollWidth = await page.evaluate(() => document.documentElement.scrollWidth);
	expect(scrollWidth).toBeLessThanOrEqual(width);
}

test('sort pill geometry holds at tablet and desktop widths', async ({ page }) => {
	test.setTimeout(180_000);
	test.skip(isComposed, 'Fixture-only: creates a playlist through the fixture API.');
	await signIn(page);
	await ensurePlaylist(page);
	for (const width of [600, 768, 1024, 1440]) {
		await page.setViewportSize({ width, height: 900 });
		for (const entry of PAGES) {
			await page.goto(entry.path);
			const sort = page.getByLabel(entry.label);
			await expect(sort).toBeVisible();
			const geometry = await pillGeometry(page);
			expect(geometry.selectHeight, `${entry.path} @${width} height`).toBeGreaterThanOrEqual(43.5);
			expect(geometry.selectHeight, `${entry.path} @${width} height`).toBeLessThanOrEqual(44.5);
			expect(geometry.labelHeight).toBeGreaterThanOrEqual(43.5);
			// Desktop (fine pointer in the Desktop Chrome project): >= 14px.
			expect(geometry.fontSize, `${entry.path} @${width} font`).toBeGreaterThanOrEqual(14);
			expect(geometry.appearance).toBe('none');
			expect(geometry.afterDisplay).not.toBe('none');
			expect(geometry.pointerEvents).toBe('none');
			// Chevron box and its visible ink stay at least 12px from the edge.
			expect(geometry.insetInlineEnd, `${entry.path} @${width} inset`).toBeGreaterThanOrEqual(12);
			expect(chevronGap(geometry), `${entry.path} @${width} gap`).toBeGreaterThanOrEqual(12);
			// Text reserves room past the whole chevron box.
			expect(geometry.paddingInlineEnd).toBeGreaterThanOrEqual(
				geometry.insetInlineEnd + geometry.afterWidth
			);
			await expectNoHorizontalOverflow(page, width);
		}
	}
});

test('sort pill has a quiet local focus state, and 200% text keeps the chevron clear', async ({
	page
}) => {
	test.setTimeout(120_000);
	test.skip(isComposed, 'Fixture-only: creates a playlist through the fixture API.');
	await page.setViewportSize({ width: 1024, height: 900 });
	await signIn(page);
	await ensurePlaylist(page);
	for (const entry of PAGES) {
		await page.goto(entry.path);
		const sort = page.getByLabel(entry.label);
		await expect(sort).toBeVisible();
		const idle = await sort.evaluate((el) => {
			const style = getComputedStyle(el);
			return { border: style.borderColor, background: style.backgroundColor };
		});
		await sort.focus();
		await expect(sort).toBeFocused();
		await expect(sort).toHaveCSS('outline-style', 'none');
		await expect(sort).toHaveCSS('box-shadow', 'none');
		const focused = await sort.evaluate((el) => {
			const style = getComputedStyle(el);
			return { border: style.borderColor, background: style.backgroundColor };
		});
		expect(focused.border).not.toBe(idle.border);
		expect(focused.background).not.toBe(idle.background);
		await sort.blur();
	}

	// 200% text at 768px: the pill widens (rem width), the chevron inset is a
	// rem token too, the height stays the fixed 44px control, nothing overflows.
	await page.setViewportSize({ width: 768, height: 900 });
	for (const entry of PAGES) {
		await page.goto(entry.path);
		await expect(page.getByLabel(entry.label)).toBeVisible();
		await page.addStyleTag({ content: 'html { font-size: 200%; }' });
		const geometry = await pillGeometry(page);
		expect(geometry.selectHeight).toBeGreaterThanOrEqual(43.5);
		expect(geometry.selectHeight).toBeLessThanOrEqual(44.5);
		expect(chevronGap(geometry)).toBeGreaterThanOrEqual(12);
		expect(geometry.paddingInlineEnd).toBeGreaterThanOrEqual(
			geometry.insetInlineEnd + geometry.afterWidth
		);
		// The pill itself stays inside the viewport. (Playlists' header row
		// as a whole can still overflow at 200% text via the New playlist
		// button — pre-existing, at the same widths the old select had.)
		const pillBox = await page.locator('.select-pill').boundingBox();
		expect(pillBox).not.toBeNull();
		expect(pillBox!.x).toBeGreaterThanOrEqual(0);
		expect(pillBox!.x + pillBox!.width).toBeLessThanOrEqual(768);
	}

	// 320px @200%: the phone gear circle is unchanged (44px, chevron hidden,
	// invisible 16px overlay select) and nothing overflows horizontally.
	await page.setViewportSize({ width: 320, height: 700 });
	for (const entry of PAGES) {
		await page.goto(entry.path);
		await expect(page.getByLabel(entry.label)).toBeAttached();
		await page.addStyleTag({ content: 'html { font-size: 200%; }' });
		const geometry = await pillGeometry(page);
		const box = await page.locator('.select-pill').boundingBox();
		expect(box?.width).toBeGreaterThanOrEqual(43.5);
		expect(box?.width).toBeLessThanOrEqual(44.5);
		expect(box?.height).toBeGreaterThanOrEqual(43.5);
		expect(box?.height).toBeLessThanOrEqual(44.5);
		expect(geometry.afterDisplay).toBe('none');
		expect(geometry.fontSize).toBe(16);
		expect(geometry.opacity).toBe('0');
		await expectNoHorizontalOverflow(page, 320);
	}
});

const PALETTES = [
	{ name: 'mono', radio: 'Mono (default)' },
	{ name: 'classic', radio: 'Classic' },
	{ name: 'ocean', radio: 'Ocean' },
	{ name: 'lilac', radio: 'Lilac' }
] as const;

async function choosePalette(page: Page, slot: 'Day' | 'Night', radioName: string): Promise<void> {
	const radio = page
		.getByRole('group', { name: `${slot} palette` })
		.getByRole('radio', { name: radioName });
	if (await radio.isChecked()) return;
	const saved = page.waitForResponse(
		(response) =>
			response.url().endsWith('/preferences/appearance') &&
			response.request().method() === 'PUT'
	);
	await radio.check();
	expect((await saved).ok()).toBe(true);
}

async function setMode(page: Page, mode: 'light' | 'dark'): Promise<void> {
	await page.evaluate(async (value) => {
		const state = await (await fetch('/api/v1/auth/state')).json();
		const response = await fetch('/api/v1/preferences/appearance', {
			method: 'PUT',
			headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': state.csrfToken },
			body: JSON.stringify({ mode: value })
		});
		if (!response.ok) throw new Error(`mode PUT ${response.status}`);
	}, mode);
	await page.reload();
	await expect(page.locator('html')).toHaveAttribute('data-theme', mode);
}

test('chevron contrast is at least 4.5:1 in every palette, day and night', async ({ page }) => {
	test.setTimeout(300_000);
	test.skip(isComposed, 'Fixture-only: creates a playlist through the fixture API.');
	await page.setViewportSize({ width: 1024, height: 900 });
	await signIn(page);
	await ensurePlaylist(page);
	const ratios: string[] = [];
	for (const palette of PALETTES) {
		await page.goto('/settings');
		await expect(page.getByRole('group', { name: 'Day palette' })).toBeEnabled();
		await choosePalette(page, 'Day', palette.radio);
		await choosePalette(page, 'Night', palette.radio);
		for (const mode of ['light', 'dark'] as const) {
			for (const entry of PAGES) {
				await page.goto(entry.path);
				await setMode(page, mode);
				await expect(page.locator('html')).toHaveAttribute('data-palette', palette.name);
				await expect(page.getByLabel(entry.label)).toBeVisible();
				const colours = await pillColours(page);
				// The chevron is painted with the ink token: same computed
				// colour as the select text.
				expect(colours.chevron).toBe(colours.ink);
				const ratio = contrast(colours.chevron, colours.pill);
				ratios.push(`${palette.name}/${mode}/${entry.path}: ${ratio.toFixed(2)}`);
				expect(ratio, `${palette.name} ${mode} ${entry.path}`).toBeGreaterThanOrEqual(4.5);
				expect(chevronGap(await pillGeometry(page))).toBeGreaterThanOrEqual(12);
			}
		}
	}
	// Surface the measured table in the test output on failure runs.
	expect(ratios).toHaveLength(PALETTES.length * 2 * PAGES.length);
	// Leave the shared account on System+Mono for later spec files.
	await page.evaluate(async () => {
		const state = await (await fetch('/api/v1/auth/state')).json();
		await fetch('/api/v1/preferences/appearance', {
			method: 'PUT',
			headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': state.csrfToken },
			body: JSON.stringify({ day: 'mono', night: 'mono', mode: 'system' })
		});
	});
});
