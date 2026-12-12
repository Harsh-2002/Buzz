import assert from 'node:assert/strict';
import { test } from 'node:test';
import { GUEST_NAME_MAX, guestNameProblem, normalizeGuestName } from '../src/lib/state/guest-name.ts';
import {
	guestEndForReason,
	guestEndFrameReason,
	guestEndReason
} from '../src/lib/state/party-guest-retry.ts';
import {
	guestInviteFromHash,
	guestLifetimeLabel,
	guestLifetimeOptions,
	guestLinkRoom,
	guestLinkWithoutSecret,
	isGuestLinkUrl,
	isPublicRoom,
	timeAgoLabel,
	timeLeftLabel
} from '../src/lib/state/party.ts';

const INVITE = `pg_${'A'.repeat(43)}`;

test('a guest link is /party with guest=1 and exactly one valid room', () => {
	const link = new URL(`https://music.example/party?room=room_AbC&guest=1#${INVITE}`);
	assert.equal(isGuestLinkUrl(link), true);
	assert.equal(guestLinkRoom(link), 'room_AbC');
	assert.equal(guestInviteFromHash(link.hash), INVITE);

	assert.equal(isGuestLinkUrl(new URL('https://music.example/party?room=room_AbC')), false);
	assert.equal(isGuestLinkUrl(new URL('https://music.example/library?guest=1')), false);
	assert.equal(guestLinkRoom(new URL('https://music.example/party?guest=1')), null);
	assert.equal(guestLinkRoom(new URL('https://music.example/party?room=a&room=b&guest=1')), null);
	assert.equal(guestLinkRoom(new URL('https://music.example/party?room=bad%20id&guest=1')), null);
});

test('only a well-formed guest invite is accepted from a fragment', () => {
	assert.equal(guestInviteFromHash(`#${INVITE}`), INVITE);
	assert.equal(guestInviteFromHash(INVITE), INVITE);
	assert.equal(guestInviteFromHash('#main-content'), '');
	assert.equal(guestInviteFromHash('#pg_short'), '');
	assert.equal(guestInviteFromHash('#bWVtYmVyLWludml0ZQ'), '');
	assert.equal(guestInviteFromHash('#%E0%A4%A'), '');
	assert.equal(guestInviteFromHash(''), '');
});

test('the address kept after reading a link has no secret', () => {
	const link = new URL(`https://music.example/party?room=room_AbC&guest=1#${INVITE}`);
	assert.equal(guestLinkWithoutSecret(link), '/party?room=room_AbC&guest=1');
});

test('guest names follow the server rules before any request is made', () => {
	assert.equal(normalizeGuestName('  Sam   Lee \n'), 'Sam Lee');
	assert.equal(guestNameProblem('Sam'), '');
	assert.equal(guestNameProblem('Zoë 🎧'), '');
	assert.equal(guestNameProblem('   '), 'Enter a name.');
	assert.equal(guestNameProblem('Host'), 'Pick a different name.');
	assert.equal(guestNameProblem('SYSTEM'), 'Pick a different name.');
	assert.equal(guestNameProblem('a<b'), 'Use plain letters and numbers.');
	assert.equal(guestNameProblem('zero​width'), 'Use plain letters and numbers.');
	assert.equal(guestNameProblem('bidi‮flip'), 'Use plain letters and numbers.');
	assert.equal(guestNameProblem('x'.repeat(GUEST_NAME_MAX)), '');
	assert.equal(guestNameProblem('x'.repeat(GUEST_NAME_MAX + 1)), `Use ${GUEST_NAME_MAX} characters or fewer.`);
	// Characters, not UTF-16 units, are counted.
	assert.equal(guestNameProblem('🎧'.repeat(GUEST_NAME_MAX)), '');
});

test('link lifetimes stay inside the server bounds and always offer the default', () => {
	const caps = { minGuestLinkMinutes: 15, maxGuestLinkMinutes: 240, guestLinkMinutes: 120 };
	assert.deepEqual(guestLifetimeOptions(caps), [15, 30, 60, 120, 240]);
	assert.deepEqual(guestLifetimeOptions({ ...caps, maxGuestLinkMinutes: 60 }), [15, 30, 60]);
	assert.deepEqual(guestLifetimeOptions({ ...caps, guestLinkMinutes: 90 }), [15, 30, 60, 90, 120, 240]);
	assert.deepEqual(guestLifetimeOptions({ minGuestLinkMinutes: 0, maxGuestLinkMinutes: 0, guestLinkMinutes: 0 }), []);
	assert.equal(guestLifetimeLabel(15), '15 min');
	assert.equal(guestLifetimeLabel(60), '1 hour');
	assert.equal(guestLifetimeLabel(240), '4 hours');
});

test('time left reads as a calm phrase', () => {
	assert.equal(timeLeftLabel(30_000), 'under a minute');
	assert.equal(timeLeftLabel(8 * 60_000), '8 min');
	assert.equal(timeLeftLabel(60 * 60_000), '1 h');
	assert.equal(timeLeftLabel(119 * 60_000), '1 h 59 min');
	assert.equal(timeLeftLabel(Number.NaN), 'under a minute');
});

test('only a public snapshot is a public room', () => {
	assert.equal(isPublicRoom({ visibility: 'public' }), true);
	assert.equal(isPublicRoom({ visibility: 'private' }), false);
	assert.equal(isPublicRoom(null), false);
	assert.equal(isPublicRoom(undefined), false);
});

test('the exact end reasons map to their end screens, with no guessing', () => {
	// The stream's final frame and the 401's reason carry the same words.
	for (const reason of ['private', 'ended', 'idle', 'removed', 'restart_or_unknown'] as const) {
		assert.equal(guestEndFrameReason(JSON.stringify({ reason })), reason);
		assert.equal(guestEndReason(reason), reason);
	}
	assert.equal(guestEndForReason('private'), 'private');
	assert.equal(guestEndForReason('ended'), 'ended');
	assert.equal(guestEndForReason('idle'), 'idle');
	assert.equal(guestEndForReason('removed'), 'removed');
	// A restart, and a 401 with no reason at all, are the generic ending.
	assert.equal(guestEndForReason('restart_or_unknown'), 'expired');
	assert.equal(guestEndForReason(null), 'expired');
	assert.equal(guestEndForReason(undefined), 'expired');
});

test('unreadable end frames and reasons are no reason, never a guessed one', () => {
	assert.equal(guestEndFrameReason('not json'), null);
	assert.equal(guestEndFrameReason('{}'), null);
	assert.equal(guestEndFrameReason('{"reason":"host"}'), null);
	assert.equal(guestEndFrameReason('{"reason":42}'), null);
	assert.equal(guestEndFrameReason('{"reason":"PRIVATE"}'), null);
	assert.equal(guestEndReason(undefined), null);
	assert.equal(guestEndReason(null), null);
	assert.equal(guestEndReason(''), null);
	assert.equal(guestEndReason('private '), null);
});

test('last seen reads as a calm relative phrase', () => {
	const now = Date.parse('2026-12-10T12:00:00Z');
	assert.equal(timeAgoLabel('2026-12-10T11:59:40Z', now), 'just now');
	assert.equal(timeAgoLabel('2026-12-10T11:55:00Z', now), '5 min ago');
	assert.equal(timeAgoLabel('2026-12-10T10:00:00Z', now), '2 hours ago');
	assert.equal(timeAgoLabel('2026-12-09T12:00:00Z', now), '1 day ago');
	assert.equal(timeAgoLabel('2026-12-07T12:00:00Z', now), '3 days ago');
	assert.equal(timeAgoLabel('not-a-date', now), '');
});
