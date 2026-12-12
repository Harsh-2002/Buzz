/**
 * Profile (display) name rules. The server decides (docs/API.md, "Profile
 * name"); this mirrors them so a bad name gets a message without a round trip
 * and so the stored form can be previewed. Keep it in step with
 * backend/internal/api/profile.go and fixtures/app/profile.mjs.
 */

export const MAX_PROFILE_NAME = 40;
export const PROFILE_NAME_INVALID =
	'Use letters, numbers, symbols or emoji, without hidden or control characters.';
export const PROFILE_NAME_TOO_LONG = 'Use 40 characters or fewer.';

const MAX_MARKS = 3;
const BLANK_GLYPHS = new Set([0x034f, 0x115f, 0x1160, 0x17b4, 0x17b5, 0x2800, 0x3164, 0xffa0]);
const REFUSED = /^[\p{Cc}\p{Cf}\p{Zl}\p{Zp}\p{Cs}\p{Co}\p{Cn}]$/u;
const VARIATION_SELECTOR = /^\p{Variation_Selector}$/u;
const OTHER_IGNORABLE = /^[͏ᅟᅠ឴឵᠋-᠏ㅤﾠ]$/u;
const MARK = /^\p{M}$/u;
const WHITE_SPACE = /\p{White_Space}+/u;

export type CleanedProfileName = { name: string; problem?: undefined } | { name?: undefined; problem: string };

function runeAllowed(char: string): boolean {
	const code = char.codePointAt(0) ?? 0;
	if (code === 0xfe0e || code === 0xfe0f) return true;
	if (BLANK_GLYPHS.has(code) || REFUSED.test(char)) return false;
	return !(VARIATION_SELECTOR.test(char) || OTHER_IGNORABLE.test(char));
}

/** The stored form of `raw`: `{ name }` (empty string clears) or `{ problem }`. */
export function cleanProfileName(raw: string): CleanedProfileName {
	if (raw.length > 4 * MAX_PROFILE_NAME * 4 || !raw.isWellFormed()) {
		return { problem: PROFILE_NAME_INVALID };
	}
	const normalized = raw.normalize('NFC');
	for (const char of normalized) {
		if (!runeAllowed(char)) return { problem: PROFILE_NAME_INVALID };
	}
	const name = normalized.split(WHITE_SPACE).filter(Boolean).join(' ');
	if (name === '') return { name: '' };
	if ([...name].length > MAX_PROFILE_NAME) return { problem: PROFILE_NAME_TOO_LONG };
	let base = '';
	let marks = 0;
	for (const char of name) {
		if (char === ' ') {
			base = ' ';
			marks = 0;
		} else if (MARK.test(char)) {
			if (base === '' || base === ' ') return { problem: PROFILE_NAME_INVALID };
			marks += 1;
			if (marks > MAX_MARKS) return { problem: PROFILE_NAME_INVALID };
		} else {
			base = char;
			marks = 0;
		}
	}
	return { name };
}

/** First letter-like character of `name`, upper-cased, for an avatar. */
export function nameInitial(name: string): string {
	for (const char of name.trim()) {
		if (/[\p{L}\p{N}\p{Extended_Pictographic}]/u.test(char)) return char.toLocaleUpperCase();
	}
	return [...name.trim()][0]?.toLocaleUpperCase() ?? '?';
}
