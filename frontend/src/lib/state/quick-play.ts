import type { AlbumDetail, ListResponse, PlaylistEntry, Track } from '#lib/api/types.ts';
import { loadCached } from '#lib/cache/catalog.ts';
import { network } from './network.svelte.ts';
import { playlists } from './playlists.svelte.ts';
import { player } from './player.svelte.ts';
import { LIKED_PLAY_CONTEXT } from './queue-order.ts';
import { session } from './session.svelte.ts';

/**
 * Play an album from its first song without opening it. The album page's own
 * Play does the same thing: the downloaded copy when the connection is down,
 * the catalog tracks otherwise. Resolves false when there was nothing to play.
 */
export async function playAlbumById(albumId: string): Promise<boolean> {
	if (network.degraded || session.offline) {
		await player.playDownloadedAlbum(albumId);
		return true;
	}
	const result = await loadCached<AlbumDetail>(fetch, `/albums/${encodeURIComponent(albumId)}`);
	if (result.state !== 'ok' || result.value.tracks.length === 0) return false;
	await player.playFromTracks(result.value.tracks, 0, 'album');
	return true;
}

/**
 * Play a playlist from its first song without opening it. Mirrors the playlist
 * page's own Play: page through the detail endpoint (100 at a time, deduped by
 * entry id, capped at 500), then start the queue with the playlist context.
 * Resolves false when there was nothing to play.
 */
export async function playPlaylistById(id: string, name: string): Promise<boolean> {
	const seen = new Set<string>();
	const tracks: PlaylistEntry[] = [];
	let offset = 0;
	let total = 0;
	while (tracks.length < 500) {
		const page = await playlists.fetchDetail(id, offset, 100);
		if (page.state !== 'ok') return false;
		total = page.value.total;
		if (page.value.tracks.length === 0) break;
		for (const entry of page.value.tracks) {
			if (seen.has(entry.entryId)) continue;
			seen.add(entry.entryId);
			tracks.push(entry);
		}
		if (!page.value.hasMore) break;
		offset += page.value.tracks.length;
		if (offset >= total) break;
	}
	if (tracks.length === 0) return false;
	const cap = total > 0 ? Math.min(total, 500) : 500;
	if (tracks.length > cap) tracks.length = cap;
	await player.playFromTracks(tracks, 0, 'queue', 0, {
		kind: 'playlist',
		id,
		title: name,
		href: `/playlist/${id}`
	});
	return true;
}

/**
 * Play Liked Songs from its first page without opening the page, exactly like
 * the Liked page's Play All: the first 100 favorites in title order with the
 * liked context. Resolves false when there was nothing to play.
 */
export async function playLiked(): Promise<boolean> {
	const result = await loadCached<ListResponse<Track>>(
		fetch,
		'/tracks?favorite=true&sort=title&order=asc&limit=100'
	);
	if (result.state !== 'ok' || result.value.items.length === 0) return false;
	await player.playFromTracks(result.value.items, 0, 'queue', 0, LIKED_PLAY_CONTEXT);
	return true;
}
