import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { test } from 'node:test';
import { guestLinkEntry } from '../src/lib/state/guest-link.js';
import { guestInviteFromHash, guestLinkRoom, isGuestLinkUrl } from '../src/lib/state/party.ts';

const INVITE = `pg_${'A'.repeat(43)}`;

const MARK_START = '// <guest-link-entry>';
const MARK_END = '// </guest-link-entry>';

function region(text: string, label: string): string {
	const start = text.indexOf(MARK_START);
	const end = text.indexOf(MARK_END);
	assert.ok(start >= 0 && end > start, `${label} has no guest-link-entry markers`);
	return text
		.slice(start, end + MARK_END.length)
		.split('\n')
		.map((line) => line.replace(/^\t+/, '').trimEnd())
		.join('\n');
}

const moduleSource = readFileSync(new URL('../src/lib/state/guest-link.js', import.meta.url), 'utf8');
const shellSource = readFileSync(new URL('../src/app.html', import.meta.url), 'utf8');

type Entry = { party: boolean; guest: boolean; strip: boolean; invite: string };
type Fn = (pathname: string, search: string, hash: string) => Entry;

function compile(source: string): Fn {
	const body = region(source, 'source');
	return new Function(`${body}\nreturn guestLinkEntry;`)() as Fn;
}

test('app.html carries the exact guest-link function the router uses', () => {
	assert.equal(
		region(shellSource, 'app.html'),
		region(moduleSource, 'guest-link.js'),
		'edit guest-link.js and the first script in app.html together'
	);
});

const paths = ['/party', '/party/', '/party//', '/Party', '/partyline', '/library', '/', '/party/x'];
const searches = [
	'',
	'?room=r&guest=1',
	'?guest=1&room=r',
	'?room=r&guest=%31',
	'?room=r&guest=0&guest=1',
	'?room=r&guest=1&guest=1',
	'?room=r&guest=1&guest=0',
	'?room=r&guest=true',
	'?room=a&room=b&guest=1',
	'?room=r&Guest=1',
	'?room=r&guest='
];
const hashes = [
	'',
	'#',
	`#${INVITE}`,
	`#%70${INVITE.slice(1)}`,
	'#pg_short',
	'#pg_',
	'#main-content',
	'#%E0%A4%A',
	'#%E0%A4%A_pg_',
	`#${INVITE}x!`,
	'#bWVtYmVyLWludml0ZQ'
];

test('the inline copy and the module give the same answer for every combination', () => {
	const inline = compile(shellSource);
	const shared = compile(moduleSource);
	let cases = 0;
	for (const pathname of paths)
		for (const search of searches)
			for (const hash of hashes) {
				assert.deepEqual(
					inline(pathname, search, hash),
					shared(pathname, search, hash),
					`${pathname}${search}${hash}`
				);
				assert.deepEqual(
					guestLinkEntry(pathname, search, hash),
					shared(pathname, search, hash),
					`${pathname}${search}${hash}`
				);
				cases += 1;
			}
	assert.equal(cases, paths.length * searches.length * hashes.length);
});

test('probe cases from the security review', () => {
	const at = (path: string) => {
		const url = new URL(`https://music.example${path}`);
		return guestLinkEntry(url.pathname, url.search, url.hash);
	};

	// The canonical link.
	assert.deepEqual(at(`/party?room=r&guest=1#${INVITE}`), {
		party: true,
		guest: true,
		strip: true,
		invite: INVITE
	});
	// guest=%31 decodes to 1: the same link, so the same treatment.
	assert.deepEqual(at(`/party?room=r&guest=%31#${INVITE}`), {
		party: true,
		guest: true,
		strip: true,
		invite: INVITE
	});
	// Two guest values are not a guest link, yet the secret must still leave the bar and is not kept.
	assert.deepEqual(at(`/party?room=r&guest=0&guest=1#${INVITE}`), {
		party: true,
		guest: false,
		strip: true,
		invite: ''
	});
	assert.equal(at(`/party?room=r&guest=1&guest=1#${INVITE}`).guest, false);
	assert.equal(at(`/party?room=r&guest=1&guest=1#${INVITE}`).strip, true);
	// A trailing slash is the same page.
	assert.deepEqual(at(`/party/?room=r&guest=1#${INVITE}`), {
		party: true,
		guest: true,
		strip: true,
		invite: INVITE
	});
	// A guest invite on a party route is stripped whatever the query says.
	assert.equal(at(`/party#${INVITE}`).strip, true);
	assert.equal(at(`/party/?room=r#${INVITE}`).strip, true);
	assert.equal(at(`/party?room=r#${INVITE}`).invite, '');
	assert.equal(at(`/party?room=r#%70g_${'B'.repeat(20)}`).strip, true);
	// Not the party page: untouched.
	for (const path of [`/library?guest=1#${INVITE}`, `/partyline?guest=1#${INVITE}`, `/party/x?guest=1#${INVITE}`]) {
		assert.equal(at(path).strip, false, path);
		assert.equal(at(path).party, false, path);
	}
	// The skip link's fragment on a member page is none of this module's business.
	assert.equal(at('/party?room=r#main-content').strip, false);
	// A malformed fragment on a guest link is still removed and never kept.
	assert.deepEqual(at('/party?room=r&guest=1#%E0%A4%A'), {
		party: true,
		guest: true,
		strip: true,
		invite: ''
	});
	// No fragment: nothing to strip.
	assert.equal(at('/party?room=r&guest=1').strip, false);
});

test('the router decides exactly as the inline script does', () => {
	for (const pathname of paths)
		for (const search of searches) {
			const url = new URL(`https://music.example${pathname}${search}`);
			assert.equal(
				isGuestLinkUrl(url),
				guestLinkEntry(url.pathname, url.search, '').guest,
				`${pathname}${search}`
			);
		}
	assert.equal(isGuestLinkUrl(new URL('https://music.example/party/?room=r&guest=1')), true);
	assert.equal(isGuestLinkUrl(new URL('https://music.example/party?room=r&guest=%31')), true);
	assert.equal(isGuestLinkUrl(new URL('https://music.example/party?guest=0&guest=1&room=r')), false);
	// Duplicate room params are a guest link with no usable room.
	assert.equal(isGuestLinkUrl(new URL('https://music.example/party?room=a&room=b&guest=1')), true);
	assert.equal(guestLinkRoom(new URL('https://music.example/party?room=a&room=b&guest=1')), null);
	assert.equal(guestLinkRoom(new URL('https://music.example/party/?room=a&guest=1')), 'a');
	assert.equal(guestInviteFromHash(`#${INVITE}`), INVITE);
	assert.equal(guestInviteFromHash(INVITE), INVITE);
	assert.equal(guestInviteFromHash('#%E0%A4%A'), '');
});

test('the shell never reads the fragment into anything but the one-time stash', () => {
	// No storage, logging or network in the first inline script.
	const first = shellSource.slice(shellSource.indexOf('<script>'), shellSource.indexOf('</script>'));
	for (const word of ['localStorage', 'sessionStorage', 'indexedDB', 'fetch(', 'console.', 'postMessage', 'document.cookie']) {
		assert.ok(!first.includes(word), `the guest strip script uses ${word}`);
	}
	assert.ok(first.includes('history.replaceState'));
});
