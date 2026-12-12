// One definition of "what is a guest link" for the whole frontend.
//
// The function between the markers is copied byte for byte (ignoring only
// leading tabs) into the first inline script of app.html, which must decide
// before any app code runs whether to take a secret out of the address bar.
// tests/guest-link.unit.ts fails when the two copies differ, and runs both
// against the same probe cases. Edit the two together, and keep this function
// free of imports, types and anything a classic script cannot run.

// <guest-link-entry>
/**
 * @param {string} pathname
 * @param {string} search
 * @param {string} hash
 * @returns {{ party: boolean, guest: boolean, strip: boolean, invite: string }}
 *   party: the Party page (with or without a trailing slash); guest: `guest=1`
 *   appears exactly once; strip: a fragment here must leave the address bar;
 *   invite: a well-formed guest invite from a guest link's fragment, else ''.
 */
function guestLinkEntry(pathname, search, hash) {
	const none = { party: false, guest: false, strip: false, invite: '' };
	if (pathname !== '/party' && pathname !== '/party/') return none;
	const flags = new URLSearchParams(search).getAll('guest');
	const guest = flags.length === 1 && flags[0] === '1';
	let secret = hash.charAt(0) === '#' ? hash.slice(1) : hash;
	try {
		secret = decodeURIComponent(secret);
	} catch {
		secret = '';
	}
	const invite = /^pg_[A-Za-z0-9_-]{16,200}$/.test(secret) ? secret : '';
	const looksLikeInvite = secret.slice(0, 3) === 'pg_' || hash.slice(1, 4) === 'pg_';
	const strip = hash !== '' && (guest || looksLikeInvite);
	return { party: true, guest, strip, invite: guest ? invite : '' };
}
// </guest-link-entry>

export { guestLinkEntry };
