// Starts the HTTP fixture with a test-only copy of the canonical seed whose
// album alb-2 contains Opus/OGG and WAV originals alongside MP3. The shared
// seed is copied, never rewritten, so contract and product fixtures stay
// canonical.
import { mkdtempSync, readFileSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { createFixtureServer } from '../server.mjs';
import { loadSeed } from '../seed.mjs';

const canonical = fileURLToPath(new URL('../../seed/library.json', import.meta.url));
const seed = JSON.parse(readFileSync(canonical, 'utf8'));

function setPlayback(trackId, playback) {
	const track = seed.tracks.find((entry) => entry.id === trackId);
	if (!track) throw new Error(`test seed has no ${trackId}`);
	track.playback = { ...track.playback, ...playback, supported: true };
}

// Album alb-2 becomes Opus, MP3, WAV, MP3 in disc/order.
setPlayback('trk-105', {
	container: 'ogg',
	codec: 'opus',
	bitrateKbps: 96,
	sampleRateHz: 48000,
	channels: 2
});
setPlayback('trk-107', {
	container: 'wav',
	codec: 'pcm_s16le',
	bitrateKbps: 128,
	sampleRateHz: 8000,
	channels: 1
});

const directory = mkdtempSync(join(tmpdir(), 'music-format-seed-'));
const seedPath = join(directory, 'library.json');
writeFileSync(seedPath, JSON.stringify(seed), { mode: 0o600 });

const model = loadSeed(seedPath);
const app = createFixtureServer(model);
const port = Number(process.env.FIXTURE_PORT ?? 4311);
const host = process.env.FIXTURE_HOST ?? '127.0.0.1';
const address = await app.listen(port, host);
console.log(`format fixture listening on http://${host}:${address.port}`);
