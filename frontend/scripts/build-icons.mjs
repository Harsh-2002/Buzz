#!/usr/bin/env node
/**
 * Music app icon generator.
 *
 * CONCEPT — beamed eighth notes
 * The mark is the universally understood music glyph: two note heads joined
 * by a slanted beam, drawn as one bold filled silhouette with softly rounded
 * corners (see APP_GLYPH_PATH in app-icon-spec.ts). It sits on a solid
 * rounded-square tile. There are no hairlines, gradients or bitmap-only
 * details: at 16 px the beam, both heads and both stems still read, and the
 * 50/512 stems are ~1.5 px wide at that size. Maskable icons scale the glyph
 * inside the 80% safe circle; the Apple touch icon is an opaque full-bleed
 * square (iOS rounds it).
 *
 * COLOUR
 * The favicon/manifest tile uses the palette accent, the mark uses the palette
 * accent-ink. All pairs come from theme-palettes.ts and are checked for
 * contrast (glyph on tile >= 3:1).
 * Day and night are generated separately for every palette, so the favicon,
 * Home Screen icon and manifest colours all agree with the
 * effective appearance.
 *
 * The one exception is the Apple touch icon. A Home Screen web clip gets a
 * single touch icon and iOS derives its Dark/Tinted/Clear appearances from
 * its luminance, so that icon alone uses the APPLE_TOUCH_ICONS colourway in
 * app-icon-spec.ts: a deep, dark, saturated tile with a near-white glyph in
 * every variant (see the spec for the rule and the thresholds).
 *
 * OUTPUT
 * - /favicon.svg, /favicon.ico, /favicon-16.png, /favicon-32.png (defaults)
 * - /icons/favicon-<palette>-<day|night>.svg, -16/-32.png, .ico
 * - /icons/apple-touch-icon-<palette>-<day|night>.png (180 px, opaque)
 * - /icons/icon-<palette>-<day|night>-192/-512.png, maskable-512, and .svg
 * - /manifests/<palette>-<day|night>.webmanifest
 * - /manifest.webmanifest (Mono-night canvas, Mono-day artwork default)
 *
 * Run offline from frontend/: `node scripts/build-icons.mjs`
 * The renderer is the Playwright Chromium already installed in node_modules.
 */

import { chromium } from '@playwright/test';
import { mkdir, readdir, rm, stat, writeFile } from 'node:fs/promises';
import { join, relative } from 'node:path';
import { fileURLToPath } from 'node:url';
import {
	APPLE_TOUCH_GLYPH_CENTRE_X,
	APPLE_TOUCH_GLYPH_CENTRE_Y,
	APPLE_TOUCH_ICONS,
	APPLE_TOUCH_INSET,
	APP_DESCRIPTION,
	DEFAULT_ICON_ARTWORK_SLOT,
	DEFAULT_ICON_MANIFEST_SLOT,
	DEFAULT_ICON_PALETTE,
	APP_GLYPH_PATH,
	APP_GLYPH_STROKE,
	APP_NAME,
	APP_TILE_RADIUS,
} from '../src/lib/state/app-icon-spec.ts';
import { PALETTES, PALETTE_NAMES } from '../src/lib/state/theme-palettes.ts';

const root = fileURLToPath(new URL('..', import.meta.url));
const staticDir = join(root, 'static');
const iconsDir = join(staticDir, 'icons');
const manifestsDir = join(staticDir, 'manifests');

const SLOTS = ['day', 'night'];
// Palette-less defaults (Mono family; see app-icon-spec.ts): artwork copies
// the Mono day variant (black tile, white glyph, mode-independent) and the
// palette-less manifest uses the Mono night canvas (dark boot default).

// Inset of the glyph inside the maskable icon. The maskable value keeps
// every glyph pixel inside the 80% safe circle (tests/app-icons.unit.ts
// measures the rendered PNG). The Apple touch icon inset is
// APPLE_TOUCH_INSET in app-icon-spec.ts, shared with the unit test.
const MASKABLE_INSET = 0.82;
function roles(name, slot) {
	return PALETTES[name][slot];
}

function colorway(name, slot) {
	const [canvas, ink, , , , , , accent, , accentInk] = roles(name, slot);
	return { canvas, ink, accent, accentInk };
}

function mark(fg, inset = 1) {
	const path = `<path d="${APP_GLYPH_PATH}" fill="${fg}" stroke="${fg}" stroke-width="${APP_GLYPH_STROKE}" stroke-linejoin="round" />`;
	return inset === 1
		? path
		: `<g transform="translate(256 256) scale(${inset}) translate(-256 -256)">${path}</g>`;
}

function tileSvg(name, slot, { rounded = true, inset = 1 } = {}) {
	const { accent, accentInk } = colorway(name, slot);
	const radius = rounded ? ` rx="${APP_TILE_RADIUS}"` : '';
	return `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 512 512" role="img" aria-label="${APP_NAME}"><rect width="512" height="512"${radius} fill="${accent}" />${mark(accentInk, inset)}</svg>`;
}

/**
 * The iOS touch icon: full-bleed square (no baked rounding — iOS masks it),
 * dark tile with a near-white glyph from APPLE_TOUCH_ICONS, scaled about the
 * glyph bounding-box centre so the rendered glyph is centred in the tile.
 * See app-icon-spec.ts for why the polarity must not follow the palette
 * accent pair.
 */
function appleTileSvg(name, slot) {
	const { tile, glyph } = APPLE_TOUCH_ICONS[name][slot];
	const path = `<path d="${APP_GLYPH_PATH}" fill="${glyph}" stroke="${glyph}" stroke-width="${APP_GLYPH_STROKE}" stroke-linejoin="round" />`;
	const transform =
		`translate(256 256) scale(${APPLE_TOUCH_INSET}) ` +
		`translate(-${APPLE_TOUCH_GLYPH_CENTRE_X} -${APPLE_TOUCH_GLYPH_CENTRE_Y})`;
	return (
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 512 512" role="img" ` +
		`aria-label="${APP_NAME}"><rect width="512" height="512" fill="${tile}" />` +
		`<g transform="${transform}">${path}</g></svg>`
	);
}

function ico(entries) {
	const header = Buffer.alloc(6);
	header.writeUInt16LE(0, 0);
	header.writeUInt16LE(1, 2);
	header.writeUInt16LE(entries.length, 4);
	const directory = Buffer.alloc(16 * entries.length);
	let offset = 6 + directory.length;
	entries.forEach(({ size, png }, index) => {
		const at = index * 16;
		directory.writeUInt8(size >= 256 ? 0 : size, at);
		directory.writeUInt8(size >= 256 ? 0 : size, at + 1);
		directory.writeUInt8(0, at + 2);
		directory.writeUInt8(0, at + 3);
		directory.writeUInt16LE(1, at + 4);
		directory.writeUInt16LE(32, at + 6);
		directory.writeUInt32LE(png.length, at + 8);
		directory.writeUInt32LE(offset, at + 12);
		offset += png.length;
	});
	return Buffer.concat([header, directory, ...entries.map((entry) => entry.png)]);
}

function manifestFor(name, slot) {
	const { canvas } = colorway(name, slot);
	const prefix = `icon-${name}-${slot}`;
	return {
		id: '/',
		name: APP_NAME,
		short_name: APP_NAME,
		description: APP_DESCRIPTION,
		start_url: '/',
		scope: '/',
		display: 'standalone',
		orientation: 'any',
		background_color: canvas,
		theme_color: canvas,
		categories: ['music', 'entertainment'],
		icons: [
			{
				src: `/icons/${prefix}-192.png`,
				sizes: '192x192',
				type: 'image/png',
				purpose: 'any'
			},
			{
				src: `/icons/${prefix}-512.png`,
				sizes: '512x512',
				type: 'image/png',
				purpose: 'any'
			},
			{
				src: `/icons/${prefix}-maskable-512.png`,
				sizes: '512x512',
				type: 'image/png',
				purpose: 'maskable'
			},
			{
				src: `/icons/${prefix}.svg`,
				sizes: 'any',
				type: 'image/svg+xml',
				purpose: 'any'
			}
		],
		shortcuts: [
			{ name: 'Search', url: '/search' },
			{ name: 'Liked Songs', url: '/library/liked' }
		]
	};
}

function manifestText(manifest) {
	return `${JSON.stringify(manifest, null, '\t')}\n`;
}

async function walk(dir) {
	const entries = await readdir(dir, { withFileTypes: true });
	const files = [];
	for (const entry of entries) {
		const path = join(dir, entry.name);
		if (entry.isDirectory()) files.push(...(await walk(path)));
		else if (entry.isFile()) files.push(path);
	}
	return files;
}

function formatBytes(bytes) {
	if (bytes < 1024) return `${bytes} B`;
	if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
	return `${(bytes / (1024 * 1024)).toFixed(2)} MB`;
}

async function main() {
	await rm(iconsDir, { recursive: true, force: true });
	await rm(manifestsDir, { recursive: true, force: true });
	await Promise.all([
		mkdir(iconsDir, { recursive: true }),
		mkdir(manifestsDir, { recursive: true })
	]);

	const browser = await chromium.launch({ headless: true });
	const page = await browser.newPage({ deviceScaleFactor: 1 });
	page.setDefaultTimeout(30_000);

	async function render(svg, width, height, { omitBackground = true } = {}) {
		await page.setViewportSize({ width, height });
		const sized = svg.replace('<svg ', `<svg width="${width}" height="${height}" `);
		await page.setContent(
			`<!doctype html><style>html,body{margin:0;padding:0;background:transparent}svg{display:block}</style>${sized}`,
			{ waitUntil: 'load' }
		);
		return page.screenshot({ omitBackground, type: 'png' });
	}

	async function writePng(path, buffer) {
		await writeFile(path, buffer);
	}

	const variantPngs = new Map();

	for (const name of PALETTE_NAMES) {
		for (const slot of SLOTS) {
			const key = `${name}-${slot}`;
			const svg = tileSvg(name, slot);
			const appleSvg = appleTileSvg(name, slot);
			const maskableSvg = tileSvg(name, slot, { rounded: false, inset: MASKABLE_INSET });

			const faviconSvg = `${svg}\n`;
			await writeFile(join(iconsDir, `favicon-${key}.svg`), faviconSvg);
			await writeFile(join(iconsDir, `icon-${key}.svg`), `${svg}\n`);

			const png16 = await render(svg, 16, 16);
			const png32 = await render(svg, 32, 32);
			const png48 = await render(svg, 48, 48);
			await writePng(join(iconsDir, `favicon-${key}-16.png`), png16);
			await writePng(join(iconsDir, `favicon-${key}-32.png`), png32);
			await writeFile(
				join(iconsDir, `favicon-${key}.ico`),
				ico([
					{ size: 16, png: png16 },
					{ size: 32, png: png32 },
					{ size: 48, png: png48 }
				])
			);

			await writePng(
				join(iconsDir, `apple-touch-icon-${key}.png`),
				await render(appleSvg, 180, 180, { omitBackground: false })
			);
			await writePng(join(iconsDir, `icon-${key}-192.png`), await render(svg, 192, 192));
			await writePng(join(iconsDir, `icon-${key}-512.png`), await render(svg, 512, 512));
			await writePng(
				join(iconsDir, `icon-${key}-maskable-512.png`),
				await render(maskableSvg, 512, 512, { omitBackground: false })
			);

			await writeFile(
				join(manifestsDir, `${key}.webmanifest`),
				manifestText(manifestFor(name, slot))
			);

			variantPngs.set(key, { svg, appleSvg, maskableSvg });
		}
	}

	// Defaults are the Mono family the app boots with before an account is
	// known (see app-icon-spec.ts). The runtime swaps to the live palette
	// and mode.
	const defaults = variantPngs.get(`${DEFAULT_ICON_PALETTE}-${DEFAULT_ICON_ARTWORK_SLOT}`);
	await writeFile(join(staticDir, 'favicon.svg'), `${defaults.svg}\n`);
	await writePng(
		join(staticDir, 'favicon-16.png'),
		await render(defaults.svg, 16, 16)
	);
	await writePng(
		join(staticDir, 'favicon-32.png'),
		await render(defaults.svg, 32, 32)
	);
	await writeFile(
		join(staticDir, 'favicon.ico'),
		ico([
			{ size: 16, png: await render(defaults.svg, 16, 16) },
			{ size: 32, png: await render(defaults.svg, 32, 32) },
			{ size: 48, png: await render(defaults.svg, 48, 48) }
		])
	);
	await writeFile(join(iconsDir, 'icon.svg'), `${defaults.svg}\n`);
	await writePng(
		join(iconsDir, 'apple-touch-icon.png'),
		await render(defaults.appleSvg, 180, 180, { omitBackground: false })
	);
	await writePng(join(iconsDir, 'icon-192.png'), await render(defaults.svg, 192, 192));
	await writePng(join(iconsDir, 'icon-512.png'), await render(defaults.svg, 512, 512));
	await writePng(
		join(iconsDir, 'icon-maskable-512.png'),
		await render(defaults.maskableSvg, 512, 512, { omitBackground: false })
	);
	await writeFile(
		join(staticDir, 'manifest.webmanifest'),
		manifestText(manifestFor(DEFAULT_ICON_PALETTE, DEFAULT_ICON_MANIFEST_SLOT))
	);

	await page.close();
	await browser.close();

	const files = [
		...(await walk(iconsDir)),
		...(await walk(manifestsDir)),
		join(staticDir, 'favicon.svg'),
		join(staticDir, 'favicon.ico'),
		join(staticDir, 'favicon-16.png'),
		join(staticDir, 'favicon-32.png'),
		join(staticDir, 'manifest.webmanifest')
	];
	const unique = [...new Set(files)];
	const groups = new Map();
	let total = 0;
	for (const file of unique) {
		const info = await stat(file);
		total += info.size;
		const category = relative(staticDir, file).startsWith('icons/')
			? 'icons'
			: relative(staticDir, file).startsWith('manifests/')
				? 'manifests'
				: 'favicon defaults';
		const group = groups.get(category) ?? { count: 0, bytes: 0 };
		group.count += 1;
		group.bytes += info.size;
		groups.set(category, group);
	}
	console.log(`${APP_NAME} icon assets`);
	for (const [category, group] of groups) {
		console.log(`  ${category}: ${group.count} files, ${formatBytes(group.bytes)}`);
	}
	console.log(`  total: ${unique.length} files, ${formatBytes(total)}`);
}

await main().catch((error) => {
	console.error(error);
	process.exitCode = 1;
});
