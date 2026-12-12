import { loadCached } from '#lib/cache/catalog.ts';
import type { HomeResponse } from '#lib/api/types.ts';
import type { PageLoad } from './$types';

export const load: PageLoad = async ({ fetch }) => {
	const home = await loadCached<HomeResponse>(fetch, '/home');
	return { home };
};
