import type { Transport } from '../api/types.ts';

export interface PlaybackCapabilities {
	nativeHls: boolean;
	hlsMse: boolean;
	mp3: boolean;
	/** Supported transports in server preference order. */
	transports: Transport[];
}

/**
 * Probe browser support without constructing a media pipeline.
 * hls.js itself is loaded lazily only after the server selects AAC/MSE.
 */
export function detectPlaybackCapabilities(): PlaybackCapabilities {
	if (typeof document === 'undefined') {
		return { nativeHls: false, hlsMse: false, mp3: false, transports: [] };
	}

	const probe = document.createElement('audio');
	const nativeTypes = [
		probe.canPlayType('application/vnd.apple.mpegurl'),
		probe.canPlayType('application/x-mpegURL')
	];
	// Some engines report only a tentative HLS match. Prefer their MSE path
	// unless the platform is known to use native HLS.
	const nativeHls = nativeTypes.includes('probably') ||
		(nativeTypes.includes('maybe') && /Apple/i.test(navigator.vendor || ''));
	const mp3 = probe.canPlayType('audio/mpeg') !== '';
	const hlsMse =
		typeof MediaSource !== 'undefined' &&
		typeof MediaSource.isTypeSupported === 'function' &&
		MediaSource.isTypeSupported('audio/mp4; codecs="mp4a.40.2"');

	const transports: Transport[] = [];
	if (nativeHls) transports.push('aac-native');
	if (hlsMse) transports.push('aac-mse');
	if (mp3) transports.push('mp3');

	return { nativeHls, hlsMse, mp3, transports };
}

export function transportLabel(transport: Transport | null): string {
	switch (transport) {
		case 'aac-native':
			return 'AAC · native HLS';
		case 'aac-mse':
			return 'AAC · HLS';
		case 'mp3':
			return 'MP3';
		default:
			return 'audio';
	}
}
