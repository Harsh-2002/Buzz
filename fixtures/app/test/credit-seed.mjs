import { mkdtempSync, readFileSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { defaultSeedPath } from '../seed.mjs';

// The canonical seed has no artist that owns tracks but no albums. This derives
// a test-only library from it: one extra track on alb-1 whose track-level
// artist is a credit string, and a ";"-joined collaboration artist with its own
// album. The canonical seed is not changed.
export const CREDIT_ARTIST = {
	id: 'art-7',
	name: 'Aster Vale feat. Brine Harbor',
	trackId: 'trk-125',
	trackTitle: 'Credit Line',
	albumId: 'alb-1'
};

// A collaboration that Jellyfin tags as ONE artist item whose name joins the
// people with ";". Both people are album artists in the canonical seed.
export const JOINED_CREDIT = {
	id: 'art-8',
	name: 'Aster Vale; Brine Harbor',
	albumId: 'alb-7',
	albumTitle: 'Duet',
	trackId: 'trk-126'
};

export function creditSeed(raw) {
	const doc = structuredClone(raw);
	doc.artists.push({
		id: CREDIT_ARTIST.id,
		name: CREDIT_ARTIST.name,
		normalizedName: CREDIT_ARTIST.name.toLowerCase(),
		genres: ['gen-1'],
		artAlbumId: CREDIT_ARTIST.albumId
	});
	doc.tracks.push({
		id: CREDIT_ARTIST.trackId,
		albumId: CREDIT_ARTIST.albumId,
		artistId: CREDIT_ARTIST.id,
		title: CREDIT_ARTIST.trackTitle,
		disc: 1,
		no: 5,
		durationMs: 180000,
		genres: ['gen-1'],
		playback: {
			container: 'mp3',
			codec: 'mp3',
			bitrateKbps: 192,
			sampleRateHz: 44100,
			channels: 2,
			supported: true
		},
		hiddenFor: []
	});
	doc.fakeUpstream.artists[CREDIT_ARTIST.id] = {
		personId: 'person-credit',
		artistItemId: 'artist-credit'
	};
	doc.fakeUpstream.tracks[CREDIT_ARTIST.trackId] = {
		itemId: 'jf-track-125',
		mediaSourceId: 'jf-source-125'
	};
	doc.artists.push({
		id: JOINED_CREDIT.id,
		name: JOINED_CREDIT.name,
		normalizedName: JOINED_CREDIT.name.toLowerCase(),
		genres: ['gen-1'],
		artAlbumId: JOINED_CREDIT.albumId
	});
	doc.albums.push({
		id: JOINED_CREDIT.albumId,
		title: JOINED_CREDIT.albumTitle,
		artistId: JOINED_CREDIT.id,
		year: 2026,
		genres: ['gen-1'],
		discCount: 1,
		artTag: 'tag-alb-7',
		addedAt: '2026-11-01T00:00:00Z',
		hiddenFor: []
	});
	doc.tracks.push({
		id: JOINED_CREDIT.trackId,
		albumId: JOINED_CREDIT.albumId,
		artistId: JOINED_CREDIT.id,
		title: 'Together',
		disc: 1,
		no: 1,
		durationMs: 200000,
		genres: ['gen-1'],
		playback: {
			container: 'mp3',
			codec: 'mp3',
			bitrateKbps: 192,
			sampleRateHz: 44100,
			channels: 2,
			supported: true
		},
		hiddenFor: []
	});
	doc.fakeUpstream.artists[JOINED_CREDIT.id] = {
		personId: 'person-joined',
		artistItemId: 'artist-joined'
	};
	doc.fakeUpstream.albums[JOINED_CREDIT.albumId] = {
		itemId: 'jf-album-007',
		albumArtistId: 'jf-albumartist-joined'
	};
	doc.fakeUpstream.tracks[JOINED_CREDIT.trackId] = {
		itemId: 'jf-track-126',
		mediaSourceId: 'jf-source-126'
	};
	return doc;
}

export function writeCreditSeed() {
	const raw = JSON.parse(readFileSync(defaultSeedPath(), 'utf8'));
	const dir = mkdtempSync(join(tmpdir(), 'music-credit-seed-'));
	const path = join(dir, 'library-credit.json');
	writeFileSync(path, JSON.stringify(creditSeed(raw)), { mode: 0o600 });
	return path;
}
