import { loadCached } from '#lib/cache/catalog.ts';
import type { ArtistSummary, ListResponse } from '#lib/api/types.ts';
import type { PageLoad } from './$types';

const PAGE_SIZE = 100;
const MAX_PAGE = Math.floor(10000 / PAGE_SIZE) + 1;

function pageFrom(url: URL): number {
	const raw = Number(url.searchParams.get('page') ?? '1');
	return Number.isInteger(raw) && raw >= 1 && raw <= MAX_PAGE ? raw : 1;
}

export const load: PageLoad = async ({ fetch, url }) => {
	const page = pageFrom(url);
	const artists = await loadCached<ListResponse<ArtistSummary>>(
		fetch,
		`/artists?sort=name&order=asc&albumArtists=true&limit=${PAGE_SIZE}&offset=${(page - 1) * PAGE_SIZE}`
	);
	return { artists, page };
};
