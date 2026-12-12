import { loadCached, type CachedLoaded } from '#lib/cache/catalog.ts';
import { query } from '#lib/api/client.ts';
import type {
	AlbumSummary,
	ArtistSummary,
	GenreSummary,
	ListResponse,
	SearchResponse,
	Track
} from '#lib/api/types.ts';
import type { PageLoad } from './$types';

const types = new Set(['all', 'songs', 'albums', 'artists', 'genres']);
const PAGE_SIZE = 100;
const MAX_PAGE = Math.floor(10000 / PAGE_SIZE) + 1;

function pageFrom(url: URL): number {
	const raw = Number(url.searchParams.get('page') ?? '1');
	return Number.isInteger(raw) && raw >= 1 && raw <= MAX_PAGE ? raw : 1;
}

export type ScopedSearch =
	| { kind: 'songs'; result: CachedLoaded<ListResponse<Track>> }
	| { kind: 'albums'; result: CachedLoaded<ListResponse<AlbumSummary>> }
	| { kind: 'artists'; result: CachedLoaded<ListResponse<ArtistSummary>> }
	| { kind: 'genres'; result: CachedLoaded<ListResponse<GenreSummary>> };

export const load: PageLoad = async ({ fetch, url }) => {
	const q = (url.searchParams.get('q') ?? '').trim().slice(0, 120);
	const requested = url.searchParams.get('type') ?? 'all';
	const type = types.has(requested) ? requested : 'all';
	const page = type === 'all' ? 1 : pageFrom(url);
	const offset = (page - 1) * PAGE_SIZE;

	if (q && type !== 'all') {
		let scoped: ScopedSearch;
		if (type === 'songs') {
			scoped = {
				kind: 'songs',
				result: await loadCached<ListResponse<Track>>(
					fetch,
					`/tracks${query({ q, sort: 'title', order: 'asc', limit: PAGE_SIZE, offset })}`
				)
			};
		} else if (type === 'albums') {
			scoped = {
				kind: 'albums',
				result: await loadCached<ListResponse<AlbumSummary>>(
					fetch,
					`/albums${query({ q, sort: 'title', order: 'asc', limit: PAGE_SIZE, offset })}`
				)
			};
		} else if (type === 'artists') {
			scoped = {
				kind: 'artists',
				result: await loadCached<ListResponse<ArtistSummary>>(
					fetch,
					`/artists${query({ q, sort: 'name', order: 'asc', limit: PAGE_SIZE, offset })}`
				)
			};
		} else {
			scoped = {
				kind: 'genres',
				result: await loadCached<ListResponse<GenreSummary>>(
					fetch,
					`/genres${query({ q, limit: PAGE_SIZE, offset })}`
				)
			};
		}
		return { q, type, page, search: null, scoped };
	}

	const limit = type === 'all' ? 12 : 20;
	const search = q
		? await loadCached<SearchResponse>(fetch, `/search${query({ q, type, limit })}`)
		: null;

	return { q, type, page: 1, search, scoped: null };
};
