import { createHash } from 'node:crypto';
import { albumArtUrl, artistIdForTrack, stateFor, trackDto, trackVisible } from './model.mjs';

const PLAYLIST_ID = /^pl-[0-9a-f]{12}$/;
const ENTRY_ID = /^ple-[0-9a-f]{12}$/;
const REVISION = /^rev-[0-9a-f]{12}$/;
const CONTROL = /\p{Cc}/u;

const MAX_CREATE_TRACKS = 500;
const MAX_ADD_TRACKS = 100;
const MAX_PAGE = 100;
const SUGGEST_DEFAULT = 12;
const SUGGEST_MAX = 20;
const SUGGEST_EXCLUDE_MAX = 100;

function digest(value) {
	return createHash('sha256').update(value).digest('hex');
}

function playlistAppId(playlist) {
	return `pl-${digest(`playlist\0fixture\0${playlist.ownerId}\0${playlist.seq}`).slice(0, 12)}`;
}

function entryAppId(playlist, entry) {
	return `ple-${digest(
		`playlist-entry\0fixture\0${playlistAppId(playlist)}\0${entry.entryId}`
	).slice(0, 12)}`;
}

export function createPlaylistFixture(model, deps) {
	const {
		ensureMethod, fail, readJson, requireCsrf, writeEmpty, writeJson
	} = deps;

	const playlists = new Map();
	let nextPlaylist = 0;
	let nextEntry = 0;
	const createLog = [];

	function findById(id) {
		for (const playlist of playlists.values()) {
			if (playlistAppId(playlist) === id) return playlist;
		}
		return null;
	}

	function visible(playlist, userId) {
		return playlist.ownerId === userId || playlist.public || playlist.shares.has(userId);
	}

	function canDelete(playlist, userId) {
		return playlist.ownerId === userId;
	}

	function revision(playlist, state) {
		const hash = digest(
			`${playlist.name}\0${playlist.public ? 'true' : 'false'}\0${visibleEntries(playlist, state)
				.map((entry) => entryAppId(playlist, entry))
				.join('\0')}`
		);
		return `rev-${hash.slice(0, 12)}`;
	}

	function visibleEntries(playlist, state) {
		return playlist.entries.filter((entry) => {
			const track = model.tracks.get(entry.trackId);
			return track && trackVisible(track, state);
		});
	}

	function artUrls(playlist, state) {
		const urls = [];
		const seen = new Set();
		for (const entry of visibleEntries(playlist, state).slice(0, 4)) {
			const track = model.tracks.get(entry.trackId);
			if (!track?.albumId || seen.has(track.albumId)) continue;
			const album = model.albums.get(track.albumId);
			if (!album || album.artTag === null) continue;
			seen.add(album.id);
			urls.push(albumArtUrl(album, 320));
		}
		return urls;
	}

	function summary(playlist, state, userId, withArt, isPublic = null) {
		const deleted = canDelete(playlist, userId);
		return {
			id: playlistAppId(playlist),
			name: playlist.name,
			trackCount: playlist.entries.length,
			owner: deleted ? 'editable' : 'shared',
			canEdit: deleted,
			canDelete: deleted,
			isPublic,
			artUrls: withArt ? artUrls(playlist, state) : [],
			updatedAt: playlist.updatedAt
		};
	}

	function detail(playlist, state, userId, offset, limit) {
		const visibleList = visibleEntries(playlist, state);
		const deleted = canDelete(playlist, userId);
		const page = visibleList.slice(offset, offset + limit);
		let durationMs = 0;
		for (const entry of visibleList) durationMs += model.tracks.get(entry.trackId).durationMs;
		return {
			id: playlistAppId(playlist),
			name: playlist.name,
			trackCount: playlist.entries.length,
			durationMs,
			owner: deleted ? 'editable' : 'shared',
			canEdit: deleted,
			canDelete: deleted,
			isPublic: playlist.public,
			revision: revision(playlist, state),
			artUrls: artUrls(playlist, state),
			tracks: page.map((entry, index) => ({
				...trackDto(model, state, model.tracks.get(entry.trackId)),
				entryId: entryAppId(playlist, entry),
				position: offset + index
			})),
			offset,
			limit,
			total: visibleList.length,
			hasMore: offset + page.length < visibleList.length,
			// Jellyfin filters playlist entries by user visibility before
			// returning them, so a hidden entry is absent rather than counted.
			unavailableCount: 0,
			syncedAt: new Date().toISOString()
		};
	}

	function requirePlaylist(routeId, userId) {
		if (!PLAYLIST_ID.test(routeId)) fail(400, 'invalid_id', 'Check the request.');
		const playlist = findById(routeId);
		if (!playlist || !visible(playlist, userId)) fail(404, 'not_found', 'Not found.');
		return playlist;
	}

	function requireEntry(playlist, entryId) {
		if (!ENTRY_ID.test(entryId)) fail(400, 'invalid_id', 'Check the request.');
		for (const entry of playlist.entries) {
			if (entryAppId(playlist, entry) === entryId) return entry;
		}
		fail(404, 'not_found', 'This playlist changed. Refresh it.');
	}

	function validateName(value) {
		if (typeof value !== 'string') fail(400, 'invalid_request', 'Give the playlist a name.', { field: 'name' });
		const name = value.trim();
		if ([...name].length < 1 || [...name].length > 100 || CONTROL.test(name)) {
			fail(400, 'invalid_request', 'Give the playlist a name of 1–100 characters.', { field: 'name' });
		}
		return name;
	}

	function validateRevision(raw) {
		if (raw === undefined || raw === null || raw === '') return '';
		if (typeof raw !== 'string' || !REVISION.test(raw)) {
			fail(400, 'invalid_request', 'Invalid revision.', { field: 'revision' });
		}
		return raw;
	}

	function checkRevision(supplied, playlist, state) {
		if (supplied && supplied !== revision(playlist, state)) {
			fail(409, 'conflict', 'This playlist changed. Review and try again.');
		}
	}

	function resolveTracks(trackIds, state) {
		if (!Array.isArray(trackIds)) fail(400, 'invalid_request', 'Check the request.', { field: 'trackIds' });
		const tracks = [];
		for (const trackId of trackIds) {
			if (typeof trackId !== 'string' || !/^trk-/.test(trackId) || !/^[A-Za-z0-9_-]{1,128}$/.test(trackId)) {
				fail(400, 'invalid_id', 'Check the request.');
			}
			const track = model.tracks.get(trackId);
			if (!track || !trackVisible(track, state)) fail(404, 'not_found', 'Not found.');
			tracks.push(track);
		}
		return tracks;
	}

	function pageParams(url, fallback) {
		const rawOffset = url.searchParams.get('offset');
		const rawLimit = url.searchParams.get('limit');
		const offset = rawOffset === null ? 0 : Number(rawOffset);
		const limit = rawLimit === null || rawLimit === '' ? fallback : Number(rawLimit);
		if (!Number.isInteger(offset) || offset < 0 || offset > 10000) {
			fail(400, 'invalid_request', 'Check the request.');
		}
		if (!Number.isInteger(limit) || limit < 1) fail(400, 'invalid_request', 'Check the request.');
		return { offset, limit: Math.min(limit, MAX_PAGE) };
	}

	// Mirrors GET /playlists/{id}/suggestions: songs the caller can see that
	// share artists or genres with the playlist, never one already in it, at
	// most two per artist, each with a reason and signals computed from the
	// playlist's own tracks. The fixture is deterministic and non-personal.
	function suggestions(playlist, state, url) {
		const rawLimit = url.searchParams.get('limit');
		let limit = SUGGEST_DEFAULT;
		if (rawLimit !== null) {
			const parsed = Number(rawLimit);
			if (!Number.isInteger(parsed) || parsed < 1) {
				fail(400, 'invalid_request', 'Invalid limit.', { field: 'limit' });
			}
			limit = Math.min(parsed, SUGGEST_MAX);
		}
		const excluded = new Set();
		const rawExclude = (url.searchParams.get('exclude') ?? '').split(',').map((v) => v.trim()).filter(Boolean);
		if (rawExclude.length > SUGGEST_EXCLUDE_MAX) {
			fail(400, 'invalid_request', 'Too many exclusions.', { field: 'exclude' });
		}
		for (const id of rawExclude) {
			if (!/^[A-Za-z0-9_-]{1,128}$/.test(id)) {
				fail(400, 'invalid_id', 'Invalid exclusion.', { field: 'exclude' });
			}
			excluded.add(id);
		}
		const seeds = visibleEntries(playlist, state).map((entry) => model.tracks.get(entry.trackId));
		const reason = `Fits \u201c${playlist.name}\u201d.`;
		const base = { items: [], generatedAt: new Date().toISOString() };
		if (seeds.length === 0) return base;
		const inPlaylist = new Set(seeds.map((track) => track.id));
		const artistCount = new Map();
		const genreCount = new Map();
		const genresOf = (track) => {
			if (track.genreIds.length) return track.genreIds;
			return (track.albumId && model.albums.get(track.albumId)?.genreIds) || [];
		};
		for (const track of seeds) {
			const album = track.albumId ? model.albums.get(track.albumId) : null;
			const artist = artistIdForTrack(track, album);
			if (artist) artistCount.set(artist, (artistCount.get(artist) ?? 0) + 1);
			for (const genre of genresOf(track)) genreCount.set(genre, (genreCount.get(genre) ?? 0) + 1);
		}
		const candidates = [];
		for (const track of model.tracks.values()) {
			if (!trackVisible(track, state) || inPlaylist.has(track.id) || excluded.has(track.id)) continue;
			const album = track.albumId ? model.albums.get(track.albumId) : null;
			const artist = artistIdForTrack(track, album);
			const dto = trackDto(model, state, track);
			const signals = [];
			let score = 0;
			if (artist && artistCount.has(artist)) {
				score += 2 * artistCount.get(artist);
				signals.push(`More from ${dto.artist?.name ?? 'an artist in this playlist'}`);
			}
			let bestGenre = null;
			for (const genre of genresOf(track)) {
				const n = genreCount.get(genre) ?? 0;
				if (n > 0 && (!bestGenre || n > bestGenre.n)) bestGenre = { genre, n };
			}
			if (bestGenre) {
				score += bestGenre.n;
				const name = model.genres.get(bestGenre.genre)?.name;
				signals.push(name ? `Shared genre: ${name}` : 'Shares a genre with this playlist');
			}
			if (signals.length === 0) continue;
			candidates.push({ track, album, artist, dto, signals, score });
		}
		candidates.sort((a, b) => b.score - a.score || (a.track.id < b.track.id ? -1 : 1));
		const perArtist = new Map();
		for (const candidate of candidates) {
			if (base.items.length >= limit) break;
			const key = candidate.artist ?? candidate.track.id;
			if ((perArtist.get(key) ?? 0) >= 2) continue;
			perArtist.set(key, (perArtist.get(key) ?? 0) + 1);
			base.items.push({
				type: 'track',
				id: candidate.dto.id,
				title: candidate.dto.title,
				subtitle: [candidate.dto.artist?.name, candidate.dto.album?.title].filter(Boolean).join(' \u00b7 ') || 'Song',
				artUrl: candidate.album ? albumArtUrl(candidate.album, 320) : null,
				reason,
				signals: candidate.signals.slice(0, 3),
				track: candidate.dto
			});
		}
		return base;
	}

	async function handle(req, res, url, route, session) {
		const state = stateFor(model, session.userId);
		const userId = session.userId;

		if (route === '/playlists') {
			if (req.method === 'GET') {
				ensureMethod(req, ['GET']);
				const params = pageParams(url, 60);
				const sort = url.searchParams.get('sort') ?? 'name';
				if (!['name', 'created'].includes(sort)) {
					fail(400, 'invalid_request', 'Check the request.', { field: 'sort' });
				}
				const artRaw = url.searchParams.get('art') ?? '0';
				if (!['0', '1'].includes(artRaw)) {
					fail(400, 'invalid_request', 'Check the request.', { field: 'art' });
				}
				const order = url.searchParams.get('order') ?? (sort === 'created' ? 'desc' : 'asc');
				if (!['asc', 'desc'].includes(order)) {
					fail(400, 'invalid_request', 'Check the request.', { field: 'order' });
				}
				const withArt = artRaw === '1';
				const items = [...playlists.values()]
					.filter((playlist) => visible(playlist, userId))
					.sort((a, b) => {
						let key;
						if (sort === 'created') {
							key = a.createdAt.localeCompare(b.createdAt);
						} else {
							const left = a.name.toLowerCase();
							const right = b.name.toLowerCase();
							key = left < right ? -1 : left > right ? 1 : 0;
						}
						if (order === 'desc') key = -key;
						return key || a.id.localeCompare(b.id);
					});
				const page = items.slice(params.offset, params.offset + params.limit);
				writeJson(res, 200, {
					items: page.map((playlist) => summary(playlist, state, userId, withArt)),
					offset: params.offset,
					limit: params.limit,
					total: items.length,
					hasMore: params.offset + page.length < items.length,
					syncedAt: new Date().toISOString()
				});
				return;
			}
			if (req.method === 'POST') {
				requireCsrf(req, session);
				const body = await readJson(req);
				const name = validateName(body.name);
				const trackIds = body.trackIds ?? [];
				if (!Array.isArray(trackIds)) fail(400, 'invalid_request', 'Check the request.', { field: 'trackIds' });
				if (trackIds.length > MAX_CREATE_TRACKS) {
					fail(413, 'body_too_large', 'A playlist can hold 500 songs here.', { field: 'trackIds' });
				}
				const tracks = resolveTracks(trackIds, state);
				if (body.isPublic !== undefined && body.isPublic !== null && typeof body.isPublic !== 'boolean') {
					fail(400, 'invalid_request', 'Check the request.', { field: 'isPublic' });
				}
				const isPublic = body.isPublic === true;
				const now = new Date().toISOString();
				nextPlaylist += 1;
				const playlist = {
					id: `jf-playlist-${nextPlaylist}`,
					seq: nextPlaylist,
					name,
					ownerId: userId,
					public: isPublic,
					shares: new Map(),
					entries: tracks.map((track) => {
						nextEntry += 1;
						return { entryId: `jf-playlist-entry-${nextEntry}`, trackId: track.id };
					}),
					createdAt: now,
					updatedAt: now
				};
				playlists.set(playlist.id, playlist);
				createLog.push({ name, ids: trackIds, isPublic });
				writeJson(res, 201, summary(playlist, state, userId, true, isPublic));
				return;
			}
			ensureMethod(req, ['GET', 'POST']);
		}

		const suggest = route.match(/^\/playlists\/([^/]+)\/suggestions$/);
		if (suggest) {
			ensureMethod(req, ['GET']);
			const target = requirePlaylist(suggest[1], userId);
			writeJson(res, 200, suggestions(target, state, url));
			return;
		}

		const match = route.match(/^\/playlists\/([^/]+)(\/tracks(?:\/([^/]+))?(?:\/position)?)?$/);
		if (!match) fail(404, 'not_found', 'Not found.');
		const playlistId = match[1];
		const subpath = match[2] ?? '';
		const entryId = match[3];

		const playlist = requirePlaylist(playlistId, userId);

		if (subpath === '') {
			if (req.method === 'GET') {
				ensureMethod(req, ['GET']);
				const params = pageParams(url, 100);
				writeJson(res, 200, detail(playlist, state, userId, params.offset, params.limit));
				return;
			}
			if (req.method === 'PUT') {
				requireCsrf(req, session);
				if (!canDelete(playlist, userId)) fail(403, 'forbidden', 'Forbidden.');
				const body = await readJson(req);
				const hasName = body.name !== undefined && body.name !== null;
				const hasPublic = body.isPublic !== undefined && body.isPublic !== null;
				if (!hasName && !hasPublic) {
					fail(400, 'invalid_request', 'Change the name or visibility.');
				}
				checkRevision(validateRevision(body.revision), playlist, state);
				if (hasName) playlist.name = validateName(body.name);
				if (hasPublic) {
					if (typeof body.isPublic !== 'boolean') {
						fail(400, 'invalid_request', 'Check the request.', { field: 'isPublic' });
					}
					playlist.public = body.isPublic;
				}
				playlist.updatedAt = new Date().toISOString();
				const deleted = canDelete(playlist, userId);
				writeJson(res, 200, {
					...summary(playlist, state, userId, false, playlist.public),
					canDelete: deleted
				});
				return;
			}
			if (req.method === 'DELETE') {
				requireCsrf(req, session);
				if (!canDelete(playlist, userId)) fail(403, 'forbidden', 'Only the playlist owner can delete it.');
				checkRevision(validateRevision(url.searchParams.get('revision')), playlist, state);
				playlists.delete(playlist.id);
				writeEmpty(res, 204);
				return;
			}
			ensureMethod(req, ['GET', 'PUT', 'DELETE']);
		}

		if (subpath === '/tracks') {
			if (req.method === 'POST') {
				requireCsrf(req, session);
				if (!canDelete(playlist, userId)) fail(403, 'forbidden', 'Forbidden.');
				const body = await readJson(req);
				const trackIds = body.trackIds ?? [];
				if (!Array.isArray(trackIds) || trackIds.length === 0) {
					fail(400, 'invalid_request', 'Choose at least one song.', { field: 'trackIds' });
				}
				if (trackIds.length > MAX_ADD_TRACKS) {
					fail(413, 'body_too_large', 'Add at most 100 songs at a time.', { field: 'trackIds' });
				}
				checkRevision(validateRevision(body.revision), playlist, state);
				const tracks = resolveTracks(trackIds, state);
				if (playlist.entries.length + tracks.length > MAX_CREATE_TRACKS) {
					fail(400, 'invalid_request', 'A playlist can hold 500 songs here.', { field: 'trackIds' });
				}
				const visibleList = visibleEntries(playlist, state);
				let fullIndex = playlist.entries.length;
				if (body.position !== undefined && body.position !== null) {
					if (!Number.isInteger(body.position) || body.position < 0 || body.position > visibleList.length) {
						fail(400, 'invalid_request', 'Position is out of range.', { field: 'position' });
					}
					if (visibleList.length !== playlist.entries.length) {
						fail(409, 'conflict', 'This playlist has songs outside your library. Add songs at the end, or edit it in Jellyfin.');
					}
					if (body.position < visibleList.length) {
						fullIndex = playlist.entries.indexOf(visibleList[body.position]);
					}
				}
				const added = tracks.map((track) => {
					nextEntry += 1;
					return { entryId: `jf-playlist-entry-${nextEntry}`, trackId: track.id };
				});
				const tail = playlist.entries.slice(fullIndex);
				playlist.entries = [...playlist.entries.slice(0, fullIndex), ...added, ...tail];
				// Jellyfin recomputes PlaylistItemId when entries are inserted.
				for (const entry of playlist.entries) {
					nextEntry += 1;
					entry.entryId = `jf-playlist-entry-${nextEntry}`;
				}
				playlist.updatedAt = new Date().toISOString();
				writeJson(res, 200, { added: added.length, trackCount: playlist.entries.length });
				return;
			}
			ensureMethod(req, ['POST', 'DELETE']);
		}

		if (subpath.startsWith('/tracks/') && !subpath.endsWith('/position') && req.method === 'DELETE') {
			requireCsrf(req, session);
			if (!canDelete(playlist, userId)) fail(403, 'forbidden', 'Forbidden.');
			checkRevision(validateRevision(url.searchParams.get('revision')), playlist, state);
			if (entryId === undefined) fail(400, 'invalid_id', 'Check the request.');
			const entry = requireEntry(playlist, entryId);
			playlist.entries = playlist.entries.filter((candidate) => candidate !== entry);
			playlist.updatedAt = new Date().toISOString();
			writeEmpty(res, 204);
			return;
		}

		if (subpath.endsWith('/position') && entryId !== undefined) {
			ensureMethod(req, ['PUT']);
			requireCsrf(req, session);
			if (!canDelete(playlist, userId)) fail(403, 'forbidden', 'Forbidden.');
			const body = await readJson(req);
			checkRevision(validateRevision(body.revision), playlist, state);
			if (!Number.isInteger(body.index)) {
				fail(400, 'invalid_request', 'Choose a position.', { field: 'index' });
			}
			const entry = requireEntry(playlist, entryId);
			const visibleList = visibleEntries(playlist, state);
			const targetVisible = visibleList.indexOf(entry);
			if (targetVisible < 0) fail(404, 'not_found', 'This playlist changed. Refresh it.');
			if (body.index < 0 || body.index >= visibleList.length) {
				fail(400, 'invalid_request', 'Position is out of range.', { field: 'index' });
			}
			if (visibleList.length !== playlist.entries.length) {
				fail(409, 'conflict', 'This playlist has songs outside your library. Edit it in Jellyfin to change its order.');
			}
			const remaining = playlist.entries.filter((candidate) => candidate !== entry);
			const newVisible = visibleList.filter((candidate) => candidate !== entry);
			newVisible.splice(body.index, 0, entry);
			const successor = newVisible[body.index + 1] ?? null;
			let destination = remaining.length;
			if (successor) {
				const found = remaining.indexOf(successor);
				if (found >= 0) destination = found;
			}
			remaining.splice(destination, 0, entry);
			playlist.entries = remaining;
			playlist.updatedAt = new Date().toISOString();
			writeEmpty(res, 204);
			return;
		}

		fail(404, 'not_found', 'Not found.');
	}

	return {
		handle,
		sharePlaylist(playlistId, targetUserId, canEdit = false) {
			if (!PLAYLIST_ID.test(playlistId)) return false;
			const playlist = findById(playlistId);
			if (!playlist) return false;
			playlist.shares.set(targetUserId, canEdit === true);
			return true;
		},
		createLog() {
			return createLog.map((entry) => ({ ...entry }));
		}
	};
}
