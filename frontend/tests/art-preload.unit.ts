import assert from 'node:assert/strict';
import { test } from 'node:test';
import { preloadArt } from '../src/lib/art/cache.ts';

// A blob URL resolves to itself, so the helper can be exercised without a
// network or IndexedDB: only the decode step is under test.
function counter() {
	const made: string[] = [];
	let decodes = 0;
	return {
		made,
		get decodes() {
			return decodes;
		},
		create: () => {
			const image = {
				src: '',
				async decode() {
					decodes += 1;
					made.push(image.src);
				}
			};
			return image;
		}
	};
}

test('preloadArt decodes a resolved cover once', async () => {
	const seen = counter();
	assert.equal(await preloadArt('blob:one', 'acct', seen.create), 'blob:one');
	assert.equal(await preloadArt('blob:one', 'acct', seen.create), 'blob:one');
	assert.equal(seen.decodes, 1);
	assert.deepEqual(seen.made, ['blob:one']);
});

test('preloadArt decodes each cover separately', async () => {
	const seen = counter();
	await preloadArt('blob:a', 'acct', seen.create);
	await preloadArt('blob:b', 'acct', seen.create);
	assert.equal(seen.decodes, 2);
});

test('preloadArt stays quiet when decoding fails and tries again next time', async () => {
	let attempts = 0;
	const failing = () => ({
		src: '',
		async decode() {
			attempts += 1;
			throw new Error('bad image');
		}
	});
	assert.equal(await preloadArt('blob:bad', 'acct', failing), 'blob:bad');
	assert.equal(await preloadArt('blob:bad', 'acct', failing), 'blob:bad');
	assert.equal(attempts, 2);
});

test('preloadArt does nothing for a missing cover or account', async () => {
	const seen = counter();
	assert.equal(await preloadArt(null, 'acct', seen.create), null);
	assert.equal(await preloadArt('/api/v1/art/alb-1?w=320', null, seen.create), null);
	assert.equal(seen.decodes, 0);
});
