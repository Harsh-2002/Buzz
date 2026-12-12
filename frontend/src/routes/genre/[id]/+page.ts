import { loadCached } from '#lib/cache/catalog.ts';
import type { GenreDetail } from '#lib/api/types.ts';
import type { PageLoad } from './$types';

export const load: PageLoad = async ({ fetch, params }) => {
	const genre = await loadCached<GenreDetail>(fetch, `/genres/${encodeURIComponent(params.id)}`);
	return { genre };
};
