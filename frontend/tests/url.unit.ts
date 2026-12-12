import assert from 'node:assert/strict';
import { test } from 'node:test';
import { safeInternalHref } from '../src/lib/url.ts';

test('safeInternalHref accepts root-relative app paths', () => {
	assert.equal(safeInternalHref('/library/albums'), '/library/albums');
	assert.equal(safeInternalHref('/queue'), '/queue');
	assert.equal(safeInternalHref('/search?q=blue#top'), '/search?q=blue#top');
	assert.equal(safeInternalHref('/artist/art-1'), '/artist/art-1');
});

test('safeInternalHref rejects anything that leaves the app origin', () => {
	assert.equal(safeInternalHref('//evil.example/steal'), null);
	assert.equal(safeInternalHref('/\\evil.example/steal'), null);
	assert.equal(safeInternalHref('https://evil.example'), null);
	assert.equal(safeInternalHref('javascript:alert(1)'), null);
	assert.equal(safeInternalHref('data:text/html,hi'), null);
	assert.equal(safeInternalHref('library/albums'), null);
	assert.equal(safeInternalHref(' /queue'), null);
});

test('safeInternalHref rejects control characters and non-strings', () => {
	assert.equal(safeInternalHref('/queue\nSet-Cookie: x'), null);
	assert.equal(safeInternalHref('/queue\u0000'), null);
	assert.equal(safeInternalHref(undefined), null);
	assert.equal(safeInternalHref(null), null);
	assert.equal(safeInternalHref(42), null);
	assert.equal(safeInternalHref({ href: '/queue' }), null);
});
