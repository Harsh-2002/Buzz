import type { AppearancePalettes, PaletteSlot } from './theme-palettes.ts';

export type ResolvedTheme = 'light' | 'dark';

const ICON_LINKS = {
	svg: 'link[data-music-icon="svg"]',
	png32: 'link[data-music-icon="png32"]',
	png16: 'link[data-music-icon="png16"]',
	ico: 'link[data-music-icon="ico"]'
} as const;

const APPLE_LINK = 'link[data-music-apple-icon]';
const MANIFEST_LINK = 'link[data-music-manifest]';
function slotFor(resolved: ResolvedTheme): PaletteSlot {
	return resolved === 'dark' ? 'night' : 'day';
}

function setHref(selector: string, href: string): void {
	const link = document.querySelector<HTMLLinkElement>(selector);
	if (link && link.getAttribute('href') !== href) link.setAttribute('href', href);
}

/**
 * Keep the browser-tab icon, Apple touch icon and manifest
 * links aligned with the palette pair and the effective light/dark mode.
 * Called from the theme store after every appearance change, including the
 * System-mode media-query flip.
 */
export function applyThemeAssets(
	palettes: AppearancePalettes,
	resolved: ResolvedTheme
): void {
	if (typeof document === 'undefined') return;
	const slot = slotFor(resolved);
	const palette = palettes[slot];

	setHref(ICON_LINKS.svg, `/icons/favicon-${palette}-${slot}.svg`);
	setHref(ICON_LINKS.png32, `/icons/favicon-${palette}-${slot}-32.png`);
	setHref(ICON_LINKS.png16, `/icons/favicon-${palette}-${slot}-16.png`);
	setHref(ICON_LINKS.ico, `/icons/favicon-${palette}-${slot}.ico`);
	setHref(APPLE_LINK, `/icons/apple-touch-icon-${palette}-${slot}.png`);
	setHref(MANIFEST_LINK, `/manifests/${palette}-${slot}.webmanifest`);
}
