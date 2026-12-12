import { loadCached } from '#lib/cache/catalog.ts';
import type { ListResponse, Track } from '#lib/api/types.ts';
import type { PageLoad } from './$types';

const PAGE_SIZE = 100;
const MAX_PAGE = Math.floor(10000 / PAGE_SIZE) + 1;

function pageFrom(url: URL): number {
	const raw = Number(url.searchParams.get('page') ?? '1');
	return Number.isInteger(raw) && raw >= 1 && raw <= MAX_PAGE ? raw : 1;
}

export const load: PageLoad = async ({ fetch, url }) => {
	const page = pageFrom(url);
	const liked = await loadCached<ListResponse<Track>>(
		fetch,
		`/tracks?favorite=true&sort=title&order=asc&limit=${PAGE_SIZE}&offset=${(page - 1) * PAGE_SIZE}`
	);
	return { liked, page };
};
