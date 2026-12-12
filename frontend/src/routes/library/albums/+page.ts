import { loadCached } from '#lib/cache/catalog.ts';
import { query } from '#lib/api/client.ts';
import type { AlbumSummary, ListResponse } from '#lib/api/types.ts';
import type { PageLoad } from './$types';

const sorts = new Set(['title', 'added', 'year', 'played']);
const PAGE_SIZE = 100;
const MAX_PAGE = Math.floor(10000 / PAGE_SIZE) + 1;

function pageFrom(url: URL): number {
	const raw = Number(url.searchParams.get('page') ?? '1');
	return Number.isInteger(raw) && raw >= 1 && raw <= MAX_PAGE ? raw : 1;
}

export const load: PageLoad = async ({ fetch, url }) => {
	const sort = url.searchParams.get('sort') ?? 'title';
	const order = url.searchParams.get('order') === 'desc' ? 'desc' : 'asc';
	const safeSort = sorts.has(sort) ? sort : 'title';
	const page = pageFrom(url);
	const albums = await loadCached<ListResponse<AlbumSummary>>(
		fetch,
		`/albums${query({
			sort: safeSort,
			order,
			limit: PAGE_SIZE,
			offset: (page - 1) * PAGE_SIZE
		})}`
	);

	return { albums, sort: safeSort, order, page };
};
