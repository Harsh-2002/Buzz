import assert from 'node:assert/strict';
import { test } from 'node:test';
import {
	BACKOFF_MS,
	OUTAGE_LIMIT_MS,
	STABLE_STREAM_MS,
	afterStreamError,
	backoffDelay,
	holdRemaining,
	outageExpired,
	reopenDelay,
	streamStable
} from '../src/lib/state/party-guest-retry.ts';
import { resolveGuestLink } from '../src/lib/state/party.ts';
import { isolateName } from '../src/lib/state/guest-name.ts';

test('backoff slows down and stops at the last step', () => {
	assert.equal(backoffDelay(0), 1000);
	assert.equal(backoffDelay(3), 8000);
	assert.equal(backoffDelay(BACKOFF_MS.length - 1), 60000);
	assert.equal(backoffDelay(500), 60000);
	assert.equal(backoffDelay(-4), 1000);
});

test('reopening waits for the longer of the backoff and Retry-After', () => {
	const now = 1_000_000;
	assert.equal(reopenDelay(0, 0, now), 1000);
	assert.equal(reopenDelay(0, now + 30_000, now), 30_000);
	assert.equal(reopenDelay(5, now + 30_000, now), 30_000);
	assert.equal(reopenDelay(6, now + 30_000, now), 60_000);
	// A hold in the past changes nothing.
	assert.equal(reopenDelay(2, now - 5_000, now), 4000);
	assert.equal(holdRemaining(now + 1500, now), 1500);
	assert.equal(holdRemaining(now - 1, now), 0);
});

test('a long outage ends the retrying; a short one does not', () => {
	const start = 5_000;
	assert.equal(outageExpired(null, start + OUTAGE_LIMIT_MS * 3), false);
	assert.equal(outageExpired(start, start + OUTAGE_LIMIT_MS - 1), false);
	assert.equal(outageExpired(start, start + OUTAGE_LIMIT_MS), true);
});

test('a stream that opens and drops at once keeps the outage clock and the backoff', () => {
	const t0 = 10_000;
	// Opened one second ago, dropped now: flapping.
	let state = afterStreamError({ since: t0, attempts: 4, openedAt: t0 + 59_000 }, t0 + 60_000);
	assert.deepEqual(state, { since: t0, attempts: 4 });
	// No earlier outage: it starts now.
	state = afterStreamError({ since: null, attempts: 0, openedAt: 0 }, t0);
	assert.deepEqual(state, { since: t0, attempts: 0 });
	// Healthy for a while, then dropped: a fresh outage with a fresh backoff.
	state = afterStreamError({ since: t0, attempts: 6, openedAt: t0 + 1000 }, t0 + 1000 + STABLE_STREAM_MS);
	assert.deepEqual(state, { since: t0 + 1000 + STABLE_STREAM_MS, attempts: 0 });
	assert.equal(streamStable(0, t0), false);
	assert.equal(streamStable(t0, t0 + STABLE_STREAM_MS - 1), false);
	assert.equal(streamStable(t0, t0 + STABLE_STREAM_MS), true);
});

test('a loopback guest URL from the server is replaced by the address the host is on', () => {
	const a = resolveGuestLink(`http://127.0.0.1:8090/party?room=r&guest=1#pg_${'A'.repeat(43)}`, 'https://music.example');
	assert.equal(a.url, `https://music.example/party?room=r&guest=1#pg_${'A'.repeat(43)}`);
	assert.match(a.note, /no public address/);

	const same = resolveGuestLink('https://music.example/party?room=r&guest=1#pg_x', 'https://music.example');
	assert.deepEqual(same, { url: 'https://music.example/party?room=r&guest=1#pg_x', note: '' });

	// A real, different origin is the operator's choice: keep it, but say so.
	const other = resolveGuestLink('https://party.example/party?room=r&guest=1#pg_x', 'https://192.168.1.5:8090');
	assert.equal(other.url, 'https://party.example/party?room=r&guest=1#pg_x');
	assert.match(other.note, /party\.example/);

	// A host who is themselves on loopback sees the server's loopback link as is.
	const local = resolveGuestLink('http://127.0.0.1:8090/party?room=r&guest=1#pg_x', 'http://localhost:8090');
	assert.equal(local.url, 'http://127.0.0.1:8090/party?room=r&guest=1#pg_x');
	assert.equal(local.note, '');

	// Garbage never throws.
	assert.deepEqual(resolveGuestLink('not a url', 'https://music.example'), { url: 'not a url', note: '' });
});

test('names are wrapped in first-strong isolates', () => {
	assert.equal(isolateName('Sam'), '⁨Sam⁩');
	assert.equal(isolateName('שלום'), '⁨שלום⁩');
});
