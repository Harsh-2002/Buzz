export const GUEST_NAME_MAX = 24;
const RESERVED_NAMES = new Set(['host', 'system']);

// Control and Unicode format characters (zero-width, bidi overrides, …).
const UNSAFE_NAME = /[\p{Cc}\p{Cf}\p{Zl}\p{Zp}<>]/u;

/** Mirrors the server's name rules so most mistakes never leave the device. */
export function normalizeGuestName(value: string): string {
	return value.normalize('NFC').replace(/\s+/gu, ' ').trim();
}

/** The reason a name will be refused, or '' when it is fine. The server decides. */
export function guestNameProblem(value: string): string {
	const name = normalizeGuestName(value);
	if (!name) return 'Enter a name.';
	if (Array.from(name).length > GUEST_NAME_MAX) {
		return `Use ${GUEST_NAME_MAX} characters or fewer.`;
	}
	if (UNSAFE_NAME.test(name)) return 'Use plain letters and numbers.';
	if (RESERVED_NAMES.has(name.toLowerCase())) return 'Pick a different name.';
	return '';
}

/**
 * First-strong isolate (FSI … PDI). A name a stranger typed, placed inside a
 * sentence, a tab title or an accessible name, must not reorder the text
 * around it. Visible markup uses <bdi>; text-only places use this.
 */
export function isolateName(name: string): string {
	return `${String.fromCharCode(0x2068)}${name}${String.fromCharCode(0x2069)}`;
}
