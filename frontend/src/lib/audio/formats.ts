import type { PlaybackAudioFormat } from '#lib/api/types.ts';

const AUDIO_FORMAT_PROBES: ReadonlyArray<{
	format: PlaybackAudioFormat;
	types: readonly string[];
}> = [
	{ format: 'mp3', types: ['audio/mpeg'] },
	{ format: 'aac-adts', types: ['audio/aac'] },
	{ format: 'aac-mp4', types: ['audio/mp4; codecs="mp4a.40.2"'] },
	{ format: 'alac-mp4', types: ['audio/mp4; codecs="alac"'] },
	{ format: 'flac', types: ['audio/flac'] },
	{ format: 'opus-ogg', types: ['audio/ogg; codecs="opus"'] },
	{ format: 'vorbis-ogg', types: ['audio/ogg; codecs="vorbis"'] },
	{ format: 'opus-webm', types: ['audio/webm; codecs="opus"'] },
	{ format: 'pcm-wav', types: ['audio/wav'] }
];

let cachedAudioFormats: PlaybackAudioFormat[] | null = null;

/** Reports the audio formats this browser can decode directly. */
export function detectAudioFormats(): PlaybackAudioFormat[] {
	if (cachedAudioFormats) return cachedAudioFormats;
	if (typeof document === 'undefined') {
		cachedAudioFormats = [];
		return cachedAudioFormats;
	}
	const probe = document.createElement('audio');
	const formats: PlaybackAudioFormat[] = [];
	for (const entry of AUDIO_FORMAT_PROBES) {
		if (entry.types.some((type) => probe.canPlayType(type) !== '')) {
			formats.push(entry.format);
		}
	}
	cachedAudioFormats = formats;
	return cachedAudioFormats;
}

/** True when a stored or manifest MIME type can be decoded on this device. */
export function supportsContentType(contentType: string | null | undefined): boolean {
	if (!contentType) return false;
	const formats = detectAudioFormats();
	if (formats.length === 0) return false;
	const type = contentType.split(';', 1)[0].trim().toLowerCase();
	const accepted = (values: PlaybackAudioFormat[]): boolean =>
		values.some((value) => formats.includes(value));
	switch (type) {
		case 'audio/mpeg':
		case 'audio/mp3':
			return accepted(['mp3']);
		case 'audio/aac':
		case 'audio/adts':
			return accepted(['aac-adts']);
		case 'audio/mp4':
		case 'audio/m4a':
		case 'audio/x-m4a':
			return accepted(['aac-mp4', 'alac-mp4']);
		case 'audio/flac':
		case 'audio/x-flac':
			return accepted(['flac']);
		case 'audio/ogg':
		case 'application/ogg':
			return accepted(['opus-ogg', 'vorbis-ogg']);
		case 'audio/opus':
			return accepted(['opus-ogg']);
		case 'audio/webm':
			return accepted(['opus-webm']);
		case 'audio/wav':
		case 'audio/wave':
		case 'audio/x-wav':
			return accepted(['pcm-wav']);
		default:
			return false;
	}
}
