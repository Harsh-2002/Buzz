export type PaletteName = 'classic' | 'mono' | 'ocean' | 'lilac';
export type PaletteSlot = 'day' | 'night';
export type AppearancePalettes = Record<PaletteSlot, PaletteName>;
type ColorRoles = readonly [
	canvas: string, ink: string, muted: string, faint: string, surface: string,
	hover: string, raised: string, accent: string, accentHover: string, accentInk: string
];

export const PALETTE_ROLES = [
	'bg', 'ink', 'muted', 'faint', 'surface', 'surface-hover', 'surface-raised',
	'accent', 'accent-hover', 'accent-ink'
] as const;

// Mono is first and the default: every token is an exact neutral grey
// (R=G=B), so no control, focus ring, selected tint, or like can read green.
// Classic stays available as an explicit choice.
export const PALETTES: Record<PaletteName, { name: string; day: ColorRoles; night: ColorRoles }> = {
	mono: {
		name: 'Mono (default)',
		day: ['#f4f4f4', '#191919', '#525252', '#5c5c5c', '#e8e8e8', '#dedede', '#ffffff', '#2d2d2d', '#161616', '#ffffff'],
		night: ['#141414', '#f5f5f5', '#b8b8b8', '#a1a1a1', '#232323', '#323232', '#2b2b2b', '#ededed', '#ffffff', '#202020']
	},
	classic: {
		name: 'Classic',
		day: ['#f3f1e9', '#1b231f', '#57625c', '#5c6761', '#e8e5da', '#dedacd', '#fbfaf5', '#2f6a4f', '#265740', '#f8f6ee'],
		night: ['#151a18', '#f4f3ee', '#b2b4af', '#989d98', '#252b28', '#343c37', '#2d3430', '#bce5cf', '#d9f2e4', '#142c20']
	},
	ocean: {
		name: 'Ocean',
		day: ['#edf4f7', '#142630', '#425e6b', '#4a626f', '#dceaf0', '#d2e1e8', '#f8fcfd', '#245877', '#174664', '#f8fcff'],
		night: ['#101c25', '#edf6fa', '#a8c2cd', '#91abb8', '#1d2b36', '#2b3c48', '#243541', '#a5d5f1', '#c8e9fa', '#152b3b']
	},
	lilac: {
		name: 'Lilac',
		day: ['#f4eff8', '#281e32', '#5d506a', '#645671', '#ebe2f0', '#e1d6e9', '#fcf8ff', '#65447f', '#543469', '#fff9ff'],
		night: ['#1b1623', '#f6eff9', '#c4b4ce', '#ac9bb8', '#2b2235', '#3b3048', '#342941', '#dac2f0', '#ebd7fc', '#32223f']
	}
};

export const PALETTE_NAMES = Object.keys(PALETTES) as PaletteName[];
export const DEFAULT_PALETTES: AppearancePalettes = { day: 'mono', night: 'mono' };

export type PaletteColors = {
	bg: string;
	ink: string;
	muted: string;
	line: string;
	accent: string;
	accentHover: string;
	accentInk: string;
};

/**
 * The token subset the boot shell and generated app icons need. Keeping the
 * line rule here means the pre-hydration splash and the live theme cannot
 * disagree about a palette's ink colour.
 */
export function paletteColors(name: PaletteName, slot: PaletteSlot): PaletteColors {
	const roles = PALETTES[name][slot];
	return {
		bg: roles[0],
		ink: roles[1],
		muted: roles[2],
		line: `${roles[1]}24`,
		accent: roles[7],
		accentHover: roles[8],
		accentInk: roles[9]
	};
}

export function validPalettes(value: unknown): value is AppearancePalettes {
	if (!value || typeof value !== 'object') return false;
	const { day, night } = value as Partial<AppearancePalettes>;
	return day !== undefined && night !== undefined &&
		PALETTE_NAMES.includes(day) && PALETTE_NAMES.includes(night);
}
