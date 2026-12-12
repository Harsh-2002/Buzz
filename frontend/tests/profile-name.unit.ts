import assert from 'node:assert/strict';
import test from 'node:test';
import {
	PROFILE_NAME_INVALID,
	PROFILE_NAME_TOO_LONG,
	cleanProfileName,
	nameInitial
} from '../src/lib/state/profile-name.ts';

// The same matrix as backend/internal/api/profile_test.go and the fixture
// contract test: the three implementations must agree.
const REFUSED = [
	'é'.repeat(41), '😀'.repeat(41), 'Sam\u0000', 'Sam\t2', 'Sam\n2', 'Sam\u0085', 'Sam\u007f',
	'‮Sam', 'Sam​', 'Sam‍', 'Sam⁦', 'Sam‎', '﻿Sam', 'Sam­', 'Sam⁠',
	'Sam ', 'Sam ', 'ㅤ', 'Saㅤm', '⠀', 'Sa⠀', 'Sa͏m', 'Saᅟm',
	'Sa឴m', 'Saﾠm', 'Sa︀m', 'Sam\u{e0101}', 'Sam', 'Sa\u{f0000}m', 'Sa͸m',
	'́Sam', 'Sam ́', `Za${'ͅ'.repeat(4)}`
];

test('refuses hidden, control, bidi and over-long names', () => {
	for (const name of REFUSED) {
		const cleaned = cleanProfileName(name);
		assert.ok(cleaned.problem, JSON.stringify(name));
		assert.equal(cleaned.name, undefined);
	}
	assert.equal(cleanProfileName('é'.repeat(41)).problem, PROFILE_NAME_TOO_LONG);
	assert.equal(cleanProfileName('Sam​').problem, PROFILE_NAME_INVALID);
});

test('stores a trimmed, collapsed, NFC form', () => {
	const accepted: Record<string, string> = {
		Sam: 'Sam',
		'José Pérez': 'José  Pérez',
		Amélie: 'Amélie',
		李小龍: '李小龍',
		'김 철수': '김　철수',
		'Zoë ❤️': 'Zoë ❤️',
		'👩🏽 Dev': '👩🏽 Dev',
		['é'.repeat(40)]: 'é'.repeat(40),
		"a@b.example ·o'neil-smith_1": "  a@b.example ·o'neil-smith_1 "
	};
	for (const [want, input] of Object.entries(accepted)) {
		assert.deepEqual(cleanProfileName(input), { name: want }, JSON.stringify(input));
		// The stored form is a fixed point.
		assert.deepEqual(cleanProfileName(want), { name: want });
	}
});

test('blank input clears the name', () => {
	for (const blank of ['', '   ', '  　 ']) {
		assert.deepEqual(cleanProfileName(blank), { name: '' });
	}
	assert.ok(cleanProfileName('\t').problem, 'a tab is a control character');
});

test('avatar initial uses the first visible letter, number or emoji', () => {
	assert.equal(nameInitial('harsh'), 'H');
	assert.equal(nameInitial('  émile'), 'É');
	assert.equal(nameInitial('…ada'), 'A');
	assert.equal(nameInitial('👩🏽 Dev'), '👩');
	assert.equal(nameInitial('7even'), '7');
	assert.equal(nameInitial('---'), '-');
	assert.equal(nameInitial(''), '?');
});
