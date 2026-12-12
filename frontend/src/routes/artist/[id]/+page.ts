import { loadCached } from '#lib/cache/catalog.ts';
import type { ArtistDetail } from '#lib/api/types.ts';
import type { PageLoad } from './$types';

export const load: PageLoad = async ({ fetch, params }) => {
	const artist = await loadCached<ArtistDetail>(fetch, `/artists/${encodeURIComponent(params.id)}`);
	return { artist };
};
