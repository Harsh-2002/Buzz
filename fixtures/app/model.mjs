import { createHash } from 'node:crypto';

const collator = new Intl.Collator('en', { sensitivity: 'base', numeric: true });

export function normalizeText(value) {
	return String(value ?? '')
		.normalize('NFKD')
		.replace(/[\u0300-\u036f]/g, '')
		.toLowerCase()
		.trim();
}

function compareText(a, b) {
	return collator.compare(a ?? '', b ?? '');
}

export function stateFor(model, userId) {
	return model.userState.get(userId);
}

export function albumVisible(album, state) {
	return !state.hidden.has(album.id);
}

export function trackVisible(track, state) {
	return !state.hidden.has(track.id) && (track.albumId === null || !state.hidden.has(track.albumId));
}

export function visibleAlbums(model, state) {
	return [...model.albums.values()].filter((album) => albumVisible(album, state));
}

export function visibleTracks(model, state) {
	return [...model.tracks.values()].filter((track) => trackVisible(track, state));
}

export function albumTracks(model, state, album) {
	return album.trackIds
		.map((trackId) => model.tracks.get(trackId))
		.filter((track) => track && trackVisible(track, state))
		.sort(
			(a, b) =>
				a.discNumber - b.discNumber ||
				a.trackNumber - b.trackNumber ||
				compareText(a.title, b.title) ||
				compareText(a.id, b.id)
		);
}

export function artistIdForTrack(track, album) {
	return track.artistIds[0] ?? album?.artistId ?? null;
}

export function playState(state, trackId) {
	return state.plays.get(trackId);
}

export function albumArtUrl(album, width = 320) {
	if (album?.artTag === null || album?.artTag === undefined) return null;
	return `/api/v1/art/${album.id}?w=${width}&v=${encodeURIComponent(album.artTag)}`;
}

export function artistArtUrl(model, state, artistId, width = 320) {
	const artist = model.artists.get(artistId);
	const chosen = artist?.artAlbumId ? model.albums.get(artist.artAlbumId) : null;
	if (chosen && albumVisible(chosen, state) && chosen.artTag !== null) {
		return albumArtUrl(chosen, width);
	}
	const direct = visibleAlbums(model, state)
		.filter((album) => album.artistId === artistId && album.artTag !== null)
		.sort((a, b) => compareText(a.title, b.title) || compareText(a.id, b.id));
	if (direct[0]) return albumArtUrl(direct[0], width);
	const featured = visibleAlbums(model, state)
		.filter(
			(album) =>
				album.artTag !== null &&
				albumTracks(model, state, album).some(
					(track) => artistIdForTrack(track, album) === artistId
				)
		)
		.sort((a, b) => compareText(a.title, b.title) || compareText(a.id, b.id));
	return featured[0] ? albumArtUrl(featured[0], width) : null;
}

function albumAggregate(model, state, album) {
	const tracks = albumTracks(model, state, album);
	let playCount = 0;
	let lastPlayedAt = null;
	for (const track of tracks) {
		const play = playState(state, track.id);
		if (!play) continue;
		playCount += play.playCount;
		if (play.lastPlayedAt && (!lastPlayedAt || play.lastPlayedAt > lastPlayedAt)) {
			lastPlayedAt = play.lastPlayedAt;
		}
	}
	return {
		tracks,
		trackCount: tracks.length,
		durationMs: tracks.reduce((sum, track) => sum + track.durationMs, 0),
		playCount,
		lastPlayedAt,
		played: tracks.some((track) => playState(state, track.id)?.played)
	};
}

export function trackDto(model, state, track) {
	const album =
		track.albumId && !state.hidden.has(track.albumId) ? model.albums.get(track.albumId) : null;
	const artistId = artistIdForTrack(track, album);
	const artist = artistId ? model.artists.get(artistId) : null;
	const play = playState(state, track.id);
	return {
		id: track.id,
		title: track.title,
		artist: artist ? { id: artist.id, name: artist.name } : null,
		album: album ? { id: album.id, title: album.title } : null,
		discNumber: track.discNumber,
		trackNumber: track.trackNumber,
		durationMs: track.durationMs,
		genres: track.genreIds
			.map((genreId) => model.genres.get(genreId))
			.filter(Boolean)
			.map((genre) => ({ id: genre.id, name: genre.name })),
		favorite: state.favoriteTracks.has(track.id),
		played: play?.played ?? false,
		playCount: play?.playCount ?? 0,
		lastPlayedAt: play?.lastPlayedAt ?? null,
		addedAt: track.addedAt ?? model.syncedAt
	};
}

export function albumSummary(model, state, album) {
	const aggregate = albumAggregate(model, state, album);
	const artist = album.artistId ? model.artists.get(album.artistId) : null;
	return {
		id: album.id,
		title: album.title,
		artist: artist ? { id: artist.id, name: artist.name } : null,
		year: album.year,
		genres: album.genreIds
			.map((genreId) => model.genres.get(genreId))
			.filter(Boolean)
			.map((genre) => ({ id: genre.id, name: genre.name })),
		trackCount: aggregate.trackCount,
		durationMs: aggregate.durationMs,
		favorite: state.favoriteAlbums.has(album.id),
		artUrl: albumArtUrl(album, 320),
		addedAt: album.addedAt,
		played: aggregate.played,
		playCount: aggregate.playCount
	};
}

export function albumDetail(model, state, album) {
	const summary = albumSummary(model, state, album);
	const tracks = albumTracks(model, state, album);
	const moreByArtist = album.artistId
		? visibleAlbums(model, state)
				.filter((candidate) => candidate.id !== album.id && candidate.artistId === album.artistId)
				.sort(
					(a, b) =>
						(b.year ?? 0) - (a.year ?? 0) ||
						compareText(a.title, b.title) ||
						compareText(a.id, b.id)
				)
				.slice(0, 24)
				.map((candidate) => albumSummary(model, state, candidate))
		: [];
	const seedGenres = new Set(album.genreIds);
	const similar = visibleAlbums(model, state)
		.filter((candidate) => {
			if (candidate.id === album.id) return false;
			if (candidate.artistId === album.artistId) return false;
			return candidate.genreIds.some((genreId) => seedGenres.has(genreId));
		})
		.sort(
			(a, b) =>
				b.genreIds.filter((genreId) => seedGenres.has(genreId)).length -
					a.genreIds.filter((genreId) => seedGenres.has(genreId)).length ||
				compareText(a.title, b.title) ||
				compareText(a.id, b.id)
		)
		.slice(0, 24)
		.map((candidate) => albumSummary(model, state, candidate));
	return {
		...summary,
		discCount: Math.max(1, ...tracks.map((track) => track.discNumber)),
		tracks: tracks.map((track) => trackDto(model, state, track)),
		moreByArtist,
		similar
	};
}

function artistAlbums(model, state, artistId) {
	return visibleAlbums(model, state)
		.filter((album) => album.artistId === artistId)
		.sort(
			(a, b) =>
				(b.year ?? 0) - (a.year ?? 0) ||
				compareText(a.title, b.title) ||
				compareText(a.id, b.id)
		);
}

function artistTracks(model, state, artistId) {
	return visibleTracks(model, state).filter((track) => {
		const album = track.albumId ? model.albums.get(track.albumId) : null;
		return artistIdForTrack(track, album) === artistId;
	});
}

export function artistSummary(model, state, artist) {
	const albums = artistAlbums(model, state, artist.id);
	const tracks = artistTracks(model, state, artist.id);
	return {
		id: artist.id,
		name: artist.name,
		albumCount: albums.length,
		trackCount: tracks.length,
		genres: artist.genreIds
			.map((genreId) => model.genres.get(genreId))
			.filter(Boolean)
			.map((genre) => ({ id: genre.id, name: genre.name })),
		artUrl: artistArtUrl(model, state, artist.id, 320)
	};
}

export function artistDetail(model, state, artist) {
	const summary = artistSummary(model, state, artist);
	const albums = artistAlbums(model, state, artist.id).map((album) =>
		albumSummary(model, state, album)
	);
	const appearsOn = visibleAlbums(model, state)
		.filter(
			(album) =>
				album.artistId !== artist.id &&
				albumTracks(model, state, album).some(
					(track) => artistIdForTrack(track, album) === artist.id
				)
		)
		.sort(
			(a, b) =>
				(a.year ?? 0) - (b.year ?? 0) ||
				compareText(a.title, b.title) ||
				compareText(a.id, b.id)
		)
		.slice(0, 100)
		.map((album) => albumSummary(model, state, album));
	return { ...summary, albums, appearsOn };
}

export function genreSummary(model, state, genre) {
	const albums = visibleAlbums(model, state).filter((album) => album.genreIds.includes(genre.id));
	const tracks = visibleTracks(model, state).filter((track) => track.genreIds.includes(genre.id));
	return {
		id: genre.id,
		name: genre.name,
		albumCount: albums.length,
		trackCount: tracks.length
	};
}

export function genreDetail(model, state, genre) {
	const summary = genreSummary(model, state, genre);
	const albums = visibleAlbums(model, state)
		.filter((album) => album.genreIds.includes(genre.id))
		.sort((a, b) => compareText(a.title, b.title) || compareText(a.id, b.id))
		.slice(0, 100)
		.map((album) => albumSummary(model, state, album));
	return { ...summary, albums };
}

const searchWords = (text) => text.match(/[\p{L}\p{N}\p{M}]+/gu) ?? [];

function oneSearchEdit(query, candidate) {
	let a = Array.from(query);
	let b = Array.from(candidate);
	if (a.length < 4 || Math.abs(a.length - b.length) > 1) return false;
	if (a.length > b.length) [a, b] = [b, a];
	const mismatch = a.findIndex((char, index) => char !== b[index]);
	if (mismatch < 0) return a.length !== b.length;
	if (a.length !== b.length) {
		return a.slice(mismatch).join('') === b.slice(mismatch + 1).join('');
	}
	return a.slice(mismatch + 1).join('') === b.slice(mismatch + 1).join('') ||
		(a[mismatch] === b[mismatch + 1] && a[mismatch + 1] === b[mismatch] &&
			a.slice(mismatch + 2).join('') === b.slice(mismatch + 2).join(''));
}

function fuzzyMatch(text, query) {
	if (query.length < 4) return false;
	const wanted = searchWords(query);
	const words = searchWords(text);
	for (let start = 0; wanted.length && start + wanted.length <= words.length; start++) {
		let edited = false;
		const matches = wanted.every((word, index) => {
			const candidate = words[start + index];
			if (candidate === word || (index === wanted.length - 1 && candidate.startsWith(word))) return true;
			if (edited || !oneSearchEdit(word, candidate)) return false;
			edited = true;
			return true;
		});
		if (matches && edited) return true;
	}
	return false;
}

export function matchScore(values, query) {
	let best = Number.POSITIVE_INFINITY;
	for (const value of values) {
		const text = normalizeText(value);
		if (!text) continue;
		if (text === query) return 0;
		if (text.startsWith(query)) best = Math.min(best, 1);
		else if (text.split(/\s+/).some((word) => word.startsWith(query))) best = Math.min(best, 2);
		else if (text.includes(query)) best = Math.min(best, 3);
		else if (!Number.isFinite(best) && fuzzyMatch(text, query)) best = 4;
	}
	return best;
}

export function fuzzyLast(a, b) {
	return Number(a.score === 4) - Number(b.score === 4);
}

function topText(type, model, state, entity) {
	if (type === 'artist') {
		const summary = artistSummary(model, state, entity);
		return {
			title: summary.name,
			subtitle: summary.genres.map((genre) => genre.name).join(', ') || 'Artist',
			artUrl: summary.artUrl
		};
	}
	if (type === 'album') {
		const summary = albumSummary(model, state, entity);
		return {
			title: summary.title,
			subtitle: summary.artist?.name ?? 'Unknown artist',
			artUrl: summary.artUrl
		};
	}
	if (type === 'track') {
		const dto = trackDto(model, state, entity);
		return {
			title: dto.title,
			subtitle: [dto.artist?.name, dto.album?.title].filter(Boolean).join(' · ') || 'Song',
			artUrl: dto.album ? albumArtUrl(model.albums.get(dto.album.id), 320) : null
		};
	}
	const summary = genreSummary(model, state, entity);
	return {
		title: summary.name,
		subtitle: `${summary.albumCount} albums · ${summary.trackCount} songs`,
		artUrl: null
	};
}

export function search(model, state, query, type, limit) {
	const q = normalizeText(query);
	const groups = { top: null, songs: [], albums: [], artists: [], genres: [] };
	const candidates = [];

	const artists = visibleTracks(model, state).length
		? [...model.artists.values()].filter(
				(artist) => artistSummary(model, state, artist).trackCount > 0
			)
		: [];
	for (const artist of artists) {
		const summary = artistSummary(model, state, artist);
		const score = matchScore(
			[summary.name, ...summary.genres.map((genre) => genre.name)],
			q
		);
		if (Number.isFinite(score)) {
			groups.artists.push({ score, entity: artist, summary });
			candidates.push({ type: 'artist', score, entity: artist });
		}
	}

	for (const album of visibleAlbums(model, state)) {
		const summary = albumSummary(model, state, album);
		const score = matchScore(
			[
				summary.title,
				summary.artist?.name,
				...summary.genres.map((genre) => genre.name)
			],
			q
		);
		if (Number.isFinite(score)) {
			groups.albums.push({ score, entity: album, summary });
			candidates.push({ type: 'album', score, entity: album });
		}
	}

	for (const track of visibleTracks(model, state)) {
		const dto = trackDto(model, state, track);
		const score = matchScore(
			[
				dto.title,
				dto.artist?.name,
				dto.album?.title,
				...dto.genres.map((genre) => genre.name)
			],
			q
		);
		if (Number.isFinite(score)) {
			groups.songs.push({ score, dto });
			candidates.push({ type: 'track', score, entity: track });
		}
	}

	for (const genre of model.genres.values()) {
		const summary = genreSummary(model, state, genre);
		if (summary.albumCount === 0 && summary.trackCount === 0) continue;
		const score = matchScore([summary.name], q);
		if (Number.isFinite(score)) {
			groups.genres.push({ score, entity: genre, summary });
			candidates.push({ type: 'genre', score, entity: genre });
		}
	}

	groups.artists.sort((a, b) => a.score - b.score || compareText(a.entity.id, b.entity.id));
	groups.albums.sort((a, b) => a.score - b.score || compareText(a.entity.id, b.entity.id));
	groups.songs.sort((a, b) => a.score - b.score || compareText(a.dto.id, b.dto.id));
	groups.genres.sort((a, b) => a.score - b.score || compareText(a.entity.id, b.entity.id));

	if (type === 'all') {
		candidates.sort((a, b) => {
			const order = { artist: 0, album: 1, track: 2, genre: 3 };
			return a.score - b.score || order[a.type] - order[b.type] || compareText(a.entity.id, b.entity.id);
		});
		const top = candidates[0];
		if (top) {
			const text = topText(top.type, model, state, top.entity);
			groups.top = { type: top.type, id: top.entity.id, ...text };
		}
	}

	const only = type === 'all' ? null : type;
	const result = {
		query,
		partial: false,
		groups: {
			top: type === 'all' ? groups.top : null,
			songs: !only || only === 'songs' ? groups.songs.slice(0, limit).map((entry) => entry.dto) : [],
			albums:
				!only || only === 'albums'
					? groups.albums.slice(0, limit).map((entry) => entry.summary)
					: [],
			artists:
				!only || only === 'artists'
					? groups.artists.slice(0, limit).map((entry) => entry.summary)
					: [],
			genres:
				!only || only === 'genres'
					? groups.genres.slice(0, limit).map((entry) => entry.summary)
					: []
		}
	};
	return result;
}

function homeItem(type, id, title, subtitle, artUrl) {
	return { type, id, title, subtitle, artUrl };
}

function homeAlbum(model, state, album) {
	const summary = albumSummary(model, state, album);
	return homeItem(
		'album',
		summary.id,
		summary.title,
		summary.artist?.name ?? 'Unknown artist',
		summary.artUrl
	);
}

function homeTrack(model, state, track) {
	const dto = trackDto(model, state, track);
	const art = dto.album ? albumArtUrl(model.albums.get(dto.album.id), 320) : null;
	return homeItem(
		'track',
		dto.id,
		dto.title,
		dto.artist?.name ?? 'Unknown artist',
		art
	);
}

function homeGenre(model, state, genre) {
	const summary = genreSummary(model, state, genre);
	return homeItem('genre', summary.id, summary.name, `${summary.albumCount} albums`, null);
}

export function home(model, state, userId) {
	const generatedAt = new Date().toISOString();
	const scenario =
		model.scenarios?.home?.positive?.userId === userId
			? model.scenarios.home.positive
			: model.scenarios?.home?.cold?.userId === userId
				? model.scenarios.home.cold
				: null;
	let continueItem = null;
	const continueHint = scenario?.continue;
	function continueDto(track, positionMs) {
		if (!track || !trackVisible(track, state)) return null;
		const dto = trackDto(model, state, track);
		const album = track.albumId ? model.albums.get(track.albumId) : null;
		return {
			type: 'track',
			id: track.id,
			trackId: track.id,
			albumId: track.albumId ?? null,
			title: track.title,
			subtitle: [dto.artist?.name, dto.album?.title].filter(Boolean).join(' · ') || 'Song',
			artUrl: album && album.artTag !== null ? albumArtUrl(album, 320) : null,
			positionMs: Math.min(positionMs, track.durationMs),
			durationMs: track.durationMs
		};
	}

	if (continueHint) {
		continueItem = continueDto(model.tracks.get(continueHint.trackId), continueHint.positionMs);
	} else if (!scenario && state.continueEvent) {
		continueItem = continueDto(
			model.tracks.get(state.continueEvent.trackId),
			state.continueEvent.positionMs
		);
	}

	const shelves = [];
	const seen = new Set();
	const addShelf = (shelf, limit) => {
		const local = new Set();
		const items = shelf.items.filter((item) => {
			const key = `${item.type}:${item.id}`;
			if (local.has(key) || seen.has(key)) return false;
			local.add(key);
			return true;
		});
		if (items.length < 4 || shelves.length >= 7) return;
		const accepted = items.slice(0, limit);
		for (const item of accepted) seen.add(`${item.type}:${item.id}`);
		shelves.push({ ...shelf, items: accepted });
	};

	const recentlyAdded = visibleTracks(model, state)
		.sort((a, b) => {
			const albumA = a.albumId ? model.albums.get(a.albumId) : null;
			const albumB = b.albumId ? model.albums.get(b.albumId) : null;
			return (
				(albumB?.addedAt ?? '').localeCompare(albumA?.addedAt ?? '') ||
				compareText(a.albumId, b.albumId) ||
				a.discNumber - b.discNumber ||
				a.trackNumber - b.trackNumber ||
				compareText(a.title, b.title) ||
				compareText(a.id, b.id)
			);
		})
		.slice(0, 24)
		.map((track) => homeTrack(model, state, track));
	if (recentlyAdded.length >= 4) {
		addShelf({
			id: 'recently_added',
			kind: 'recently_added',
			title: 'Recently added',
			reason: null,
			signals: [],
			dismissible: false,
			seeAll: '/library/albums?sort=added&order=desc',
			items: recentlyAdded
		}, 24);
	}

	// Newest first, matching the Go handler: sort by play time descending and
	// break ties by event ID descending, then deduplicate and take up to 24
	// visible tracks. `state.history` is stored oldest-first.
	const playedEvents = [...state.history].sort(
		(a, b) =>
			b.at.localeCompare(a.at) ||
			(a.eventId < b.eventId ? 1 : a.eventId > b.eventId ? -1 : 0)
	);
	const playedTrackIds = [];
	for (const event of playedEvents) {
		if (event.event === 'skip') continue;
		if (playedTrackIds.includes(event.trackId)) continue;
		const track = model.tracks.get(event.trackId);
		if (!track || !trackVisible(track, state)) continue;
		playedTrackIds.push(event.trackId);
		if (playedTrackIds.length === 24) break;
	}
	const played = playedTrackIds
		.slice(0, 24)
		.map((trackId) => model.tracks.get(trackId))
		.map((track) => homeTrack(model, state, track));
	if (played.length >= 4) {
		addShelf({
			id: 'recently_played',
			kind: 'recently_played',
			title: 'Recently played',
			reason: 'Played recently.',
			signals: ['Played recently'],
			dismissible: true,
			seeAll: null,
			items: played
		}, 24);
	}

	const liked = visibleTracks(model, state)
		.filter((track) => state.favoriteTracks.has(track.id))
		.sort((a, b) => compareText(a.title, b.title) || compareText(a.id, b.id))
		.slice(0, 24)
		.map((track) => homeTrack(model, state, track));
	if (liked.length >= 4) {
		addShelf({
			id: 'liked',
			kind: 'liked',
			title: 'Liked Songs',
			reason: null,
			signals: [],
			dismissible: false,
			seeAll: '/library/liked',
			items: liked
		}, 24);
	}

	const cutoff = new Date(Date.parse(model.generatedAt) - 30 * 86400000).toISOString();
	const artistPlays = new Map();
	for (const [trackId, play] of state.plays) {
		if (!play.lastPlayedAt || play.lastPlayedAt < cutoff) continue;
		const track = model.tracks.get(trackId);
		const album = track?.albumId ? model.albums.get(track.albumId) : null;
		const artistId = track ? artistIdForTrack(track, album) : null;
		if (!artistId) continue;
		const value = artistPlays.get(artistId) ?? { plays: 0, last: null };
		value.plays += Math.max(1, play.playCount);
		if (!value.last || play.lastPlayedAt > value.last) value.last = play.lastPlayedAt;
		artistPlays.set(artistId, value);
	}
	const topArtist = [...artistPlays.entries()].sort(
		(a, b) => b[1].plays - a[1].plays || compareText(a[0], b[0])
	)[0];
	if (topArtist) {
		const artist = model.artists.get(topArtist[0]);
		if (artist) {
			const artistGenres = new Set(artist.genreIds);
			const adjacent = [...model.artists.values()]
				.filter(
					(candidate) =>
						candidate.id !== artist.id &&
						candidate.genreIds.some((genreId) => artistGenres.has(genreId))
				)
				.sort((a, b) => compareText(a.id, b.id));
			const items = [];
			for (const candidate of adjacent) {
				const album = visibleAlbums(model, state)
					.filter((entry) => entry.artistId === candidate.id)
					.sort(
						(a, b) =>
							b.addedAt.localeCompare(a.addedAt) ||
							compareText(a.title, b.title) ||
							compareText(a.id, b.id)
					)[0];
				if (album) items.push(homeAlbum(model, state, album));
			}
			if (items.length >= 4) {
				addShelf({
					id: `because-artist-${artist.id}`,
					kind: 'because_artist',
					title: `Because you played ${artist.name}`,
					reason: `Because you played ${artist.name}.`,
					signals: [`${topArtist[1].plays} plays in the last 30 days`],
					dismissible: true,
					seeAll: '/library/artists',
					items
				}, 16);
			}
		}
	}

	const genres = [...model.genres.values()]
		.filter((genre) => genreSummary(model, state, genre).albumCount > 0)
		.slice(0, 16)
		.map((genre) => homeGenre(model, state, genre));
	if (genres.length >= 4) {
		addShelf({
			id: 'genres',
			kind: 'genres',
			title: 'Genres',
			reason: null,
			signals: [],
			dismissible: false,
			seeAll: '/library/genres',
			items: genres
		}, 16);
	}

	return {
		generatedAt,
		revision: `cat-${model.syncedAt}`,
		continue: continueItem,
		shelves,
		fallback: { label: 'All albums', href: '/library/albums' }
	};
}

function genreOverlap(a, b) {
	const left = new Set(a);
	const right = new Set(b);
	if (left.size === 0 || right.size === 0) return 0;
	let shared = 0;
	for (const value of left) if (right.has(value)) shared += 1;
	return shared / (left.size + right.size - shared);
}

export function recommend(model, state, seedTrack, excludeIds, limit, mode = 'similar', includeTracks = false) {
	const seedAlbum = seedTrack.albumId ? model.albums.get(seedTrack.albumId) : null;
	const excluded = new Set([seedTrack.id, ...excludeIds]);
	const seededAlbum = seedAlbum ?? { trackIds: [], id: null };
	if (seedTrack.albumId) {
		for (const track of albumTracks(model, state, seededAlbum)) excluded.add(track.id);
	}
	const recentTracks = [];
	for (let index = state.history.length - 1; index >= 0 && recentTracks.length < 10; index -= 1) {
		const trackId = state.history[index].trackId;
		if (!recentTracks.includes(trackId)) recentTracks.push(trackId);
	}
	for (const trackId of recentTracks) excluded.add(trackId);

	const candidates = [];
	for (const track of visibleTracks(model, state)) {
		if (excluded.has(track.id)) continue;
		const album = track.albumId ? model.albums.get(track.albumId) : null;
		const seedGenres = seedTrack.genreIds.length ? seedTrack.genreIds : (seedAlbum?.genreIds ?? []);
		const trackGenres = track.genreIds.length ? track.genreIds : (album?.genreIds ?? []);
		const genreScore = genreOverlap(seedGenres, trackGenres);
		const eraDistance =
			seedAlbum?.year && album?.year ? Math.abs(seedAlbum.year - album.year) : null;
		const eraScore =
			eraDistance === null ? 0.35 : eraDistance <= 3 ? 1 : eraDistance >= 15 ? 0 : 1 - (eraDistance - 3) / 12;
		const sameAlbumArtist = album && seedAlbum && album.artistId === seedAlbum.artistId ? 1 : 0;
		const sharedTrackArtist = track.artistIds.some((artistId) => seedTrack.artistIds.includes(artistId)) ? 1 : 0;
		const favorite = state.favoriteTracks.has(track.id) ? 1 : 0;
		const completion = state.plays.get(track.id)?.completionRate ?? 0;
		const sharedGenreName = trackGenres
			.map((genreId) => model.genres.get(genreId)?.name)
			.find((name) => name && seedGenres.some((genreId) => model.genres.get(genreId)?.name === name));
		const signals = [];
		if (sharedGenreName) signals.push(`Shared genre: ${sharedGenreName}`);
		if (sameAlbumArtist || sharedTrackArtist) signals.push('Same artist');
		if (favorite) signals.push('In your favorites');
		if (completion >= 0.5) signals.push('Often played through');
		// A missing genre, album artist, or track artist is neutral, but a
		// candidate with no computed signal is not a recommendation.
		if (signals.length === 0) continue;
		const score =
			genreScore * 0.4 +
			eraScore * 0.2 +
			sameAlbumArtist * 0.15 +
			sharedTrackArtist * 0.1 +
			favorite * 0.1 +
			completion * 0.05;
		candidates.push({
			track,
			album,
			score,
			signals
		});
	}
	candidates.sort((a, b) => b.score - a.score || compareText(a.track.id, b.track.id));
	const perArtist = new Map();
	const seenAlbums = new Set();
	const items = [];
	for (const candidate of candidates) {
		if (items.length >= limit) break;
		const artistId = artistIdForTrack(candidate.track, candidate.album) ?? candidate.track.id;
		if ((perArtist.get(artistId) ?? 0) >= 2) continue;
		if (candidate.album && seenAlbums.has(candidate.album.id)) continue;
		if (includeTracks && !trackVisible(candidate.track, state)) continue;
		perArtist.set(artistId, (perArtist.get(artistId) ?? 0) + 1);
		if (candidate.album) seenAlbums.add(candidate.album.id);
		const dto = trackDto(model, state, candidate.track);
		const reason =
			mode === 'next'
				? 'Keeps the same sound.'
				: `More like “${seedAlbum?.title ?? seedTrack.title}”.`;
		items.push({
			type: 'track',
			id: dto.id,
			title: dto.title,
			subtitle: [dto.artist?.name, dto.album?.title].filter(Boolean).join(' · ') || 'Song',
			artUrl: candidate.album ? albumArtUrl(candidate.album, 320) : null,
			reason,
			signals: candidate.signals,
			...(includeTracks ? { track: dto } : {})
		});
	}
	return { items, generatedAt: new Date().toISOString() };
}

export function makeRenditionId(track, mode = 'original') {
	// The original hash is retained for already-issued direct renditions. A
	// converted MP3 rendition gets its own profile-separated ID.
	const source =
		mode === 'converted-mp3'
			? `converted-mp3:${track.id}:${track.durationMs}`
			: `${track.id}:${track.durationMs}:${track.contentType}`;
	const digest = createHash('sha256').update(source).digest('hex').slice(0, 16);
	return `rnd_${digest}`;
}

export function libraryCounts(model, state) {
	const tracks = visibleTracks(model, state);
	const albums = visibleAlbums(model, state);
	return { trackCount: tracks.length, albumCount: albums.length };
}

export function compareByText(a, b) {
	return compareText(a, b);
}
