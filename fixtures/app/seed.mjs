import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const ID = /^[A-Za-z0-9_-]{1,128}$/;

export class SeedError extends Error {
	constructor(message) {
		super(`fixture seed: ${message}`);
		this.name = 'SeedError';
	}
}

function fail(message) {
	throw new SeedError(message);
}

function id(value, where) {
	if (typeof value !== 'string' || !ID.test(value)) fail(`${where} must match ${ID.source}`);
	return value;
}

function text(value, where) {
	if (typeof value !== 'string' || value.trim() === '') fail(`${where} must be a non-empty string`);
	return value;
}

function date(value, where) {
	const parsed = new Date(value);
	if (Number.isNaN(parsed.getTime())) fail(`${where} must be an ISO date`);
	return parsed.toISOString();
}

function integer(value, where, { min = 0 } = {}) {
	const number = Number(value);
	if (!Number.isInteger(number) || number < min) fail(`${where} must be an integer >= ${min}`);
	return number;
}

function list(value) {
	return Array.isArray(value) ? value : [];
}

function uniqueIds(value, where) {
	const ids = list(value).map((item, index) => id(item, `${where}[${index}]`));
	if (new Set(ids).size !== ids.length) fail(`${where} contains a duplicate id`);
	return ids;
}

function contentTypeFor(playback) {
	if (playback?.container === 'mp3' || playback?.codec === 'mp3') return 'audio/mpeg';
	if (playback?.container === 'm4a' || playback?.codec === 'aac' || playback?.codec === 'alac') {
		return 'audio/mp4';
	}
	return `audio/${text(playback?.container, 'tracks[].playback.container')}`;
}

export function defaultSeedPath() {
	return resolve(fileURLToPath(new URL('../seed/library.json', import.meta.url)));
}

export function loadSeed(path = process.env.FIXTURE_SEED ?? defaultSeedPath()) {
	let raw;
	try {
		raw = JSON.parse(readFileSync(path, 'utf8'));
	} catch (error) {
		if (error?.code === 'ENOENT') {
			fail(
				`no seed at ${path}. The canonical seed is fixtures/seed/library.json; set FIXTURE_SEED if it lives elsewhere.`
			);
		}
		fail(`cannot read ${path}: ${error.message}`);
	}
	if (raw?.version !== '1') fail('version must be "1"');

	const model = {
		path,
		version: raw.version,
		generatedAt: date(raw.generatedAt, 'generatedAt'),
		syncedAt: date(raw.generatedAt, 'generatedAt'),
		library: {
			id: id(raw?.library?.id, 'library.id'),
			name: text(raw?.library?.name, 'library.name')
		},
		users: [],
		usersById: new Map(),
		usersByUsername: new Map(),
		genres: new Map(),
		artists: new Map(),
		albums: new Map(),
		tracks: new Map(),
		userState: new Map(),
		fakeUpstream: raw?.fakeUpstream ?? null,
		scenarios: raw?.scenarios ?? null,
		quickConnectUserId: null
	};

	for (const [index, genre] of list(raw?.genres).entries()) {
		const genreId = id(genre?.id, `genres[${index}].id`);
		if (model.genres.has(genreId)) fail(`duplicate genre id "${genreId}"`);
		model.genres.set(genreId, {
			id: genreId,
			name: text(genre?.name, `genres[${index}].name`),
			normalizedName: text(genre?.normalizedName, `genres[${index}].normalizedName`),
			sourceNames: list(genre?.sourceNames)
		});
	}

	for (const [index, artist] of list(raw?.artists).entries()) {
		const artistId = id(artist?.id, `artists[${index}].id`);
		if (model.artists.has(artistId)) fail(`duplicate artist id "${artistId}"`);
		const genreIds = uniqueIds(artist?.genres, `artists[${index}].genres`);
		for (const genreId of genreIds) {
			if (!model.genres.has(genreId)) fail(`artists[${index}] references unknown genre "${genreId}"`);
		}
		model.artists.set(artistId, {
			id: artistId,
			name: text(artist?.name, `artists[${index}].name`),
			normalizedName: text(artist?.normalizedName, `artists[${index}].normalizedName`),
			genreIds,
			artAlbumId: id(artist?.artAlbumId, `artists[${index}].artAlbumId`)
		});
	}

	for (const [index, user] of list(raw?.users).entries()) {
		const userId = id(user?.id, `users[${index}].id`);
		if (model.usersById.has(userId)) fail(`duplicate user id "${userId}"`);
		const username = text(
			user?.username ?? user?.name.toLowerCase().replace(/\s+/g, '-'),
			`users[${index}].username`
		);
		if (model.usersByUsername.has(username.toLowerCase())) {
			fail(`duplicate username "${username}"`);
		}
		const favoriteIds = uniqueIds(user?.favorites, `users[${index}].favorites`);
		const normalized = {
			id: userId,
			name: text(user?.name, `users[${index}].name`),
			username,
			password: text(user?.password ?? process.env.FIXTURE_PASSWORD ?? 'fixture', `users[${index}].password`),
			favorites: favoriteIds
		};
		model.users.push(normalized);
		model.usersById.set(userId, normalized);
		model.usersByUsername.set(username.toLowerCase(), normalized);
		model.userState.set(userId, {
			favoriteTracks: new Set(),
			favoriteAlbums: new Set(),
			hidden: new Set(),
			history: [],
			plays: new Map(),
			continueEvent: null
		});
	}
	if (model.users.length === 0) fail('at least one user is required');

	for (const [index, album] of list(raw?.albums).entries()) {
		const albumId = id(album?.id, `albums[${index}].id`);
		if (model.albums.has(albumId)) fail(`duplicate album id "${albumId}"`);
		const artistId = id(album?.artistId, `albums[${index}].artistId`);
		if (!model.artists.has(artistId)) fail(`albums[${index}] references unknown artist "${artistId}"`);
		const genreIds = uniqueIds(album?.genres, `albums[${index}].genres`);
		for (const genreId of genreIds) {
			if (!model.genres.has(genreId)) fail(`albums[${index}] references unknown genre "${genreId}"`);
		}
		model.albums.set(albumId, {
			id: albumId,
			title: text(album?.title, `albums[${index}].title`),
			artistId,
			year: integer(album?.year, `albums[${index}].year`, { min: 1900 }),
			genreIds,
			discCount: integer(album?.discCount, `albums[${index}].discCount`, { min: 1 }),
			artTag:
				album?.artTag === null ? null : text(album?.artTag, `albums[${index}].artTag`),
			addedAt: date(album?.addedAt, `albums[${index}].addedAt`),
			hiddenFor: list(album?.hiddenFor).map((value) => id(value, `albums[${index}].hiddenFor[]`)),
			trackIds: []
		});
	}

	for (const [index, track] of list(raw?.tracks).entries()) {
		const where = `tracks[${index}]`;
		const trackId = id(track?.id, `${where}.id`);
		if (model.tracks.has(trackId)) fail(`duplicate track id "${trackId}"`);
		const albumId = id(track?.albumId, `${where}.albumId`);
		const album = model.albums.get(albumId);
		if (!album) fail(`${where} references unknown album "${albumId}"`);
		const artistId = track?.artistId === null ? null : id(track?.artistId, `${where}.artistId`);
		if (artistId !== null && !model.artists.has(artistId)) {
			fail(`${where} references unknown artist "${artistId}"`);
		}
		const genreIds = uniqueIds(track?.genres, `${where}.genres`);
		for (const genreId of genreIds) {
			if (!model.genres.has(genreId)) fail(`${where} references unknown genre "${genreId}"`);
		}
		const playback = track?.playback;
		if (!playback || typeof playback !== 'object') fail(`${where}.playback is required`);
		const normalized = {
			id: trackId,
			albumId,
			artistIds: artistId ? [artistId] : [],
			title: text(track?.title, `${where}.title`),
			discNumber: integer(track?.disc, `${where}.disc`, { min: 1 }),
			trackNumber: integer(track?.no, `${where}.no`, { min: 1 }),
			durationMs: integer(track?.durationMs, `${where}.durationMs`, { min: 1000 }),
			genreIds,
			addedAt: album.addedAt,
			supported: playback.supported === true,
			playback: {
				container: text(playback.container, `${where}.playback.container`),
				codec: text(playback.codec, `${where}.playback.codec`),
				bitrateKbps: integer(playback.bitrateKbps, `${where}.playback.bitrateKbps`, { min: 1 }),
				sampleRateHz: integer(playback.sampleRateHz, `${where}.playback.sampleRateHz`, { min: 8000 }),
				channels: integer(playback.channels, `${where}.playback.channels`, { min: 1 })
			},
			contentType: contentTypeFor(playback),
			hiddenFor: list(track?.hiddenFor).map((value) => id(value, `${where}.hiddenFor[]`))
		};
		model.tracks.set(trackId, normalized);
		album.trackIds.push(trackId);
	}

	for (const album of model.albums.values()) {
		album.trackIds.sort((a, b) => {
			const left = model.tracks.get(a);
			const right = model.tracks.get(b);
			return (
				left.discNumber - right.discNumber ||
				left.trackNumber - right.trackNumber ||
				left.title.localeCompare(right.title) ||
				left.id.localeCompare(right.id)
			);
		});
		album.trackIds.forEach((trackId) => {
			const track = model.tracks.get(trackId);
			if (track.artistIds.length === 0) track.artistIds.push(album.artistId);
			if (track.genreIds.length === 0) track.genreIds.push(...album.genreIds);
		});
	}

	for (const [index, user] of model.users.entries()) {
		const state = model.userState.get(user.id);
		for (const favoriteId of user.favorites) {
			if (model.tracks.has(favoriteId)) state.favoriteTracks.add(favoriteId);
			else if (model.albums.has(favoriteId)) state.favoriteAlbums.add(favoriteId);
			else fail(`users[${index}].favorites contains unknown "${favoriteId}"`);
		}
		for (const album of model.albums.values()) {
			if (album.hiddenFor.includes(user.id)) state.hidden.add(album.id);
		}
		for (const track of model.tracks.values()) {
			if (track.hiddenFor.includes(user.id)) state.hidden.add(track.id);
			if (state.hidden.has(track.albumId)) state.hidden.add(track.id);
		}
	}

	for (const [index, user] of list(raw?.users).entries()) {
		const state = model.userState.get(user?.id);
		const events = list(user?.history);
		for (const [eventIndex, event] of events.entries()) {
			const where = `users[${index}].history[${eventIndex}]`;
			const trackId = id(event?.trackId, `${where}.trackId`);
			if (!model.tracks.has(trackId)) fail(`${where}.trackId is unknown`);
			const type = event?.event;
			if (!['start', 'complete', 'skip'].includes(type)) {
				fail(`${where}.event must be start, complete, or skip`);
			}
			state.history.push({
				eventId: text(event?.eventId, `${where}.eventId`),
				trackId,
				event: type,
				positionMs: integer(event?.positionMs, `${where}.positionMs`),
				at: date(event?.at, `${where}.at`)
			});
		}
		state.history.sort((a, b) => a.at.localeCompare(b.at));
		for (const event of state.history) {
			const play = state.plays.get(event.trackId) ?? {
				playCount: 0,
				lastPlayedAt: null,
				played: false,
				completed: 0,
				started: 0,
				completionRate: 0
			};
			if (event.event === 'complete') {
				play.completed += 1;
				play.playCount += 1;
			}
			if (event.event === 'start') play.started += 1;
			if (event.event !== 'skip') play.played = true;
			play.lastPlayedAt = event.at;
			play.completionRate = play.started > 0 ? play.completed / play.started : play.completed > 0 ? 1 : 0;
			state.plays.set(event.trackId, play);
		}
	}

	model.quickConnectUserId = model.scenarios?.quickConnect?.userId ?? model.users[0].id;
	if (!model.usersById.has(model.quickConnectUserId)) {
		fail(`scenarios.quickConnect.userId "${model.quickConnectUserId}" is unknown`);
	}

	return model;
}
