import { createHash } from 'node:crypto';
import { deflateSync } from 'node:zlib';

const MP3_HEADER = Buffer.from([0xff, 0xfb, 0x90, 0x00]);
const MP3_FRAME_BYTES = Math.floor((144 * 128000) / 44100);
const MP3_FRAME_MS = (1152 / 44100) * 1000;

const audioCache = new Map();
const artCache = new Map();

function hash32(value) {
	let hash = 2166136261;
	for (let index = 0; index < value.length; index += 1) {
		hash ^= value.charCodeAt(index);
		hash = Math.imul(hash, 16777619);
	}
	return hash >>> 0;
}

const PALETTES = [
	['#ffa68f', '#7c5cd6', '#150f2b'],
	['#f2c66d', '#2a7f76', '#0d1c1b'],
	['#a8c8e8', '#d16372', '#1b1730'],
	['#f4dfb6', '#5468a8', '#11162b'],
	['#ffb27a', '#d35d6e', '#281426'],
	['#c4b5e6', '#3c4d7a', '#0c1020'],
	['#ffd27d', '#a05a3c', '#1e120d'],
	['#b7c6d9', '#3f6d78', '#10161c']
];

function rgb(hex) {
	const clean = hex.replace('#', '');
	return [
		Number.parseInt(clean.slice(0, 2), 16),
		Number.parseInt(clean.slice(2, 4), 16),
		Number.parseInt(clean.slice(4, 6), 16)
	];
}

function silentMp3(durationMs) {
	const frames = Math.max(1, Math.round(durationMs / MP3_FRAME_MS));
	const buffer = Buffer.alloc(frames * MP3_FRAME_BYTES);
	for (let frame = 0; frame < frames; frame += 1) {
		MP3_HEADER.copy(buffer, frame * MP3_FRAME_BYTES);
	}
	return buffer;
}

function silentWav(durationMs) {
	// A small valid mono PCM tone. Headless Chromium can decode this without a
	// codec-specific fixture binary, so offline playback is audibly testable.
	const sampleRate = 8000;
	const samples = Math.max(1, Math.round((durationMs / 1000) * sampleRate));
	const dataBytes = samples * 2;
	const buffer = Buffer.alloc(44 + dataBytes);
	buffer.write('RIFF', 0, 'ascii');
	buffer.writeUInt32LE(36 + dataBytes, 4);
	buffer.write('WAVE', 8, 'ascii');
	buffer.write('fmt ', 12, 'ascii');
	buffer.writeUInt32LE(16, 16);
	buffer.writeUInt16LE(1, 20);
	buffer.writeUInt16LE(1, 22);
	buffer.writeUInt32LE(sampleRate, 24);
	buffer.writeUInt32LE(sampleRate * 2, 28);
	buffer.writeUInt16LE(2, 32);
	buffer.writeUInt16LE(16, 34);
	buffer.write('data', 36, 'ascii');
	buffer.writeUInt32LE(dataBytes, 40);
	for (let index = 0; index < samples; index += 1) {
		const sample = Math.round(Math.sin((2 * Math.PI * 440 * index) / sampleRate) * 8000);
		buffer.writeInt16LE(sample, 44 + index * 2);
	}
	return buffer;
}

function opaqueAudio(track) {
	// Opus/Vorbis/AAC/ALAC fixture markers are deterministic bytes with the
	// right size and digest. They are not decoded; the generated WAV and MP3
	// tracks cover audible offline playback.
	const size = Math.min(512 * 1024, Math.max(4096, Math.round(track.durationMs / 4)));
	const buffer = Buffer.alloc(size);
	const seed = `${track.id}:${track.contentType}:${track.durationMs}`;
	for (let index = 0; index < size; index += 1) {
		buffer[index] = (hash32(seed) + index * 31) & 0xff;
	}
	return buffer;
}

function trackAudio(track, mode) {
	const key = `${track.id}:${mode}`;
	const cached = audioCache.get(key);
	if (cached && cached.durationMs === track.durationMs) return cached;
	let buffer;
	let contentType;
	if (mode === 'converted-mp3') {
		buffer = silentMp3(track.durationMs);
		contentType = 'audio/mpeg';
	} else if (track.contentType === 'audio/mpeg') {
		buffer = silentMp3(track.durationMs);
		contentType = 'audio/mpeg';
	} else if (track.contentType === 'audio/wav') {
		buffer = silentWav(track.durationMs);
		contentType = 'audio/wav';
	} else {
		buffer = opaqueAudio(track);
		contentType = track.contentType;
	}
	const etag = `"${track.id}-${hash32(`${mode}:${track.durationMs}:${contentType}`).toString(16)}"`;
	const value = {
		buffer,
		bytes: buffer.length,
		etag,
		sha256: createHash('sha256').update(buffer).digest('hex'),
		contentType,
		durationMs: track.durationMs
	};
	if (audioCache.size >= 12) {
		const oldest = audioCache.keys().next().value;
		audioCache.delete(oldest);
	}
	audioCache.set(key, value);
	return value;
}

export function audioFor(track) {
	return trackAudio(track, 'original');
}

export function downloadAudioFor(track, mode) {
	return trackAudio(track, mode);
}


const CRC_TABLE = new Uint32Array(256);
for (let n = 0; n < 256; n += 1) {
	let c = n;
	for (let k = 0; k < 8; k += 1) c = c & 1 ? 0xedb88320 ^ (c >>> 1) : c >>> 1;
	CRC_TABLE[n] = c >>> 0;
}

function crc32(buffer) {
	let crc = 0xffffffff;
	for (const byte of buffer) crc = CRC_TABLE[(crc ^ byte) & 0xff] ^ (crc >>> 8);
	return (crc ^ 0xffffffff) >>> 0;
}

function chunk(type, data) {
	const length = Buffer.alloc(4);
	length.writeUInt32BE(data.length);
	const body = Buffer.concat([Buffer.from(type, 'ascii'), data]);
	const crc = Buffer.alloc(4);
	crc.writeUInt32BE(crc32(body));
	return Buffer.concat([length, body, crc]);
}

function drawArt(size, tag) {
	const palette = PALETTES[hash32(tag) % PALETTES.length];
	const field = rgb(palette[2]);
	const band = rgb(palette[1]);
	const disc = rgb(palette[0]);
	const cut = rgb(palette[2]);
	const raw = Buffer.alloc((size * 4 + 1) * size);
	const center = size * 0.56;
	const middle = size * 0.54;
	const discRadius = size * 0.29;
	const ringRadius = size * 0.19;
	const cutRadius = size * 0.105;

	for (let y = 0; y < size; y += 1) {
		const row = y * (size * 4 + 1);
		raw[row] = 0;
		for (let x = 0; x < size; x += 1) {
			const dx = x - center;
			const dy = y - middle;
			const distance = Math.sqrt(dx * dx + dy * dy);
			const bandDistance = Math.abs(x + y - size * 0.9) / Math.SQRT2;
			let color = field;
			if (bandDistance < size * 0.11) color = band;
			if (distance < discRadius) color = disc;
			if (distance < ringRadius) color = field;
			if (distance < cutRadius) color = cut;
			const offset = row + 1 + x * 4;
			raw[offset] = color[0];
			raw[offset + 1] = color[1];
			raw[offset + 2] = color[2];
			raw[offset + 3] = 255;
		}
	}

	const ihdr = Buffer.alloc(13);
	ihdr.writeUInt32BE(size, 0);
	ihdr.writeUInt32BE(size, 4);
	ihdr[8] = 8;
	ihdr[9] = 6;
	return Buffer.concat([
		Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]),
		chunk('IHDR', ihdr),
		chunk('IDAT', deflateSync(raw, { level: 6 })),
		chunk('IEND', Buffer.alloc(0))
	]);
}

export function artFor(album, width = 320) {
	const key = `${album.id}:${width}`;
	if (artCache.has(key)) return artCache.get(key);
	const buffer = drawArt(width, album.artTag ?? album.id);
	const value = {
		buffer,
		etag: `"art-${album.id}-${hash32(`${album.artTag ?? album.id}:${width}`).toString(16)}"`
	};
	if (artCache.size >= 24) artCache.delete(artCache.keys().next().value);
	artCache.set(key, value);
	return value;
}

export { MP3_FRAME_BYTES, MP3_FRAME_MS };
