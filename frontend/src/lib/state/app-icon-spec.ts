// Shared by the browser runtime (src/lib/state/app-icons.ts) and the offline
// asset generator (scripts/build-icons.mjs). Keep this file dependency-free and
// free of non-erasable TypeScript so Node can import it directly when building
// icons.

export const APP_NAME = 'Buzz';
export const APP_DESCRIPTION = 'Your personal music library.';

/**
 * The app mark: a pair of beamed eighth notes. One filled silhouette (beam,
 * both stems, both note heads) in a 512 box, drawn with a 13.4 round-joined
 * stroke in the same colour so the corners are softly rounded. Fill-only, no
 * hairlines: the 50-unit stems stay ~1.5 px at 16 px. The bounding box is
 * centred on (250, 258), about 6 units left of and 2 below the box centre, so
 * the heavy heads at the lower left balance the beam at the upper right.
 * scripts/build-icons.mjs, the boot shell in src/app.html, and the unit test
 * all read these numbers; the boot shell copies them verbatim because it
 * cannot import.
 */
export const APP_GLYPH_PATH =
	'M 159.9 143.8 L 410.8 94.6 L 410.8 320.9 L 354.8 320.9 L 354.8 177.3 L 215.9 204.5 L 215.9 370 L 159.9 370 Z M 213.6 347.8 C 222.9 373.4 203.1 404.1 169.4 416.3 C 135.7 428.6 100.8 417.8 91.5 392.2 C 82.2 366.7 102 336 135.7 323.7 C 169.4 311.4 204.3 322.2 213.6 347.8 Z M 408.5 298.6 C 417.8 324.2 398 354.9 364.3 367.2 C 330.6 379.4 295.7 368.6 286.4 343.1 C 277.1 317.5 296.9 286.8 330.6 274.5 C 364.3 262.3 399.2 273.1 408.5 298.6 Z';
export const APP_GLYPH_STROKE = 13.4;
/** Corner radius of the rounded-square tile, in the 512 box (~22%, like iOS). */
export const APP_TILE_RADIUS = 112;

/**
 * Apple touch icons (`apple-touch-icon-*.png`) are a deliberately different
 * colourway from the favicons and manifest icons.
 *
 * A web app added to an iPhone Home Screen gets exactly one touch icon: iOS
 * ignores `media` variants on `apple-touch-icon` links and does not use the
 * web-manifest icons for the Home Screen clip (the manifest is the
 * Android/desktop mechanism). There is no way to supply separate Light, Dark,
 * Tinted or Clear images for a web clip the way a native app can in an asset
 * catalogue. Instead iOS 18/26 derives those appearances from the single
 * image: Dark dims it, and Tinted/Clear render it as a luminance map (light
 * pixels become the bright tinted/glass foreground, dark pixels fall back to
 * the dark glass background). Apple documents the appearances and that "the
 * system automatically generates variants you don't provide"; for native
 * icons the tinted slot is a grayscale image whose brightness iOS uses to
 * apply the tint.
 *
 * Polarity is therefore mandatory, and the opposite of the night palette
 * accents would invert into a bright slab with a muddy hole on the Home
 * Screen (the failure seen on a real phone in iOS 26 Clear mode):
 *
 * - tile = a deep, saturated shade of the palette hue, dark in every variant
 *   (Day and Night differ only slightly): Classic deep green, Ocean deep
 *   blue, Lilac deep purple, Mono near-black grey. Relative luminance
 *   ≤ {@link APPLE_TOUCH_TILE_MAX_LUMINANCE} (ours are ≤ 0.065, which is what
 *   the ≥7:1 pairs below need);
 * - glyph = near-white tinted with the palette, relative luminance
 *   ≥ {@link APPLE_TOUCH_GLYPH_MIN_LUMINANCE};
 * - fully opaque, full-bleed square with no baked rounded corners — iOS
 *   applies its own corner mask, so the corners are the tile colour;
 * - glyph occupying roughly 62–66% of the tile width (the unit test allows
 *   55–70%), scaled about {@link APPLE_TOUCH_GLYPH_CENTRE_X} /
 *   {@link APPLE_TOUCH_GLYPH_CENTRE_Y} (the glyph bounding-box centre) so the
 *   rendered bbox is geometrically centred in the tile.
 *
 * Favicons, the SVG/PNG manifest icons, the maskable icon and the splash
 * tile keep the palette accent/accent-ink pair unchanged: they are never
 * put through the iOS luminance derivation, and their ≥3:1 glyph-on-tile
 * contrast already holds in both polarities.
 */
export const APPLE_TOUCH_ICONS = {
	classic: {
		day: { tile: '#1f5138', glyph: '#f2f8f0' },
		night: { tile: '#173f2c', glyph: '#eaf7ef' }
	},
	mono: {
		day: { tile: '#2d2d2d', glyph: '#ffffff' },
		night: { tile: '#161616', glyph: '#f5f5f4' }
	},
	ocean: {
		day: { tile: '#1d4a68', glyph: '#eef8ff' },
		night: { tile: '#163a56', glyph: '#eef6fe' }
	},
	lilac: {
		day: { tile: '#543469', glyph: '#fbf3ff' },
		night: { tile: '#432a57', glyph: '#faf0ff' }
	}
} as const;

export type AppleTouchPalette = keyof typeof APPLE_TOUCH_ICONS;
export type AppleTouchSlot = keyof (typeof APPLE_TOUCH_ICONS)[AppleTouchPalette];
export type AppleTouchColors = (typeof APPLE_TOUCH_ICONS)[AppleTouchPalette][AppleTouchSlot];

/** Scale of the glyph inside the full-bleed Apple icon (see above). */
export const APPLE_TOUCH_INSET = 0.98;
/** Glyph bounding-box centre in the 512 box; the Apple icon scales about it. */
export const APPLE_TOUCH_GLYPH_CENTRE_X = 250;
export const APPLE_TOUCH_GLYPH_CENTRE_Y = 258;
/** Contractual thresholds for the Apple touch icon, pinned by unit tests. */
export const APPLE_TOUCH_TILE_MAX_LUMINANCE = 0.18;
export const APPLE_TOUCH_GLYPH_MIN_LUMINANCE = 0.85;
export const APPLE_TOUCH_MIN_CONTRAST = 7;
/** Minimum glyph-minus-tile luminance delta after a Tinted/Clear mapping. */
export const APPLE_TOUCH_TINTED_MIN_LUMINANCE_DELTA = 0.6;

/**
 * Palette-less defaults: the assets served before any account palette is
 * known (`/favicon.svg`, `/icons/icon-*.png`, `/icons/apple-touch-icon.png`,
 * `/manifest.webmanifest`) and the boot script's no-cache palette in
 * app.html. The default family is Mono in both system modes.
 *
 * The artwork defaults are copies of the Mono *day* variant — near-black
 * tile `#2d2d2d` with a white glyph — because that one mark reads on light
 * and dark browser tabs and does not flip with the system appearance. (The
 * Mono day Apple touch icon is the same black tile with a white glyph, and
 * the Mono night touch icon is near-black too, so the Home Screen mark is
 * one consistent monochrome glyph in either mode.) The palette-less
 * manifest instead keeps the Mono *night* canvas: the document boots in
 * dark appearance, so its `background_color`/`theme_color` are the Mono
 * night `bg`. The eight user-chosen variants themselves are unchanged.
 */
export const DEFAULT_ICON_PALETTE = 'mono';
export const DEFAULT_ICON_ARTWORK_SLOT = 'day';
export const DEFAULT_ICON_MANIFEST_SLOT = 'night';

/**
 * The one splash, shared by the first-paint boot splash in src/app.html (every
 * browser tab, installed app and guest link) and the unit tests. There is no
 * separate OS launch image: a second layer would swap in front of this one. The
 * boot splash copies these numbers verbatim because it cannot import; a test
 * fails if the copies drift.
 *
 * The tile is a share of the short screen edge, capped so tablets and desktop
 * windows do not get an oversized mark. Its centre sits slightly above the
 * optical centre, and the wordmark ("Music", system font, semibold) hangs
 * below it. The composition is deliberately flat: palette canvas, tile and
 * wordmark, with no vignette, gradient or tile shadow.
 */
export const SPLASH_LOGO_SHARE_OF_SHORT_EDGE = 0.24;
export const SPLASH_LOGO_MAX_CSS_PX = 144;
export const SPLASH_LOGO_CENTER_Y = 0.44;
export const SPLASH_WORDMARK_GAP_RATIO = 0.22;
export const SPLASH_WORDMARK_RATIO = 0.3;
/** Boot-splash timing, in ms. */
export const SPLASH_MIN_DISPLAY_MS = 350;
export const SPLASH_MAX_WAIT_MS = 4000;
export const SPLASH_LOADING_DELAY_MS = 600;
export const SPLASH_FADE_MS = 180;

/**
 * Version of the installed Home Screen artwork. Bump it when it changes:
 * Settings → Appearance then shows the one-line re-add banner once per
 * version on iOS standalone installs, whose captured icon and launch image
 * cannot update in place. Version 3 removed the OS launch images, so an
 * existing install must be re-added to stop showing its old one.
 */
export const ICON_VERSION = 3;
export const ICON_VERSION_STORAGE_KEY = 'music.iconVersion';
