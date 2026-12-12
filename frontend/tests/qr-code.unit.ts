import assert from 'node:assert/strict';
import { test } from 'node:test';
import { encodeQr, qrSvg, QR_QUIET_ZONE } from '../src/lib/components/qr-encoder.ts';

/**
 * The QR encoder behind the Invite sheet, verified without a decoder
 * dependency (none is in node_modules): a pinned known vector for a fixed
 * input, the finder and timing patterns every QR code must carry, and the
 * SVG path geometry (quiet zone, in-bounds runs, determinism). The live
 * specs prove the rendered code is present, labelled and local-only.
 */

const HELLO_WORLD = [
	'111111101000101111111',
	'100000101000101000001',
	'101110100000001011101',
	'101110101010101011101',
	'101110100111001011101',
	'100000100011101000001',
	'111111101010101111111',
	'000000001111100000000',
	'101101110101101001011',
	'011000010111111101100',
	'000001111101010100011',
	'101011011001000101010',
	'100010110110110000101',
	'000000001011001100101',
	'111111101011111110000',
	'100000101110010101111',
	'101110100100101001000',
	'101110101110001001110',
	'101110101100100100100',
	'100000100111011110001',
	'111111101101010100000'
];

const FINDER = ['1111111', '1000001', '1011101', '1011101', '1011101', '1000001', '1111111'];

function rowsOf(matrix: Awaited<ReturnType<typeof encodeQr>>): string[] {
	return matrix.dark.map((row) => row.map((dark) => (dark ? '1' : '0')).join(''));
}

function finderAt(rows: string[], top: number, left: number): boolean {
	return FINDER.every((line, r) => rows[top + r].slice(left, left + 7) === line);
}

test('a fixed input encodes to the pinned version-1 matrix (byte mode, ECC M)', async () => {
	const matrix = await encodeQr('HELLO WORLD');
	assert.equal(matrix.count, 21);
	assert.deepEqual(rowsOf(matrix), HELLO_WORLD);
});

test('an invite URL encodes with finder patterns, timing and a quiet-zone SVG', async () => {
	const url =
		'https://music.example/party?room=room-1#pg_abcdefghijklmnopqrstuvwxyz0123456789ABCDEFG';
	const matrix = await encodeQr(url);
	const rows = rowsOf(matrix);
	assert.equal(rows.length, matrix.count);
	assert.ok(rows.every((row) => row.length === matrix.count));
	// Finder patterns in three corners, never aligned as a fourth.
	assert.ok(finderAt(rows, 0, 0), 'top-left finder');
	assert.ok(finderAt(rows, 0, matrix.count - 7), 'top-right finder');
	assert.ok(finderAt(rows, matrix.count - 7, 0), 'bottom-left finder');
	// Timing patterns alternate between the finders on row/column 6.
	for (let i = 8; i < matrix.count - 8; i += 1) {
		assert.equal(rows[6][i], i % 2 === 0 ? '1' : '0', `timing row ${i}`);
		assert.equal(rows[i][6], i % 2 === 0 ? '1' : '0', `timing column ${i}`);
	}
	const darkCount = rows.join('').split('1').length - 1;
	assert.ok(darkCount > 0 && darkCount < matrix.count * matrix.count);

	const { size, path } = qrSvg(matrix);
	assert.equal(size, matrix.count + QR_QUIET_ZONE * 2);
	assert.match(path, /^M\d+ \d+h\d+v1h-\d+Z(M\d+ \d+h\d+v1h-\d+Z)*$/);
	for (const match of path.matchAll(/M(\d+) (\d+)h(\d+)v1h-(\d+)Z/g)) {
		const [, xRaw, yRaw, runRaw, backRaw] = match;
		const x = Number(xRaw);
		const y = Number(yRaw);
		const run = Number(runRaw);
		assert.equal(run, Number(backRaw));
		assert.ok(x >= QR_QUIET_ZONE && y >= QR_QUIET_ZONE, 'run inside the quiet zone');
		assert.ok(x + run <= size - QR_QUIET_ZONE && y < size - QR_QUIET_ZONE, 'run in bounds');
	}
});

test('encoding is deterministic and different links differ', async () => {
	const first = await encodeQr('https://music.example/party?room=a#pg_one');
	const second = await encodeQr('https://music.example/party?room=a#pg_one');
	const other = await encodeQr('https://music.example/party?room=a#pg_two');
	assert.deepEqual(second, first);
	assert.notDeepEqual(rowsOf(other), rowsOf(first));
});
