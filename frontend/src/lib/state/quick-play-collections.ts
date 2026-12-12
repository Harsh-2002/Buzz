import type {
	AlbumDetail,
	ArtistDetail,
	GenreDetail,
	ListResponse,
	Track
} from '#lib/api/types.ts';
import { loadCached } from '#lib/cache/catalog.ts';
import { player } from './player.svelte.ts';

export type CollectionPlayOutcome = 'played' | 'empty' | 'failed' | 'stale';

interface PlayCollectionOptions {
	shuffle?: boolean;
	/** Return false to abandon once the selected artist/genre has changed. */
	shouldContinue?: () => boolean;
}

const GENRE_PLAY_LIMIT = 100;

/**
 * Play an artist the way the artist page's own Play does: every album's
 * tracks in album order, under an artist context. Resolves which of the
 * page's feedback cases happened so a detail page can keep its own copy.
 */
export async function playArtistDetail(
	detail: ArtistDetail,
	options: PlayCollectionOptions = {}
): Promise<CollectionPlayOutcome> {
	const tracks: Track[] = [];
	for (const album of detail.albums) {
		const loaded = await loadCached<AlbumDetail>(
			fetch,
			`/albums/${encodeURIComponent(album.id)}`
		);
		if (options.shouldContinue && !options.shouldContinue()) return 'stale';
		if (loaded.state !== 'ok') return 'failed';
		tracks.push(...loaded.value.tracks);
	}
	if (tracks.length === 0) return 'empty';
	// Shuffle first so the player keeps the original order to restore.
	if (options.shuffle) player.setShuffle(true);
	await player.playFromTracks(tracks, 0, 'queue', 0, {
		kind: 'artist',
		id: detail.id,
		title: detail.name,
		href: `/artist/${detail.id}`
	});
	return 'played';
}

/**
 * Play a genre the way the genre page's own Play does: the first page of
 * its tracks by title, under a genre context. Resolves which of the
 * page's feedback cases happened so a detail page can keep its own copy.
 */
export async function playGenreDetail(
	detail: GenreDetail,
	options: PlayCollectionOptions = {}
): Promise<CollectionPlayOutcome> {
	const loaded = await loadCached<ListResponse<Track>>(
		fetch,
		`/tracks?genreId=${encodeURIComponent(detail.id)}&sort=title&order=asc&limit=${GENRE_PLAY_LIMIT}`
	);
	if (options.shouldContinue && !options.shouldContinue()) return 'stale';
	if (loaded.state !== 'ok') return 'failed';
	if (loaded.value.items.length === 0) return 'empty';
	// Shuffle first so the player keeps the original order to restore.
	if (options.shuffle) player.setShuffle(true);
	await player.playFromTracks(loaded.value.items, 0, 'queue', 0, {
		kind: 'genre',
		id: detail.id,
		title: detail.name,
		href: `/genre/${detail.id}`
	});
	return 'played';
}

/** Play an artist from its first song without opening the artist page. */
export async function playArtistById(artistId: string): Promise<boolean> {
	const loaded = await loadCached<ArtistDetail>(
		fetch,
		`/artists/${encodeURIComponent(artistId)}`
	);
	if (loaded.state !== 'ok') return false;
	return (await playArtistDetail(loaded.value)) === 'played';
}

/** Play a genre from its first song without opening the genre page. */
export async function playGenreById(genreId: string): Promise<boolean> {
	const loaded = await loadCached<GenreDetail>(
		fetch,
		`/genres/${encodeURIComponent(genreId)}`
	);
	if (loaded.state !== 'ok') return false;
	return (await playGenreDetail(loaded.value)) === 'played';
}
