// Profile (display) name rules. This mirrors backend/internal/api/profile.go;
// docs/API.md "Profile name" is the contract and the fixture contract test
// holds both to the same matrix.

export const MAX_PROFILE_NAME = 40;
const MAX_MARKS = 3;
export const PROFILE_NAME_INVALID =
	'Use letters, numbers, symbols or emoji, without hidden or control characters.';
export const PROFILE_NAME_TOO_LONG = 'Use 40 characters or fewer.';

const BLANK_GLYPHS = new Set([0x034f, 0x115f, 0x1160, 0x17b4, 0x17b5, 0x2800, 0x3164, 0xffa0]);
const REFUSED = /^[\p{Cc}\p{Cf}\p{Zl}\p{Zp}\p{Cs}\p{Co}\p{Cn}]$/u;
const SPACE_SEPARATOR = /^\p{Zs}$/u;
const VARIATION_SELECTOR = /^\p{Variation_Selector}$/u;
const OTHER_IGNORABLE = /^[͏ᅟᅠ឴឵᠋-᠏ㅤﾠ]$/u;
const MARK = /^\p{M}$/u;
const WHITE_SPACE = /[\p{White_Space}]+/u;

function runeAllowed(char) {
	const code = char.codePointAt(0);
	if (code === 0xfe0e || code === 0xfe0f) return true;
	if (BLANK_GLYPHS.has(code) || REFUSED.test(char)) return false;
	if (VARIATION_SELECTOR.test(char) || OTHER_IGNORABLE.test(char)) return false;
	return true;
}

/**
 * Returns `{ name }` (empty string clears) or `{ problem }` with a safe message.
 */
export function cleanProfileName(raw) {
	if (typeof raw !== 'string' || raw.length > 4 * MAX_PROFILE_NAME * 4) {
		return { problem: PROFILE_NAME_INVALID };
	}
	// A lone surrogate cannot appear in valid UTF-8 text.
	if (!raw.isWellFormed()) return { problem: PROFILE_NAME_INVALID };
	const normalized = raw.normalize('NFC');
	for (const char of normalized) {
		if (!runeAllowed(char)) return { problem: PROFILE_NAME_INVALID };
	}
	const name = normalized
		.split(WHITE_SPACE)
		.filter(Boolean)
		.join(' ');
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

/** Fixture handler for GET/PUT /preferences/profile. */
export function createProfileFixture({ ensureMethod, fail, readJson, requireCsrf, writeJson }) {
	const byUser = new Map();
	const read = (userId) => byUser.get(userId) ?? { displayName: '', revision: 0 };
	const view = (state) => ({ displayName: state.displayName || null, revision: state.revision });

	async function handleProfile(req, res, session) {
		ensureMethod(req, ['GET', 'PUT']);
		if (req.method === 'PUT') {
			requireCsrf(req, session);
			const body = await readJson(req);
			if (body === null || typeof body !== 'object' || Array.isArray(body)) {
				fail(400, 'invalid_request', 'Send a JSON object with displayName.');
			}
			if (!('displayName' in body)) {
				fail(400, 'invalid_request', 'Send displayName, or null to clear it.', { field: 'displayName' });
			}
			for (const key of Object.keys(body)) {
				if (key !== 'displayName' && key !== 'revision') {
					fail(400, 'invalid_request', 'Use displayName and an optional revision.');
				}
			}
			if ('revision' in body && (!Number.isSafeInteger(body.revision) || body.revision < 0)) {
				fail(400, 'invalid_request', 'revision must be a non-negative integer.', { field: 'revision' });
			}
			let name = '';
			if (body.displayName !== null) {
				if (typeof body.displayName !== 'string') {
					fail(400, 'invalid_request', 'displayName must be text or null.', { field: 'displayName' });
				}
				const cleaned = cleanProfileName(body.displayName);
				if (cleaned.problem) fail(400, 'invalid_name', cleaned.problem, { field: 'displayName' });
				name = cleaned.name;
			}
			const current = read(session.userId);
			if ('revision' in body && body.revision !== current.revision) {
				fail(409, 'conflict', 'Your profile name changed on another device.');
			}
			byUser.set(session.userId, { displayName: name, revision: current.revision + 1 });
		}
		writeJson(res, 200, view(read(session.userId)));
	}
	// Party shows this name to other members and guests.
	handleProfile.displayNameFor = (userId) => read(userId).displayName;
	return handleProfile;
}
