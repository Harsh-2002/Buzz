export type RouteSkeletonKind =
	| 'auth'
	| 'home'
	| 'album'
	| 'artist'
	| 'genre'
	| 'playlist'
	| 'tracks'
	| 'albums'
	| 'artists'
	| 'genres'
	| 'queue'
	| 'radio'
	| 'party'
	| 'search'
	| 'settings'
	| 'now-playing'
	| 'generic';

/** Pick the closest page skeleton for a route while its data loads. */
export function routeSkeletonKind(pathname: string): RouteSkeletonKind {
	if (pathname === '/') return 'home';
	if (pathname === '/queue') return 'queue';
	if (pathname === '/radio' || pathname === '/radio/') return 'radio';
	if (pathname === '/party' || pathname === '/party/') return 'party';
	if (pathname === '/search') return 'search';
	if (pathname === '/settings') return 'settings';
	if (pathname === '/now-playing') return 'now-playing';
	if (pathname === '/setup') return 'auth';
	if (pathname.startsWith('/album/')) return 'album';
	if (pathname.startsWith('/artist/')) return 'artist';
	if (pathname.startsWith('/genre/')) return 'genre';
	if (pathname.startsWith('/playlist/')) return 'playlist';
	if (pathname === '/library/liked' || pathname === '/library/songs') return 'tracks';
	if (pathname === '/library/albums') return 'albums';
	if (pathname === '/library/artists') return 'artists';
	if (pathname === '/library/genres') return 'genres';
	if (pathname === '/library/playlists') return 'albums';
	if (pathname === '/library/downloads') return 'tracks';
	return 'generic';
}
