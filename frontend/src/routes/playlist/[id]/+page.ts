import type { PlaylistDetail } from '#lib/api/types.ts';
import { loadCached } from '#lib/cache/catalog.ts';
import type { PageLoad } from './$types';

export const load: PageLoad = async ({ fetch, params }) => {
	const detail = await loadCached<PlaylistDetail>(
		fetch,
		`/playlists/${encodeURIComponent(params.id)}?limit=100&offset=0`
	);
	return { id: params.id, detail };
};
