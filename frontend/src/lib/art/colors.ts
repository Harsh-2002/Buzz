const FALLBACK_PALETTES: ReadonlyArray<readonly [string, string, string]> = [
	['#ffa68f', '#7c5cd6', '#150f2b'],
	['#f2c66d', '#2a7f76', '#0d1c1b'],
	['#a8c8e8', '#d16372', '#1b1730'],
	['#f4dfb6', '#5468a8', '#11162b'],
	['#ffb27a', '#d35d6e', '#281426'],
	['#c4b5e6', '#3c4d7a', '#0c1020'],
	['#ffd27d', '#a05a3c', '#1e120d'],
	['#b7c6d9', '#3f6d78', '#10161c']
];

function hashString(value: string): number {
	let hash = 2166136261;
	for (let index = 0; index < value.length; index += 1) {
		hash ^= value.charCodeAt(index);
		hash = Math.imul(hash, 16777619);
	}
	return hash >>> 0;
}

export function artworkColors(id: string): readonly [string, string, string] {
	return FALLBACK_PALETTES[hashString(id || 'music') % FALLBACK_PALETTES.length];
}

export function artworkStyle(id: string): string {
	const [field, band, disc] = artworkColors(id);
	return `--art-a:${field};--art-b:${band};--art-c:${disc}`;
}
