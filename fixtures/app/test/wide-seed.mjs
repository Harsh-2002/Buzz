import { mkdtempSync, readFileSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { defaultSeedPath } from '../seed.mjs';

// Derived test-only library for the wide-shelf Playwright spec. The canonical
// seed has 24 tracks in total, so no Home shelf can fill a wide row there.
// This adds 28 single-track albums (each with its own artwork) newer than
// every canonical album, giving `recently_added` a full 24-card shelf with
// items left over to scroll to. The canonical seed is not changed.
export const WIDE_TRACK_COUNT = 28;

const PLAYBACK = {
	container: 'mp3',
	codec: 'mp3',
	bitrateKbps: 192,
	sampleRateHz: 44100,
	channels: 2,
	supported: true
};

export function wideSeed(raw) {
	const doc = structuredClone(raw);
	for (let i = 0; i < WIDE_TRACK_COUNT; i += 1) {
		const n = i + 1;
		const albumId = `alb-2${String(n).padStart(2, '0')}`;
		const trackId = `trk-2${String(n).padStart(2, '0')}`;
		const addedAt = new Date(Date.UTC(2026, 11, 7) - i * 86400000).toISOString();
		doc.albums.push({
			id: albumId,
			title: `Wide Album ${n}`,
			artistId: 'art-1',
			year: 2026,
			genres: ['gen-1'],
			discCount: 1,
			artTag: `tag-${albumId}`,
			addedAt,
			hiddenFor: []
		});
		doc.tracks.push({
			id: trackId,
			albumId,
			artistId: 'art-1',
			title: `Wide Track ${n}`,
			disc: 1,
			no: 1,
			durationMs: 180000,
			genres: ['gen-1'],
			playback: { ...PLAYBACK },
			hiddenFor: []
		});
		doc.fakeUpstream.albums[albumId] = {
			itemId: `jf-album-${trackId}`,
			albumArtistId: 'jf-albumartist-001'
		};
		doc.fakeUpstream.tracks[trackId] = {
			itemId: `jf-track-${trackId}`,
			mediaSourceId: `jf-source-${trackId}`
		};
	}
	return doc;
}

export function writeWideSeed() {
	const raw = JSON.parse(readFileSync(defaultSeedPath(), 'utf8'));
	const dir = mkdtempSync(join(tmpdir(), 'music-wide-seed-'));
	const path = join(dir, 'library-wide.json');
	writeFileSync(path, JSON.stringify(wideSeed(raw)), { mode: 0o600 });
	return path;
}
