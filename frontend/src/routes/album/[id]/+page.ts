import { loadCached } from '#lib/cache/catalog.ts';
import type { AlbumDetail } from '#lib/api/types.ts';
import type { PageLoad } from './$types';

export const load: PageLoad = async ({ fetch, params }) => {
	const album = await loadCached<AlbumDetail>(fetch, `/albums/${encodeURIComponent(params.id)}`);
	return { album };
};
