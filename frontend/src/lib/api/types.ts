export interface ListResponse<T> {
	items: T[];
	offset: number;
	limit: number;
	total: number;
	hasMore: boolean;
	syncedAt: string;
}

export interface ArtistRef {
	id: string;
	name: string;
}

export interface AlbumRef {
	id: string;
	title: string;
}

export interface GenreRef {
	id: string;
	name: string;
}

export interface Track {
	id: string;
	title: string;
	artist: ArtistRef | null;
	album: AlbumRef | null;
	discNumber: number;
	trackNumber: number;
	durationMs: number;
	genres: GenreRef[];
	favorite: boolean;
	played: boolean;
	playCount: number;
	lastPlayedAt: string | null;
	/** Library-added date; null when Jellyfin gives none. Never show it as a date. */
	addedAt: string | null;
}

export interface AlbumSummary {
	id: string;
	title: string;
	artist: ArtistRef | null;
	year: number | null;
	genres: GenreRef[];
	trackCount: number;
	durationMs: number;
	favorite: boolean;
	artUrl: string | null;
	/** Library-added date; null when Jellyfin gives none. Never show it as a date. */
	addedAt: string | null;
	played: boolean;
	playCount: number;
}

export interface AlbumDetail extends AlbumSummary {
	discCount: number;
	tracks: Track[];
	moreByArtist: AlbumSummary[];
	similar: AlbumSummary[];
}

export interface ArtistSummary {
	id: string;
	name: string;
	albumCount: number;
	trackCount: number;
	genres: GenreRef[];
	artUrl: string | null;
}

export interface ArtistDetail extends ArtistSummary {
	albums: AlbumSummary[];
	appearsOn: AlbumSummary[];
}

export interface GenreSummary {
	id: string;
	name: string;
	albumCount: number;
	trackCount: number;
}

export interface GenreDetail extends GenreSummary {
	albums: AlbumSummary[];
}

export interface SearchTop {
	type: 'artist' | 'album' | 'track' | 'genre';
	id: string;
	title: string;
	subtitle: string;
	artUrl: string | null;
}

export interface SearchResponse {
	query: string;
	partial: boolean;
	groups: {
		top: SearchTop | null;
		songs: Track[];
		albums: AlbumSummary[];
		artists: ArtistSummary[];
		genres: GenreSummary[];
	};
}

export interface UserRef {
	id: string;
	name: string;
}

export interface ServerRef {
	id: string;
	name: string;
	version: string;
}

export interface LibraryRef {
	id: string;
	name: string;
	trackCount: number;
	albumCount: number;
}

export interface OidcAvailability {
	enabled: boolean;
	providerName: string;
}

export interface OidcLinkStatus {
	enabled: boolean;
	providerName: string;
	linked: boolean;
	email: string;
	linkedAt: string | null;
}

export interface OidcSettings {
	enabled: boolean;
	providerName: string;
	issuerUrl: string;
	clientId: string;
	clientSecretSet: boolean;
	scopes: string;
	allowedEmails: string[];
	allowedGroups: string[];
	redirectUrl: string;
	quickConnectEnabled: boolean;
}

export interface OidcSettingsUpdate {
	enabled: boolean;
	providerName: string;
	issuerUrl: string;
	clientId: string;
	scopes: string;
	allowedEmails: string[];
	allowedGroups: string[];
	clientSecret?: string;
	clearClientSecret?: boolean;
}

export interface AuthState {
	jellyfinWebUrl?: string;
	authenticated: boolean;
	csrfToken: string | null;
	accountKey: string | null;
	expiresAt: string | null;
	user: UserRef | null;
	server: ServerRef | null;
	library: LibraryRef | null;
	quickConnectEnabled: boolean;
	oidc?: OidcAvailability;
}

export interface QuickConnectStart {
	flowId: string;
	code: string;
	expiresAt: string;
}

export interface QuickConnectStatus {
	state: 'pending' | 'authorized' | 'expired' | 'disabled';
	expiresAt: string;
}

export interface HomeContinue {
	type: 'track';
	id: string;
	trackId: string;
	albumId: string | null;
	title: string;
	subtitle: string;
	artUrl: string | null;
	positionMs: number;
	durationMs: number;
}

export interface HomeItem {
	type: 'album' | 'track' | 'artist' | 'genre';
	id: string;
	title: string;
	subtitle: string;
	artUrl: string | null;
}

export interface HomeShelf {
	id: string;
	kind: string;
	title: string;
	reason: string | null;
	signals: string[];
	dismissible: boolean;
	seeAll: string | null;
	items: HomeItem[];
}

export interface HomeResponse {
	generatedAt: string;
	revision: string;
	continue: HomeContinue | null;
	shelves: HomeShelf[];
	fallback: { label: string; href: string };
}

export interface RecommendationItem extends HomeItem {
	reason: string;
	signals: string[];
	/** Present only when the request used include=tracks. */
	track?: Track;
}

export interface RecommendationResponse {
	items: RecommendationItem[];
	generatedAt: string;
}

export interface FavoriteTrackResponse {
	favorite: boolean;
	track: Track;
}

export interface FavoriteAlbumResponse {
	favorite: boolean;
	album: AlbumSummary;
}

export type PlaybackAudioFormat =
	| 'mp3'
	| 'aac-adts'
	| 'aac-mp4'
	| 'alac-mp4'
	| 'flac'
	| 'opus-ogg'
	| 'vorbis-ogg'
	| 'opus-webm'
	| 'pcm-wav';

export interface PlaybackStartRequest {
	trackId: string;
	positionMs: number;
	requestId: string;
	audioFormats?: PlaybackAudioFormat[];
	preferCompatible?: boolean;
}

export interface PlaybackStartResponse {
	trackId: string;
	playSessionId: string;
	mediaSourceId: string;
	streamUrl: string;
	durationMs: number;
	playMethod: 'DirectPlay' | 'Transcode';
	rangeSupported: boolean;
	serverTimeMs: number;
	timebase: {
		id: string;
		startedAt: string;
		basePositionMs: number;
	};
	replaced: boolean;
}

export interface DownloadArt {
	id: string;
	version: string;
	url: string;
}

export interface DownloadTrackManifest {
	state: 'ready';
	trackId: string;
	renditionId: string;
	title: string;
	artist: ArtistRef | null;
	albumId: string | null;
	disc: number;
	no: number;
	durationMs: number;
	art: DownloadArt | null;
	bytes: number;
	sha256: string;
	etag: string;
	contentType: string;
	url: string;
}

export interface DownloadAlbumTrack {
	trackId: string;
	renditionId: string;
	disc: number;
	no: number;
	title: string;
	artist: ArtistRef | null;
	durationMs: number;
	bytes: number;
	sha256: string;
	etag: string;
	contentType: string;
	url: string;
}

export interface DownloadAlbumManifest {
	state: 'complete' | 'partial';
	albumId: string;
	title: string;
	artist: ArtistRef | null;
	year: number | null;
	art: DownloadArt | null;
	tracks: DownloadAlbumTrack[];
	missing: Array<{
		trackId: string;
		disc: number;
		no: number;
		title: string;
		durationMs: number;
		reason: 'unavailable';
	}>;
}

export interface PlaylistSummary {
	id: string;
	name: string;
	trackCount: number;
	owner: 'editable' | 'shared';
	canEdit: boolean;
	canDelete: boolean;
	isPublic: boolean | null;
	artUrls: string[];
	updatedAt: string;
}

export interface PlaylistEntry extends Track {
	entryId: string;
	position: number;
}

export interface PlaylistDetail extends PlaylistSummary {
	durationMs: number;
	isPublic: boolean;
	revision: string;
	tracks: PlaylistEntry[];
	offset: number;
	limit: number;
	total: number;
	hasMore: boolean;
	unavailableCount: number;
	syncedAt: string;
}

export interface PlaylistCreateRequest {
	name: string;
	trackIds?: string[];
	isPublic?: boolean;
}

export interface PlaylistUpdateRequest {
	name?: string;
	isPublic?: boolean;
	revision?: string;
}

export interface PlaylistAddTracksRequest {
	trackIds: string[];
	position?: number;
	revision?: string;
}

export interface PlaylistAddTracksResponse {
	added: number;
	trackCount: number;
}

export interface PlaylistMoveRequest {
	index: number;
	revision?: string;
}

export interface PlayContext {
	kind:
		| 'album'
		| 'playlist'
		| 'search'
		| 'shelf'
		| 'songs'
		| 'liked'
		| 'artist'
		| 'genre'
		| 'download'
		| 'similar'
		| 'queue';
	id?: string;
	title: string;
	href?: string;
}
