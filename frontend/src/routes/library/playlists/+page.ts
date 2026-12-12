import { query } from '#lib/api/client.ts';
import type { ListResponse, PlaylistSummary, Track } from '#lib/api/types.ts';
import { loadCached } from '#lib/cache/catalog.ts';
import type { PageLoad } from './$types';

const PAGE_SIZE = 60;
const MAX_PAGE = Math.floor(10000 / PAGE_SIZE) + 1;

function pageFrom(url: URL): number {
	const raw = Number(url.searchParams.get('page') ?? '1');
	return Number.isInteger(raw) && raw >= 1 && raw <= MAX_PAGE ? raw : 1;
}

export const load: PageLoad = async ({ fetch, url }) => {
	const sort = url.searchParams.get('sort') === 'created' ? 'created' : 'name';
	const rawOrder = url.searchParams.get('order');
	const order =
		rawOrder === 'desc' || rawOrder === 'asc'
			? rawOrder
			: sort === 'created'
				? 'desc'
				: 'asc';
	const page = pageFrom(url);
	const [playlists, liked] = await Promise.all([
		loadCached<ListResponse<PlaylistSummary>>(
			fetch,
			`/playlists${query({
				sort,
				order,
				limit: PAGE_SIZE,
				offset: (page - 1) * PAGE_SIZE,
				art: 1
			})}`
		),
		loadCached<ListResponse<Track>>(
			fetch,
			'/tracks?favorite=true&sort=title&order=asc&limit=1&offset=0'
		)
	]);
	return {
		playlists,
		likedTotal: liked.state === 'ok' ? liked.value.total : null,
		sort,
		order,
		page
	};
};
