import assert from 'node:assert/strict';
import { open, readFile, readdir, stat } from 'node:fs/promises';
import { test } from 'node:test';
import { inflateSync } from 'node:zlib';
import {
	APPLE_TOUCH_GLYPH_MIN_LUMINANCE,
	APPLE_TOUCH_ICONS,
	APPLE_TOUCH_MIN_CONTRAST,
	APPLE_TOUCH_TILE_MAX_LUMINANCE,
	APPLE_TOUCH_TINTED_MIN_LUMINANCE_DELTA,
	DEFAULT_ICON_ARTWORK_SLOT,
	DEFAULT_ICON_MANIFEST_SLOT,
	DEFAULT_ICON_PALETTE,
	ICON_VERSION,
	ICON_VERSION_STORAGE_KEY,
	APP_GLYPH_PATH,
	APP_GLYPH_STROKE,
	SPLASH_FADE_MS,
	SPLASH_LOADING_DELAY_MS,
	SPLASH_LOGO_CENTER_Y,
	SPLASH_LOGO_MAX_CSS_PX,
	SPLASH_LOGO_SHARE_OF_SHORT_EDGE,
	SPLASH_MAX_WAIT_MS,
	SPLASH_MIN_DISPLAY_MS,
	SPLASH_WORDMARK_GAP_RATIO,
	SPLASH_WORDMARK_RATIO
} from '../src/lib/state/app-icon-spec.ts';
import {
	DEFAULT_PALETTES,
	PALETTES,
	PALETTE_NAMES,
	paletteColors,
	type PaletteSlot
} from '../src/lib/state/theme-palettes.ts';

const SLOTS: PaletteSlot[] = ['day', 'night'];

function luminance(hex: string): number {
	const [red, green, blue] = [1, 3, 5]
		.map((start) => Number.parseInt(hex.slice(start, start + 2), 16) / 255)
		.map((value) =>
			value <= 0.04045 ? value / 12.92 : ((value + 0.055) / 1.055) ** 2.4
		);
	return 0.2126 * red + 0.7152 * green + 0.0722 * blue;
}

function contrast(a: string, b: string): number {
	const [light, dark] = [luminance(a), luminance(b)].sort((x, y) => y - x);
	return (light + 0.05) / (dark + 0.05);
}

test('every palette colourway keeps the mark at 3:1 or better', () => {
	for (const name of PALETTE_NAMES) {
		for (const slot of SLOTS) {
			const roles = PALETTES[name][slot];
			const tile = roles[7];
			const mark = roles[9];
			const canvas = roles[0];
			const accent = roles[7];
			assert.ok(
				contrast(tile, mark) >= 3,
				`${name}/${slot} icon mark ${mark} on ${tile} is ${contrast(tile, mark).toFixed(2)}:1`
			);
			// The splash wordmark is the palette ink on the canvas: body-text
			// contrast, not just the 3:1 graphics floor.
			const ink = roles[1];
			assert.ok(
				contrast(canvas, ink) >= 4.5,
				`${name}/${slot} splash wordmark ${ink} on ${canvas} is ${contrast(canvas, ink).toFixed(2)}:1`
			);
			const boot = paletteColors(name, slot);
			assert.equal(boot.bg, canvas);
			assert.equal(boot.ink, roles[1]);
			assert.equal(boot.accent, accent);
			assert.equal(boot.accentInk, roles[9]);
			assert.match(boot.line, /^#[0-9a-f]{6}[0-9a-f]{2}$/i);
		}
	}
});

test('Mono is the default palette in both slots and every token is pure neutral', () => {
	assert.deepEqual(DEFAULT_PALETTES, { day: 'mono', night: 'mono' });
	assert.equal(PALETTE_NAMES[0], 'mono');
	assert.equal(PALETTES.mono.name, 'Mono (default)');
	for (const slot of SLOTS) {
		for (const token of PALETTES.mono[slot]) {
			const [red, green, blue] = rgb(token);
			assert.equal(red, green, `mono/${slot} ${token} red/green`);
			assert.equal(green, blue, `mono/${slot} ${token} green/blue`);
		}
	}
});

test('all eight generated manifests match the palette tokens and the Music name', async () => {
	for (const name of PALETTE_NAMES) {
		for (const slot of SLOTS) {
			const path = new URL(`../static/manifests/${name}-${slot}.webmanifest`, import.meta.url);
			const manifest = JSON.parse(await readFile(path, 'utf8'));
			const canvas = PALETTES[name][slot][0];
			assert.equal(manifest.name, 'Buzz');
			assert.equal(manifest.short_name, 'Buzz');
			assert.equal(manifest.description, 'Your personal music library.');
			assert.equal(manifest.id, '/');
			assert.equal(manifest.start_url, '/');
			assert.equal(manifest.scope, '/');
			assert.equal(manifest.display, 'standalone');
			assert.equal(manifest.theme_color, canvas);
			assert.equal(manifest.background_color, canvas);
			assert.deepEqual(
				manifest.icons.map((icon: { sizes: string; purpose: string; type: string }) => [
					icon.sizes,
					icon.purpose,
					icon.type
				]),
				[
					['192x192', 'any', 'image/png'],
					['512x512', 'any', 'image/png'],
					['512x512', 'maskable', 'image/png'],
					['any', 'any', 'image/svg+xml']
				]
			);
			for (const icon of manifest.icons) {
				assert.ok(icon.src.startsWith('/icons/'), `${name}/${slot} icon ${icon.src}`);
			}
		}
	}
});

async function pngSize(url: URL): Promise<{ width: number; height: number }> {
	const handle = await open(url, 'r');
	try {
		const header = Buffer.alloc(24);
		await handle.read(header, 0, 24, 0);
		assert.equal(header.subarray(0, 8).toString('hex'), '89504e470d0a1a0a', url.pathname);
		return { width: header.readUInt32BE(16), height: header.readUInt32BE(20) };
	} finally {
		await handle.close();
	}
}

test('every generated icon has the exact dimensions its filename promises', async () => {
	const iconDir = new URL('../static/icons/', import.meta.url);
	for (const name of PALETTE_NAMES) {
		for (const slot of SLOTS) {
			const key = `${name}-${slot}`;
			for (const [file, size] of [
				[`favicon-${key}-16.png`, 16],
				[`favicon-${key}-32.png`, 32],
				[`apple-touch-icon-${key}.png`, 180],
				[`icon-${key}-192.png`, 192],
				[`icon-${key}-512.png`, 512],
				[`icon-${key}-maskable-512.png`, 512]
			] as const) {
				assert.deepEqual(
					await pngSize(new URL(file, iconDir)),
					{ width: size, height: size },
					`${name}/${slot} ${file}`
				);
			}
		}
	}
});

// ---------------------------------------------------------------------------
// Glyph geometry, as rendered. These read the generated PNG/SVG files, so they
// fail if someone edits the mark without running `npm run build:icons`, or
// edits the generator in a way that pushes the glyph outside a safe zone.
// ---------------------------------------------------------------------------

type Rgb = [number, number, number];

function rgb(hex: string): Rgb {
	return [1, 3, 5].map((start) => Number.parseInt(hex.slice(start, start + 2), 16)) as Rgb;
}

interface Png {
	width: number;
	height: number;
	/** RGBA, 8 bits per channel. */
	data: Uint8Array;
}

function decodePng(buffer: Buffer): Png {
	assert.equal(buffer.subarray(0, 8).toString('hex'), '89504e470d0a1a0a');
	let offset = 8;
	let width = 0;
	let height = 0;
	let colorType = -1;
	let palette: Rgb[] = [];
	const idat: Buffer[] = [];
	while (offset < buffer.length) {
		const length = buffer.readUInt32BE(offset);
		const type = buffer.toString('ascii', offset + 4, offset + 8);
		const body = buffer.subarray(offset + 8, offset + 8 + length);
		if (type === 'IHDR') {
			width = body.readUInt32BE(0);
			height = body.readUInt32BE(4);
			assert.equal(body[8], 8, 'bit depth');
			colorType = body[9];
			// 2 = RGB icons, 3 = indexed splash images, 6 = RGBA icons.
			assert.ok(colorType === 2 || colorType === 3 || colorType === 6, `colour type ${colorType}`);
		} else if (type === 'PLTE') {
			assert.equal(length % 3, 0, 'palette length');
			palette = [];
			for (let i = 0; i < length; i += 3) palette.push([body[i], body[i + 1], body[i + 2]]);
		} else if (type === 'IDAT') idat.push(body);
		offset += 12 + length;
	}
	const bpp = colorType === 3 ? 1 : colorType === 6 ? 4 : 3;
	const raw = inflateSync(Buffer.concat(idat));
	const stride = width * bpp;
	const out = new Uint8Array(width * height * 4);
	let prev = new Uint8Array(stride);
	for (let y = 0; y < height; y++) {
		const filter = raw[y * (stride + 1)];
		const line = new Uint8Array(raw.subarray(y * (stride + 1) + 1, (y + 1) * (stride + 1)));
		for (let i = 0; i < stride; i++) {
			const a = i >= bpp ? line[i - bpp] : 0;
			const b = prev[i];
			const c = i >= bpp ? prev[i - bpp] : 0;
			let add = 0;
			if (filter === 1) add = a;
			else if (filter === 2) add = b;
			else if (filter === 3) add = (a + b) >> 1;
			else if (filter === 4) {
				const p = a + b - c;
				const pa = Math.abs(p - a);
				const pb = Math.abs(p - b);
				const pc = Math.abs(p - c);
				add = pa <= pb && pa <= pc ? a : pb <= pc ? b : c;
			}
			line[i] = (line[i] + add) & 255;
		}
		for (let x = 0; x < width; x++) {
			const at = (y * width + x) * 4;
			if (colorType === 3) {
				const entry = palette[line[x]];
				assert.ok(entry, `palette index ${line[x]}`);
				out[at] = entry[0];
				out[at + 1] = entry[1];
				out[at + 2] = entry[2];
				out[at + 3] = 255;
			} else {
				out[at] = line[x * bpp];
				out[at + 1] = line[x * bpp + 1];
				out[at + 2] = line[x * bpp + 2];
				out[at + 3] = bpp === 4 ? line[x * bpp + 3] : 255;
			}
		}
		prev = line;
	}
	return { width, height, data: out };
}

async function loadPng(path: string): Promise<Png> {
	return decodePng(await readFile(new URL(`../static/${path}`, import.meta.url)));
}

/** 0 = tile colour, 1 = glyph colour, per pixel; null where transparent. */
function inkShare(png: Png, tile: Rgb, ink: Rgb, x: number, y: number): number | null {
	const at = (y * png.width + x) * 4;
	if (png.data[at + 3] < 128) return null;
	const span = tile.map((value, i) => ink[i] - value);
	const length = span.reduce((sum, value) => sum + value * value, 0);
	const dot = span.reduce((sum, value, i) => sum + value * (png.data[at + i] - tile[i]), 0);
	return Math.min(1, Math.max(0, dot / length));
}

function inkBox(png: Png, tile: Rgb, ink: Rgb, threshold: number) {
	let minX = png.width;
	let maxX = -1;
	let minY = png.height;
	let maxY = -1;
	let count = 0;
	let farthest = 0;
	const cx = (png.width - 1) / 2;
	const cy = (png.height - 1) / 2;
	for (let y = 0; y < png.height; y++) {
		for (let x = 0; x < png.width; x++) {
			const share = inkShare(png, tile, ink, x, y);
			if (share === null || share < threshold) continue;
			count++;
			minX = Math.min(minX, x);
			maxX = Math.max(maxX, x);
			minY = Math.min(minY, y);
			maxY = Math.max(maxY, y);
			farthest = Math.max(farthest, Math.hypot(x - cx, y - cy));
		}
	}
	return { minX, maxX, minY, maxY, count, farthest };
}

test('the boot shell mark is exactly the generated glyph', async () => {
	const html = await readFile(new URL('../src/app.html', import.meta.url), 'utf8');
	const mark = html.slice(html.indexOf('music-boot__mark" aria-hidden'));
	const svg = mark.slice(0, mark.indexOf('</svg>'));
	assert.match(svg, /<svg viewBox="0 0 512 512" width="46" height="46">/);
	assert.ok(svg.includes(`d="${APP_GLYPH_PATH}"`), 'boot shell path differs from APP_GLYPH_PATH');
	assert.ok(svg.includes(`stroke-width="${APP_GLYPH_STROKE}"`));
	assert.ok(svg.includes('rx="112"'));
	assert.ok(!svg.includes('fill="none"'), 'the glyph is a filled shape, not a thin stroke');
	// The document defaults are the Mono family: the boot shell's dark
	// default tokens are Mono night, and the default favicon loaded before
	// any account is known is the Mono day artwork (black tile, white glyph).
	assert.ok(html.includes('--boot-accent: #ededed;'));
	const favicon = await readFile(new URL('../static/favicon.svg', import.meta.url), 'utf8');
	assert.ok(favicon.includes('fill="#2d2d2d"') && favicon.includes('fill="#ffffff"'));
});

test('the shared AppLogo component draws exactly the generated glyph', async () => {
	const source = await readFile(
		new URL('../src/lib/components/AppLogo.svelte', import.meta.url),
		'utf8'
	);
	// One source of truth: the component imports the spec the generator uses,
	// and never carries its own copy of the path data.
	assert.ok(source.includes("from '#lib/state/app-icon-spec.ts'"), 'AppLogo import');
	assert.ok(source.includes('d={APP_GLYPH_PATH}'), 'AppLogo path');
	assert.ok(source.includes('stroke-width={APP_GLYPH_STROKE}'), 'AppLogo stroke');
	assert.ok(source.includes('rx={APP_TILE_RADIUS}'), 'AppLogo tile radius');
	assert.ok(source.includes('var(--accent)'), 'AppLogo tile uses the accent token');
	assert.ok(!source.includes(APP_GLYPH_PATH), 'AppLogo hardcodes a second glyph copy');
	const nav = await readFile(new URL('../src/lib/components/AppNav.svelte', import.meta.url), 'utf8');
	assert.ok(nav.includes("from './AppLogo.svelte'"), 'sidebar imports AppLogo');
	assert.ok(nav.includes('<AppLogo'), 'sidebar renders AppLogo');
});

test('every generated SVG is the glyph on an opaque tile in its palette colours', async () => {
	for (const name of PALETTE_NAMES) {
		for (const slot of SLOTS) {
			const [, , , , , , , accent, , accentInk] = PALETTES[name][slot];
			for (const file of [`favicon-${name}-${slot}.svg`, `icon-${name}-${slot}.svg`]) {
				const svg = await readFile(new URL(`../static/icons/${file}`, import.meta.url), 'utf8');
				assert.ok(svg.includes(`<rect width="512" height="512" rx="112" fill="${accent}"`), file);
				assert.ok(svg.includes(`d="${APP_GLYPH_PATH}" fill="${accentInk}" stroke="${accentInk}"`), file);
				assert.ok(svg.includes(`stroke-width="${APP_GLYPH_STROKE}"`), file);
				// No hairlines, no gradients: it must survive 16 px.
				assert.ok(!/Gradient|opacity|fill="none"/.test(svg), `${file} has a soft detail`);
				assert.ok(APP_GLYPH_STROKE >= 8);
			}
		}
	}
});

test('the glyph is centred, bold and inside the tile in every colourway at 512 px', async () => {
	for (const name of PALETTE_NAMES) {
		for (const slot of SLOTS) {
			const [, , , , , , , accent, , accentInk] = PALETTES[name][slot];
			const tile = rgb(accent);
			const ink = rgb(accentInk);
			const png = await loadPng(`icons/icon-${name}-${slot}-512.png`);
			const box = inkBox(png, tile, ink, 0.5);
			const width = box.maxX - box.minX + 1;
			const height = box.maxY - box.minY + 1;
			const label = `${name}/${slot}`;
			assert.ok(width / 512 >= 0.58 && width / 512 <= 0.72, `${label} glyph width ${width}`);
			assert.ok(height / 512 >= 0.58 && height / 512 <= 0.72, `${label} glyph height ${height}`);
			// Bounding box is centred within 3% of the tile on both axes.
			assert.ok(Math.abs((box.minX + box.maxX) / 2 - 255.5) <= 15, `${label} off-centre in x`);
			assert.ok(Math.abs((box.minY + box.maxY) / 2 - 255.5) <= 15, `${label} off-centre in y`);
			// Every side keeps at least 10% of the tile as margin.
			assert.ok(box.minX >= 51 && box.minY >= 51, `${label} margin top/left`);
			assert.ok(511 - box.maxX >= 51 && 511 - box.maxY >= 51, `${label} margin right/bottom`);
			// The rendered pixels agree with the 3:1 contrast contract.
			assert.ok(contrast(accent, accentInk) >= 3);
		}
	}
});

test('maskable icons keep the whole glyph inside the 80% safe circle and fill the square', async () => {
	for (const name of PALETTE_NAMES) {
		for (const slot of SLOTS) {
			const [, , , , , , , accent, , accentInk] = PALETTES[name][slot];
			const tile = rgb(accent);
			const ink = rgb(accentInk);
			const png = await loadPng(`icons/icon-${name}-${slot}-maskable-512.png`);
			const label = `${name}/${slot}`;
			for (const [x, y] of [
				[0, 0],
				[511, 0],
				[0, 511],
				[511, 511]
			]) {
				const at = (y * 512 + x) * 4;
				assert.equal(png.data[at + 3], 255, `${label} maskable corner must be opaque`);
				assert.deepEqual(Array.from(png.data.subarray(at, at + 3)), tile, `${label} corner colour`);
			}
			const box = inkBox(png, tile, ink, 0.2);
			assert.ok(box.count > 8000, `${label} maskable glyph is missing (${box.count} px)`);
			assert.ok(
				box.farthest <= 0.4 * 512,
				`${label} glyph reaches ${box.farthest.toFixed(1)} px from the centre; the safe circle is ${0.4 * 512}`
			);
		}
	}
});

test('Apple touch icons are opaque and keep the glyph well inside the tile', async () => {
	for (const name of PALETTE_NAMES) {
		for (const slot of SLOTS) {
			// The touch icon deliberately does not use the palette accent pair:
			// iOS derives Dark/Tinted/Clear from the single image's luminance,
			// so it uses the dark-tile/bright-glyph APPLE_TOUCH_ICONS pair.
			const { tile, glyph } = APPLE_TOUCH_ICONS[name][slot];
			const png = await loadPng(`icons/apple-touch-icon-${name}-${slot}.png`);
			for (let i = 3; i < png.data.length; i += 4) {
				if (png.data[i] !== 255) assert.fail(`${name}/${slot} apple icon has transparency`);
			}
			const box = inkBox(png, rgb(tile), rgb(glyph), 0.5);
			assert.ok(box.minX >= 18 && box.minY >= 18, `${name}/${slot} apple icon margin`);
			assert.ok(179 - box.maxX >= 18 && 179 - box.maxY >= 18, `${name}/${slot} apple icon margin`);
		}
	}
});

/** Relative luminance of one sRGB pixel (WCAG linearisation). */
function pixelLuminance(r: number, g: number, b: number): number {
	const linear = (value: number) =>
		value <= 0.04045 ? value / 12.92 : ((value + 0.055) / 1.055) ** 2.4;
	return 0.2126 * linear(r / 255) + 0.7152 * linear(g / 255) + 0.0722 * linear(b / 255);
}

test('Apple touch icons keep iOS Dark, Tinted and Clear derivations legible', async () => {
	// The thresholds are contractual literals, not whatever the spec says:
	// loosening the spec constants must fail here, not silently pass.
	assert.equal(APPLE_TOUCH_TILE_MAX_LUMINANCE, 0.18);
	assert.equal(APPLE_TOUCH_GLYPH_MIN_LUMINANCE, 0.85);
	assert.equal(APPLE_TOUCH_MIN_CONTRAST, 7);
	assert.equal(APPLE_TOUCH_TINTED_MIN_LUMINANCE_DELTA, 0.6);

	// A Home Screen web clip carries one touch icon; iOS ignores per-appearance
	// variants for it and derives Dark (a dimmed rendering) and Tinted/Clear
	// (a grayscale luminance map: bright pixels become the foreground, dark
	// pixels the dark glass). Simulate exactly that from the PNG pixels.
	// Core pixels (share ~0 or ~1 between the measured tile and glyph colours)
	// carry each derivation; antialiased edge pixels are the transition.
	const cases: Array<{ label: string; file: string; tile: string; glyph: string }> = [];
	for (const name of PALETTE_NAMES) {
		for (const slot of SLOTS) {
			cases.push({
				label: `${name}/${slot}`,
				file: `icons/apple-touch-icon-${name}-${slot}.png`,
				tile: APPLE_TOUCH_ICONS[name][slot].tile,
				glyph: APPLE_TOUCH_ICONS[name][slot].glyph
			});
		}
	}
	// The document default is the Mono day touch icon (black tile, white
	// glyph): what an unconfigured install gets in either system mode.
	cases.push({
		label: 'default (mono-day)',
		file: 'icons/apple-touch-icon.png',
		tile: APPLE_TOUCH_ICONS.mono.day.tile,
		glyph: APPLE_TOUCH_ICONS.mono.day.glyph
	});

	for (const { label, file, tile, glyph } of cases) {
		// Spec colours first: polarity, luminance bounds and contrast.
		const tileLum = luminance(tile);
		const glyphLum = luminance(glyph);
		assert.ok(tileLum <= APPLE_TOUCH_TILE_MAX_LUMINANCE, `${label} tile ${tile} luminance ${tileLum}`);
		assert.ok(glyphLum >= APPLE_TOUCH_GLYPH_MIN_LUMINANCE, `${label} glyph ${glyph} luminance ${glyphLum}`);
		assert.ok(glyphLum > tileLum, `${label} glyph must be brighter than its tile (iOS polarity)`);
		assert.ok(contrast(tile, glyph) >= APPLE_TOUCH_MIN_CONTRAST, `${label} spec contrast`);

		const png = await loadPng(file);
		assert.deepEqual({ width: png.width, height: png.height }, { width: 180, height: 180 }, label);
		const tileRgb = rgb(tile);
		const glyphRgb = rgb(glyph);
		// Full-bleed square: every corner is the opaque tile colour, because
		// iOS applies the corner mask itself (no baked rounding, no alpha).
		for (const [x, y] of [
			[0, 0],
			[179, 0],
			[0, 179],
			[179, 179]
		]) {
			const at = (y * png.width + x) * 4;
			assert.equal(png.data[at + 3], 255, `${label} corner alpha`);
			assert.deepEqual(Array.from(png.data.subarray(at, at + 3)), tileRgb, `${label} corner`);
		}

		let tileSum = 0;
		let tileCount = 0;
		let glyphSum = 0;
		let glyphCount = 0;
		for (let y = 0; y < png.height; y++) {
			for (let x = 0; x < png.width; x++) {
				const at = (y * png.width + x) * 4;
				assert.equal(png.data[at + 3], 255, `${label} alpha at ${x},${y}`);
				const share = inkShare(png, tileRgb, glyphRgb, x, y);
				if (share === null) assert.fail(`${label} transparent pixel at ${x},${y}`);
				const lum = pixelLuminance(png.data[at], png.data[at + 1], png.data[at + 2]);
				if (share >= 0.99) {
					glyphSum += lum;
					glyphCount++;
				} else if (share <= 0.01) {
					tileSum += lum;
					tileCount++;
				}
			}
		}
		assert.ok(tileCount > 1000 && glyphCount > 1000, `${label} core pixels`);
		const measuredTile = tileSum / tileCount;
		const measuredGlyph = glyphSum / glyphCount;
		// Rendered pixels must be the spec colours (no generator drift).
		assert.ok(Math.abs(measuredTile - tileLum) < 0.01, `${label} rendered tile luminance`);
		assert.ok(Math.abs(measuredGlyph - glyphLum) < 0.01, `${label} rendered glyph luminance`);
		assert.ok(measuredTile <= 0.18, `${label} rendered tile luminance ${measuredTile}`);
		assert.ok(measuredGlyph >= 0.85, `${label} rendered glyph luminance ${measuredGlyph}`);

		// Light: as-is.
		const light = (measuredGlyph + 0.05) / (measuredTile + 0.05);
		assert.ok(light >= 7, `${label} Light contrast ${light.toFixed(2)}:1`);
		// Dark: iOS-style dim — multiply each luminance by ~0.75.
		const dark = (measuredGlyph * 0.75 + 0.05) / (measuredTile * 0.75 + 0.05);
		assert.ok(dark >= 7, `${label} Dark-simulated contrast ${dark.toFixed(2)}:1`);
		// Tinted: grayscale luminance map over black glass. The map preserves
		// the glyph/tile luminance delta, so the tinted foreground (glyph) and
		// background (tile) differ by exactly that delta.
		// Clear: white-ish glass keys off the same luminance map, so the same
		// foreground/background delta governs it.
		const delta = measuredGlyph - measuredTile;
		assert.ok(delta >= 0.6, `${label} Tinted/Clear luminance delta ${delta.toFixed(3)}`);

		// Geometry inside the iOS safe area: 55–70% of the width, centred
		// within ±1% of the tile on both axes.
		const box = inkBox(png, tileRgb, glyphRgb, 0.5);
		const boxWidth = box.maxX - box.minX + 1;
		const boxHeight = box.maxY - box.minY + 1;
		assert.ok(boxWidth / 180 >= 0.55 && boxWidth / 180 <= 0.7, `${label} glyph width ${boxWidth}`);
		assert.ok(boxHeight / 180 >= 0.55 && boxHeight / 180 <= 0.7, `${label} glyph height ${boxHeight}`);
		const centreX = (box.minX + box.maxX) / 2;
		const centreY = (box.minY + box.maxY) / 2;
		assert.ok(Math.abs(centreX - 89.5) / 180 <= 0.01, `${label} glyph centre x ${centreX}`);
		assert.ok(Math.abs(centreY - 89.5) / 180 <= 0.01, `${label} glyph centre y ${centreY}`);
	}
});

test('palette-less default assets are the Mono family in both modes', async () => {
	// Contractual literals: the defaults are Mono, artwork from the day slot
	// (black tile, white glyph — one mark that reads in either mode and on
	// light or dark browser tabs), manifest canvas from the night slot (the
	// document boots dark). The generator must consume the same constants.
	assert.equal(DEFAULT_ICON_PALETTE, 'mono');
	assert.equal(DEFAULT_ICON_ARTWORK_SLOT, 'day');
	assert.equal(DEFAULT_ICON_MANIFEST_SLOT, 'night');
	const generator = await readFile(new URL('../scripts/build-icons.mjs', import.meta.url), 'utf8');
	for (const name of ['DEFAULT_ICON_PALETTE', 'DEFAULT_ICON_ARTWORK_SLOT', 'DEFAULT_ICON_MANIFEST_SLOT']) {
		assert.ok(generator.includes(name), `generator uses ${name}`);
	}

	// Artwork defaults are decoded-pixel copies of the Mono day variants.
	const pngPairs: Array<[string, string]> = [
		['favicon-16.png', 'icons/favicon-mono-day-16.png'],
		['favicon-32.png', 'icons/favicon-mono-day-32.png'],
		['icons/icon-192.png', 'icons/icon-mono-day-192.png'],
		['icons/icon-512.png', 'icons/icon-mono-day-512.png'],
		['icons/icon-maskable-512.png', 'icons/icon-mono-day-maskable-512.png'],
		['icons/apple-touch-icon.png', 'icons/apple-touch-icon-mono-day.png']
	];
	for (const [def, variant] of pngPairs) {
		const a = await loadPng(def);
		const b = await loadPng(variant);
		assert.deepEqual({ width: a.width, height: a.height }, { width: b.width, height: b.height }, def);
		assert.deepEqual(a.data, b.data, `${def} must equal ${variant} pixel-for-pixel`);
	}
	for (const [def, variant] of [
		['favicon.svg', 'icons/favicon-mono-day.svg'],
		['icons/icon.svg', 'icons/icon-mono-day.svg']
	] as Array<[string, string]>) {
		assert.equal(
			await readFile(new URL(`../static/${def}`, import.meta.url), 'utf8'),
			await readFile(new URL(`../static/${variant}`, import.meta.url), 'utf8'),
			def
		);
	}
	// The default .ico carries the same frames as the Mono day .ico.
	const icoFrames = async (path: string) => {
		const buf = await readFile(new URL(`../static/${path}`, import.meta.url));
		const frames: Png[] = [];
		for (let i = 0; i < buf.readUInt16LE(4); i++) {
			const offset = buf.readUInt32LE(6 + i * 16 + 12);
			const size = buf.readUInt32LE(6 + i * 16 + 8);
			frames.push(decodePng(buf.subarray(offset, offset + size)));
		}
		return frames;
	};
	const defaultFrames = await icoFrames('favicon.ico');
	const monoFrames = await icoFrames('icons/favicon-mono-day.ico');
	assert.equal(defaultFrames.length, monoFrames.length);
	defaultFrames.forEach((frame, i) => assert.deepEqual(frame.data, monoFrames[i].data, `ico frame ${i}`));

	// The Mono day artwork pair is the black tile / white glyph, at the same
	// contrast the icon contract already requires (no threshold change).
	assert.ok(contrast('#2d2d2d', '#ffffff') >= 7);
	const faviconSvg = await readFile(new URL('../static/favicon.svg', import.meta.url), 'utf8');
	assert.ok(faviconSvg.includes('fill="#2d2d2d"') && faviconSvg.includes('fill="#ffffff"'));
	assert.ok(!faviconSvg.includes('#bce5cf'), 'default favicon must not be the old Classic mint');

	// The palette-less manifest is the Mono night manifest byte-for-byte:
	// Mono canvas colours, Music name.
	const manifestText = await readFile(new URL('../static/manifest.webmanifest', import.meta.url), 'utf8');
	assert.equal(
		manifestText,
		await readFile(new URL('../static/manifests/mono-night.webmanifest', import.meta.url), 'utf8')
	);
	const manifest = JSON.parse(manifestText);
	assert.equal(manifest.name, 'Buzz');
	assert.equal(manifest.background_color, PALETTES.mono.night[0]);
	assert.equal(manifest.theme_color, PALETTES.mono.night[0]);
	assert.equal(manifest.background_color, '#141414');

	// First paint with no cached palette: app.html defaults to Mono with the Mono boot colours and dark meta.
	const html = await readFile(new URL('../src/app.html', import.meta.url), 'utf8');
	assert.ok(html.includes("let palette = 'mono';"), 'boot default palette');
	assert.ok(html.includes('<meta name="theme-color" content="#141414" />'), 'default theme-color');
	assert.ok(html.includes('--boot-bg: #141414;'), 'dark boot default');
	assert.ok(html.includes('--boot-accent: #ededed;'), 'dark boot default accent');
	assert.ok(html.includes('--boot-bg: #f4f4f4;'), 'light boot default');
	assert.ok(html.includes('--boot-accent: #2d2d2d;'), 'light boot default accent');
});

test('the 16 px and 32 px favicons still read as a bold glyph', async () => {
	for (const name of PALETTE_NAMES) {
		for (const slot of SLOTS) {
			const [, , , , , , , accent, , accentInk] = PALETTES[name][slot];
			for (const size of [16, 32] as const) {
				const png = await loadPng(`icons/favicon-${name}-${slot}-${size}.png`);
				const tile = rgb(accent);
				const ink = rgb(accentInk);
				const box = inkBox(png, tile, ink, 0.5);
				let weight = 0;
				let tilePixels = 0;
				for (let y = 0; y < size; y++) {
					for (let x = 0; x < size; x++) {
						const share = inkShare(png, tile, ink, x, y);
						if (share === null) continue;
						tilePixels++;
						weight += share;
					}
				}
				const label = `${name}/${slot} ${size}px`;
				const coverage = weight / tilePixels;
				assert.ok(coverage >= 0.2 && coverage <= 0.45, `${label} ink coverage ${coverage.toFixed(2)}`);
				assert.ok(box.maxX - box.minX + 1 >= size * 0.5, `${label} glyph is too narrow`);
				assert.ok(box.maxY - box.minY + 1 >= size * 0.5, `${label} glyph is too short`);
				assert.ok(Math.abs((box.minX + box.maxX) / 2 - (size - 1) / 2) <= size * 0.06 + 0.5, `${label} x`);
				assert.ok(Math.abs((box.minY + box.maxY) / 2 - (size - 1) / 2) <= size * 0.06 + 0.5, `${label} y`);
			}
		}
	}
});

test('splash composition constants agree between spec, generator and boot shell', async () => {
	const html = await readFile(new URL('../src/app.html', import.meta.url), 'utf8');
	const generator = await readFile(new URL('../scripts/build-icons.mjs', import.meta.url), 'utf8');
	const pct = (ratio: number) => `${Math.round(ratio * 100)}%`;
	// Tile size: share of the short edge (vmin), capped in CSS px.
	const tileDecl = html.match(/--splash-tile: min\((\d+)vmin, (\d+)px\)/);
	assert.ok(tileDecl, 'boot shell splash tile declaration');
	assert.equal(Number(tileDecl[1]) / 100, SPLASH_LOGO_SHARE_OF_SHORT_EDGE);
	assert.equal(Number(tileDecl[2]), SPLASH_LOGO_MAX_CSS_PX);
	// Tile centre above the optical centre.
	assert.ok(html.includes(`top: calc(${pct(SPLASH_LOGO_CENTER_Y)} - var(--splash-tile) * 0.5)`), 'tile centre');
	assert.ok(html.includes(`gap: calc(var(--splash-tile) * ${SPLASH_WORDMARK_GAP_RATIO})`), 'wordmark gap');
	assert.ok(html.includes(`font-size: calc(var(--splash-tile) * ${SPLASH_WORDMARK_RATIO})`), 'wordmark size');
	// Timing copies.
	assert.ok(html.includes(`}, ${SPLASH_LOADING_DELAY_MS});`), 'loading delay');
	assert.ok(html.includes(`}, ${SPLASH_MAX_WAIT_MS});`), 'max wait');
	assert.ok(html.includes(`${SPLASH_MIN_DISPLAY_MS} - (performance.now()`), 'min display');
	assert.ok(html.includes(`? 0 : ${SPLASH_FADE_MS}`), 'fade');
	// The generator no longer draws a launch image.
	for (const name of [
		'SPLASH_LOGO_SHARE_OF_SHORT_EDGE',
		'SPLASH_LOGO_MAX_CSS_PX',
		'SPLASH_LOGO_CENTER_Y',
		'SPLASH_WORDMARK_GAP_RATIO',
		'SPLASH_WORDMARK_RATIO'
	]) {
		assert.ok(!generator.includes(name), `generator no longer draws the launch image: ${name}`);
	}
	// The composition is flat in both copies: no vignette, gradient or tile
	// shadow anywhere, so the boot shell and the quantised launch PNGs paint
	// the identical pixels and the PNGs stay inside the size budget.
	assert.ok(!generator.includes('SPLASH_VIGNETTE_STOP'), 'generator vignette constant');
	assert.ok(!generator.includes('SPLASH_SHADOW_ALPHA'), 'generator shadow constant');
	assert.ok(!generator.includes('radial-gradient'), 'generator gradient');
	assert.ok(!html.includes('radial-gradient'), 'boot shell gradient');
	assert.ok(!html.includes('--boot-vignette'), 'boot shell vignette token');
	assert.ok(!html.includes('--boot-shadow'), 'boot shell shadow token');
	assert.ok(
		html.includes(
			'html[data-music-splash] #music-boot {\n\t\t\t\tdisplay: block;\n\t\t\t\tpadding: 0;\n\t\t\t\tbackground: var(--boot-bg, #141414);\n\t\t\t}'
		),
		'boot shell splash is the flat canvas'
	);
	// One splash on every surface, and no OS launch image to swap with it.
	assert.ok(html.includes("root.dataset.musicSplash = 'true'"), 'splash everywhere');
	assert.ok(!html.includes('apple-touch-startup-image'), 'no startup-image links');
	assert.ok(!html.includes('STARTUP_DEVICES'), 'no startup device table');
	assert.ok(!html.includes('display-mode: standalone'), 'no standalone-only splash');
	const icons = await readFile(new URL('../src/lib/state/app-icons.ts', import.meta.url), 'utf8');
	assert.ok(!icons.includes('startup'), 'runtime keeps no startup links');
	await assert.rejects(
		readdir(new URL('../static/splash/', import.meta.url)),
		'no launch image files ship'
	);
});

test('boot shell palette tokens are identical to the theme palettes for every variant', async () => {
	const html = await readFile(new URL('../src/app.html', import.meta.url), 'utf8');
	for (const name of PALETTE_NAMES) {
		for (const slot of SLOTS) {
			const boot = paletteColors(name, slot);
			for (const token of [boot.bg, boot.ink, boot.accent, boot.accentInk]) {
				assert.ok(html.includes(token.toLowerCase()), `${name}/${slot} boot token ${token}`);
			}
		}
	}
});

test('boot handoff freezes breathing, holds a soft cap, and FLIPs one mark into sign-in', async () => {
	const html = await readFile(new URL('../src/app.html', import.meta.url), 'utf8');
	// Breathing freezes on leave so the handoff size is the launch size.
	assert.ok(
		html.includes('#music-boot.music-boot--leaving .music-boot__mark'),
		'leaving freeze rule'
	);
	assert.ok(html.includes('html.music-signin-entering'), 'sign-in entering fade');
	// Soft 4s cap: reveal only once a ready signal exists, never onto blank.
	assert.ok(
		html.includes('if (!projectionPreparing && shellReady && (homeReady || screenReady)) revealNow();'),
		'soft cap gate'
	);
	// FLIP: the sign-in mark starts at the splash tile rect, splash tile hides.
	assert.ok(html.includes('[data-signin-mark]'), 'FLIP target selector');
	assert.ok(html.includes("bootMark.style.visibility = 'hidden'"), 'splash tile hides');
	assert.ok(html.includes('transform 280ms cubic-bezier(0.22, 1, 0.36, 1)'), 'FLIP glide');
	// The sign-in page carries the FLIP target and no server line / mode pill.
	const setup = await readFile(
		new URL('../src/routes/setup/+page.svelte', import.meta.url),
		'utf8'
	);
	assert.ok(setup.includes('data-signin-mark'), 'setup mark is the FLIP target');
	assert.ok(!setup.includes('Server:'), 'no server line on the sign-in page');
	assert.ok(!setup.includes('class="modes"'), 'no mode pill on the sign-in page');
	assert.ok(!setup.includes('serverName'), 'no server-name derived value');
});

test('the versioned iOS re-add banner is wired through the icon spec and Settings', async () => {
	assert.ok(Number.isInteger(ICON_VERSION) && ICON_VERSION > 0);
	assert.equal(ICON_VERSION_STORAGE_KEY, 'music.iconVersion');
	const settings = await readFile(
		new URL('../src/routes/settings/+page.svelte', import.meta.url),
		'utf8'
	);
	assert.ok(settings.includes('ICON_VERSION_STORAGE_KEY'), 'settings reads the banner key');
	assert.ok(
		settings.includes(
			'Remove and re-add the app to your Home Screen to drop its old launch screen.'
		),
		'settings banner copy'
	);
	const theme = await readFile(
		new URL('../src/lib/state/theme.svelte.ts', import.meta.url),
		'utf8'
	);
	assert.ok(theme.includes("document.getElementById('music-boot')"), 'theme syncs boot tokens');
	assert.ok(theme.includes('paletteColors(this.palettes[slot], slot)'), 'boot token source');
});

test('every .ico carries 16, 32 and 48 px PNG frames', async () => {
	const files = ['favicon.ico'];
	for (const name of PALETTE_NAMES) for (const slot of SLOTS) files.push(`icons/favicon-${name}-${slot}.ico`);
	for (const file of files) {
		const ico = await readFile(new URL(`../static/${file}`, import.meta.url));
		assert.equal(ico.readUInt16LE(0), 0, file);
		assert.equal(ico.readUInt16LE(2), 1, file);
		assert.equal(ico.readUInt16LE(4), 3, file);
		assert.deepEqual([0, 1, 2].map((index) => ico[6 + index * 16]), [16, 32, 48], file);
	}
});
