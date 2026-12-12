import type { Track } from '../api/types.ts';

export function syncStationMetadata(track: Track | null, playing: boolean): void {
	if (!('mediaSession' in navigator)) return;
	const mediaSession = navigator.mediaSession;
	mediaSession.playbackState = playing ? 'playing' : 'paused';
	if (!track || typeof MediaMetadata === 'undefined') return;
	const artwork = track.artUrl?.startsWith('/api/v1/radio/')
		? [{ src: new URL(track.artUrl, window.location.origin).href }]
		: [];
	mediaSession.metadata = new MediaMetadata({
		title: track.title,
		artist: track.artist,
		album: track.album ?? '',
		artwork
	});
}

export function setStationMediaActions(play: () => void, pause: () => void, stop: () => void): void {
	if (!('mediaSession' in navigator)) return;
	const mediaSession = navigator.mediaSession;
	try {
		mediaSession.setPositionState();
	} catch {
		// Position state is optional on live media platforms.
	}
	const actions: Array<[MediaSessionAction, MediaSessionActionHandler | null]> = [
		['play', play],
		['pause', pause],
		['stop', stop],
		['seekbackward', null],
		['seekforward', null],
		['seekto', null],
		['previoustrack', null],
		['nexttrack', null]
	];
	for (const [action, handler] of actions) {
		try {
			mediaSession.setActionHandler(action, handler);
		} catch {
			// Media key availability varies by platform.
		}
	}
}
