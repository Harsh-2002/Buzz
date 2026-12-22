import { expect, test, type Page, type APIRequestContext } from '@playwright/test';
import { PALETTES, PALETTE_NAMES } from '../src/lib/state/theme-palettes.ts';
import { e2ePassword, e2eUsername } from './e2e-env.ts';

declare global {
	interface Window {
		__bootSeen?: {
			text: string;
			bg: string;
			ink: string;
			muted: string;
			line: string;
			accent: string;
			accentHover: string;
			accentInk: string;
			themeColor: string;
			icon: string | null;
			icon32: string | null;
			icon16: string | null;
			ico: string | null;
			apple: string | null;
			manifest: string | null;
		} | null;
	}
}

const PALETTE_SEQUENCE = ['mono', 'ocean', 'lilac', 'classic'] as const;

async function signIn(page: Page): Promise<void> {
	await page.goto('/setup');
	await page.getByLabel('Username').fill(e2eUsername);
	await page.getByLabel('Password').fill(e2ePassword);
	await page.getByRole('button', { name: 'Sign in', exact: true }).click();
	await page.waitForURL('/');
	await page.goto('/settings');
	await expect(page.getByRole('group', { name: 'Day palette' })).toBeEnabled();
}

async function choosePalette(page: Page, slot: 'Day' | 'Night', name: string): Promise<void> {
	const group = page.getByRole('group', { name: `${slot} palette` });
	const radio = group.getByRole('radio', { name });
	// Mono is the default in both slots, so sweeping to it from a fresh
	// sign-in is already the saved choice: no PUT fires and nothing changes.
	if (await radio.isChecked()) return;
	const saved = page.waitForResponse(
		(response) =>
			response.url().endsWith('/preferences/appearance') &&
			response.request().method() === 'PUT'
	);
	await radio.check();
	expect((await saved).ok()).toBe(true);
	await expect(page.getByRole('status').filter({ hasText: 'Palettes sync' })).toBeVisible();
}

async function expectIconSet(
	page: Page,
	palette: string,
	slot: 'day' | 'night'
): Promise<void> {
	await expect(page.locator('link[data-music-icon="svg"]')).toHaveAttribute(
		'href',
		`/icons/favicon-${palette}-${slot}.svg`
	);
	await expect(page.locator('link[data-music-icon="png32"]')).toHaveAttribute(
		'href',
		`/icons/favicon-${palette}-${slot}-32.png`
	);
	await expect(page.locator('link[data-music-icon="png16"]')).toHaveAttribute(
		'href',
		`/icons/favicon-${palette}-${slot}-16.png`
	);
	await expect(page.locator('link[data-music-icon="ico"]')).toHaveAttribute(
		'href',
		`/icons/favicon-${palette}-${slot}.ico`
	);
	await expect(page.locator('link[data-music-apple-icon]')).toHaveAttribute(
		'href',
		`/icons/apple-touch-icon-${palette}-${slot}.png`
	);
	await expect(page.locator('link[data-music-manifest]')).toHaveAttribute(
		'href',
		`/manifests/${palette}-${slot}.webmanifest`
	);
}

function pngSize(buffer: Buffer): { width: number; height: number } {
	expect(buffer.subarray(0, 8).toString('hex')).toBe('89504e470d0a1a0a');
	return { width: buffer.readUInt32BE(16), height: buffer.readUInt32BE(20) };
}

async function expectAsset(
	request: APIRequestContext,
	baseURL: string,
	href: string,
	kind: 'svg' | 'png' | 'ico' | 'manifest',
	expectedSize?: { width: number; height: number }
): Promise<void> {
	const response = await request.get(new URL(href, baseURL).toString());
	expect(response.status(), href).toBe(200);
	const type = response.headers()['content-type'] ?? '';
	if (kind === 'svg') {
		expect(type, href).toContain('image/svg+xml');
		expect(await response.text(), href).toContain('<svg');
	} else if (kind === 'png') {
		expect(type, href).toBe('image/png');
		const body = await response.body();
		const size = pngSize(body);
		if (expectedSize) {
			expect(size, href).toEqual(expectedSize);
		}
	} else if (kind === 'ico') {
		expect(type, href).toMatch(/image\/(x-icon|vnd\.microsoft\.icon)/);
		const body = await response.body();
		expect(body.subarray(0, 4).toString('hex'), href).toBe('00000100');
		expect(body.readUInt16LE(4), href).toBeGreaterThanOrEqual(2);
	} else {
		expect(type, href).toMatch(/application\/(manifest\+json|json)|text\/manifest/);
		const manifest = await response.json();
		expect(manifest.name, href).toBe('Buzz');
		expect(manifest.short_name, href).toBe('Buzz');
	}
}

test('first paint uses the cached palette for the boot shell and every head link', async ({
	page
}) => {
	await page.addInitScript(() => {
		window.__bootSeen = null;
		const record = () => {
			const boot = document.getElementById('music-boot');
			if (!boot || window.__bootSeen) return;
			const style = getComputedStyle(document.documentElement);
			const href = (selector: string) =>
				document.querySelector(selector)?.getAttribute('href') ?? null;
			window.__bootSeen = {
				text: boot.textContent ?? '',
				bg: style.getPropertyValue('--boot-bg').trim(),
				ink: style.getPropertyValue('--boot-ink').trim(),
				muted: style.getPropertyValue('--boot-muted').trim(),
				line: style.getPropertyValue('--boot-line').trim(),
				accent: style.getPropertyValue('--boot-accent').trim(),
				accentHover: style.getPropertyValue('--boot-accent-hover').trim(),
				accentInk: style.getPropertyValue('--boot-accent-ink').trim(),
				themeColor: document
					.querySelector('meta[name="theme-color"]')
					?.getAttribute('content') ?? '',
				icon: href('link[data-music-icon="svg"]'),
				icon32: href('link[data-music-icon="png32"]'),
				icon16: href('link[data-music-icon="png16"]'),
				ico: href('link[data-music-icon="ico"]'),
				apple: href('link[data-music-apple-icon]'),
				manifest: href('link[data-music-manifest]')
			};
		};
		new MutationObserver(record).observe(document, { subtree: true, childList: true });
		record();
	});

	await page.goto('/setup');
	await expect(page.locator('meta[name="application-name"]')).toHaveAttribute('content', 'Buzz');
	await expect(page.locator('meta[name="apple-mobile-web-app-title"]')).toHaveAttribute(
		'content',
		'Buzz'
	);
	for (const slot of ['day', 'night'] as const) {
		for (const palette of PALETTE_SEQUENCE) {
			await page.evaluate(
				({ palette, slot }) => {
						localStorage.setItem(
						'music.account.v1',
						JSON.stringify({ authenticated: true, accountKey: 'acct-boot' })
					);
					// Deliberately omit boot tokens: this exercises the in-document
					// palette table before the palette cache has boot data.
					const palettes =
						slot === 'day'
							? { day: palette, night: 'lilac' }
							: { day: 'ocean', night: palette };
					localStorage.setItem(
						'music.appearance.acct-boot',
						JSON.stringify({
							palettes,
							mode: slot === 'day' ? 'light' : 'dark',
							modeSet: true
						})
					);
				},
				{ palette, slot }
			);
			await page.reload();
			await expect.poll(() => page.evaluate(() => window.__bootSeen)).not.toBeNull();
			const seen = await page.evaluate(() => window.__bootSeen);
			const roles = PALETTES[palette][slot];
			expect(seen?.text, `${palette}/${slot} boot copy`).toContain('Buzz');
			expect(seen?.text, `${palette}/${slot} boot copy`).not.toMatch(/Jellyfin|Radio/i);
			expect(seen, `${palette}/${slot}`).toMatchObject({
				bg: roles[0],
				ink: roles[1],
				muted: roles[2],
				line: `${roles[1]}24`,
				accent: roles[7],
				accentHover: roles[8],
				accentInk: roles[9],
				themeColor: roles[0],
				icon: `/icons/favicon-${palette}-${slot}.svg`,
				icon32: `/icons/favicon-${palette}-${slot}-32.png`,
				icon16: `/icons/favicon-${palette}-${slot}-16.png`,
				ico: `/icons/favicon-${palette}-${slot}.ico`,
				apple: `/icons/apple-touch-icon-${palette}-${slot}.png`,
				manifest: `/manifests/${palette}-${slot}.webmanifest`
			});
		}
	}

	// Once the palette cache has boot tokens (written by acceptPalettes), the
	// first paint uses them verbatim instead of the mirrored table.
	await page.evaluate(() => {
		localStorage.setItem(
			'music.appearance.acct-boot',
			JSON.stringify({
				mode: 'light',
				modeSet: true,
				palettes: { day: 'ocean', night: 'lilac' },
				dayBoot: {
					bg: '#102030',
					ink: '#f0f1f2',
					muted: '#a0b0c0',
					line: '#f0f1f224',
					accent: '#203040',
					accentHover: '#304050',
					accentInk: '#ffffff'
				}
			})
		);
	});
	await page.reload();
	await expect.poll(() => page.evaluate(() => window.__bootSeen)).not.toBeNull();
	const cached = await page.evaluate(() => window.__bootSeen);
	expect(cached).toMatchObject({
		bg: '#102030',
		ink: '#f0f1f2',
		muted: '#a0b0c0',
		line: '#f0f1f224',
		accent: '#203040',
		accentHover: '#304050',
		accentInk: '#ffffff',
		themeColor: '#102030',
		icon: '/icons/favicon-ocean-day.svg',
		manifest: '/manifests/ocean-day.webmanifest'
	});
});

test('palette and System changes update the live icon, touch icon, manifest, and launch links', async ({
	page,
	request,
	baseURL
}) => {
	await page.setViewportSize({ width: 390, height: 844 });
	await signIn(page);

	const themeGroup = page.getByRole('group', { name: 'Theme' });
	await choosePalette(page, 'Night', 'Lilac');
	await themeGroup.locator('label', { hasText: 'Light' }).click();
	await expect(page.locator('html')).toHaveAttribute('data-theme', 'light');

	for (const palette of PALETTE_SEQUENCE) {
		await choosePalette(page, 'Day', PALETTES[palette].name);
		await expectIconSet(page, palette, 'day');
		await expect(page.locator('meta[name="theme-color"]')).toHaveAttribute(
			'content',
			PALETTES[palette].day[0]
		);
		// There is no OS launch image: the single splash is in the page.
		await expect(page.locator('link[rel="apple-touch-startup-image"]')).toHaveCount(0);
	}

	await themeGroup.locator('label', { hasText: 'Dark' }).click();
	await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark');
	for (const palette of PALETTE_SEQUENCE) {
		await choosePalette(page, 'Night', PALETTES[palette].name);
		await expectIconSet(page, palette, 'night');
		await expect(page.locator('meta[name="theme-color"]')).toHaveAttribute(
			'content',
			PALETTES[palette].night[0]
		);
	}

	// System mode must repaint the icon set when the OS flips, without a reload.
	await themeGroup.locator('label', { hasText: 'System' }).click();
	await page.emulateMedia({ colorScheme: 'light' });
	await expect(page.locator('html')).toHaveAttribute('data-theme', 'light');
	await expectIconSet(page, 'classic', 'day');
	await page.emulateMedia({ colorScheme: 'dark' });
	await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark');
	await expectIconSet(page, 'classic', 'night');

	// Leave the pair deliberately different so the day and night launch assets
	// cannot collapse into the same URL set during the sweep below.
	await choosePalette(page, 'Day', 'Ocean');
	await choosePalette(page, 'Night', 'Lilac');
	await expectIconSet(page, 'lilac', 'night');

	// Every URL currently referenced by the live document must resolve.
	const referenced = await page.evaluate(() => {
		const links = Array.from(
			document.querySelectorAll(
				'link[rel~="icon"], link[rel="apple-touch-icon"], link[rel="manifest"]'
			)
		);
		return links
			.map((link) => link.getAttribute('href'))
			.filter((href): href is string => Boolean(href));
	});
	const unique = [...new Set(referenced)];
	expect(unique.length).toBeGreaterThanOrEqual(5);
	// iOS applies its own mask to the touch icon, and Android may crop the
	// maskable icon to a circle. Both must be opaque before the OS gets them.
	for (const palette of PALETTE_NAMES) {
		for (const slot of ['day', 'night'] as const) {
			for (const href of [
				`/icons/apple-touch-icon-${palette}-${slot}.png`,
				`/icons/icon-${palette}-${slot}-maskable-512.png`
			]) {
				const alpha = await page.evaluate(async (src) => {
					const image = new Image();
					image.src = src;
					await image.decode();
					const canvas = document.createElement('canvas');
					canvas.width = image.naturalWidth;
					canvas.height = image.naturalHeight;
					const context = canvas.getContext('2d');
					context!.drawImage(image, 0, 0);
					return context!.getImageData(0, 0, 1, 1).data[3];
				}, href);
				expect(alpha, href).toBe(255);
			}
		}
	}

	for (const href of unique) {
		if (href.endsWith('.webmanifest')) {
			await expectAsset(request, baseURL!, href, 'manifest');
		} else if (href.endsWith('.svg')) {
			await expectAsset(request, baseURL!, href, 'svg');
		} else if (href.endsWith('.ico')) {
			await expectAsset(request, baseURL!, href, 'ico');
		} else if (href.includes('apple-touch-icon')) {
			await expectAsset(request, baseURL!, href, 'png', { width: 180, height: 180 });
		} else if (href.includes('favicon-') && href.endsWith('-16.png')) {
			await expectAsset(request, baseURL!, href, 'png', { width: 16, height: 16 });
		} else if (href.includes('favicon-') && href.endsWith('-32.png')) {
			await expectAsset(request, baseURL!, href, 'png', { width: 32, height: 32 });
		} else if (href.startsWith('/splash/')) {
			const match = /-(\d+)x(\d+)\.png$/.exec(href);
			expect(match, href).not.toBeNull();
			await expectAsset(request, baseURL!, href, 'png', {
				width: Number(match![1]),
				height: Number(match![2])
			});
		} else {
			throw new Error(`Unclassified referenced asset: ${href}`);
		}
	}

	// Restore the shared fixture defaults so later specs see System+Mono.
	await choosePalette(page, 'Day', 'Mono (default)');
	await choosePalette(page, 'Night', 'Mono (default)');
	await expect(page.locator('html')).toHaveAttribute('data-theme-mode', 'system');
	await expect(page.locator('html')).toHaveAttribute('data-palette', 'mono');
});

test('every palette manifest names the app Music and matches its palette tokens', async ({
	request,
	baseURL
}) => {
	for (const palette of PALETTE_NAMES) {
		for (const slot of ['day', 'night'] as const) {
			const href = `/manifests/${palette}-${slot}.webmanifest`;
			const response = await request.get(new URL(href, baseURL!).toString());
			expect(response.status(), href).toBe(200);
			const manifest = await response.json();
			expect(manifest.name, href).toBe('Buzz');
			expect(manifest.short_name, href).toBe('Buzz');
			expect(manifest.description, href).toBe('Your personal music library.');
			expect(manifest.id, href).toBe('/');
			expect(manifest.start_url, href).toBe('/');
			expect(manifest.scope, href).toBe('/');
			expect(manifest.display, href).toBe('standalone');
			expect(manifest.theme_color, href).toBe(PALETTES[palette][slot][0]);
			expect(manifest.background_color, href).toBe(PALETTES[palette][slot][0]);
			const icons = manifest.icons as Array<{
				src: string;
				sizes: string;
				type: string;
				purpose: string;
			}>;
			expect(
				icons.map((icon) => [icon.sizes, icon.purpose, icon.type]),
				href
			).toEqual([
				['192x192', 'any', 'image/png'],
				['512x512', 'any', 'image/png'],
				['512x512', 'maskable', 'image/png'],
				['any', 'any', 'image/svg+xml']
			]);
			for (const icon of icons) {
				if (icon.type === 'image/svg+xml') {
					await expectAsset(request, baseURL!, icon.src, 'svg');
					continue;
				}
				const [width, height] = icon.sizes.split('x').map(Number);
				await expectAsset(request, baseURL!, icon.src, 'png', { width, height });
			}
		}
	}
});
