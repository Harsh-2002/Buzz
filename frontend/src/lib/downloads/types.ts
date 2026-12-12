import type { ArtistRef, DownloadAlbumManifest, DownloadTrackManifest } from '#lib/api/types.ts';

export type DownloadJobState =
	| 'queued'
	| 'preparing'
	| 'downloading'
	| 'paused'
	| 'failed'
	| 'complete';

export type DownloadJobKind = 'track' | 'album';

export interface LocalArtRecord {
	key: string;
	accountKey: string;
	albumId: string;
	version: string;
	path: string;
	contentType: string;
	bytes: number;
	etag: string | null;
	addedAt: string;
}

export interface LocalPartRecord {
	key: string;
	accountKey: string;
	renditionId: string;
	etag: string;
	bytes: number;
	offset: number;
	updatedAt: string;
}

export interface LocalTrackRecord {
	key: string;
	accountKey: string;
	renditionId: string;
	trackId: string;
	title: string;
	artist: ArtistRef | null;
	albumId: string | null;
	disc: number;
	no: number;
	durationMs: number;
	bytes: number;
	sha256: string;
	etag: string;
	contentType: string;
	path: string;
	verifiedAt: string;
}

export interface LocalTrackManifest {
	key: string;
	accountKey: string;
	trackId: string;
	renditionId: string;
	title: string;
	artist: ArtistRef | null;
	albumId: string | null;
	artKey: string | null;
	artVersion: string | null;
	disc: number;
	no: number;
	durationMs: number;
	bytes: number;
	sha256: string;
	etag: string;
	contentType: string;
	addedAt: string;
}

export interface LocalAlbumTrack {
	trackId: string;
	renditionId: string;
	disc: number;
	no: number;
	title: string;
	artist: ArtistRef | null;
	durationMs: number;
	bytes: number;
	sha256: string;
	etag: string;
	contentType: string;
	url: string;
}

export interface LocalAlbumMissing {
	trackId: string;
	disc: number;
	no: number;
	title: string;
	durationMs: number;
	reason: 'unavailable';
}

export interface LocalAlbumManifest {
	key: string;
	accountKey: string;
	albumId: string;
	title: string;
	artist: ArtistRef | null;
	year: number | null;
	artKey: string | null;
	artVersion: string | null;
	state: 'complete' | 'partial';
	tracks: LocalAlbumTrack[];
	missing: LocalAlbumMissing[];
	addedAt: string;
	verifiedAt: string;
}

export interface DownloadJob {
	key: string;
	accountKey: string;
	kind: DownloadJobKind;
	id: string;
	title: string;
	state: DownloadJobState;
	manifest: DownloadTrackManifest | DownloadAlbumManifest | null;
	totalTracks: number;
	completedTracks: number;
	totalBytes: number;
	completedBytes: number;
	currentTrackTitle: string | null;
	error: string | null;
	waiting: boolean;
	addedAt: string;
	updatedAt: string;
}
