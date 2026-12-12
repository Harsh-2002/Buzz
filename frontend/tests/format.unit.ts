import assert from 'node:assert/strict';
import { test } from 'node:test';
import { formatUpNextSummary } from '../src/lib/format.ts';

test('up next summary shows the real total when every duration is known', () => {
	assert.equal(formatUpNextSummary(3, [198000, 246000, 172000]), '3 songs · 10 min');
	assert.equal(formatUpNextSummary(1, [214000]), '1 song · 4 min');
	assert.equal(formatUpNextSummary(2, [3720000, 3720000]), '2 songs · 2 hr 4 min');
	assert.equal(formatUpNextSummary(1, [45000]), '1 song · 0:45');
});

test('up next summary never prints 0:00 for unknown durations', () => {
	// Recommendation-sourced queue items carry durationMs: null.
	assert.equal(formatUpNextSummary(4, [null, null, null, null]), '4 songs');
	assert.equal(formatUpNextSummary(1, [null]), '1 song');
	// A partial sum would understate the total, so any gap hides it.
	assert.equal(formatUpNextSummary(3, [198000, null, 172000]), '3 songs');
	assert.equal(formatUpNextSummary(2, [0, 0]), '2 songs');
	assert.equal(formatUpNextSummary(2, [198000]), '2 songs');
});

test('up next summary keeps the empty-queue wording', () => {
	assert.equal(formatUpNextSummary(0, []), 'Nothing up next');
});
