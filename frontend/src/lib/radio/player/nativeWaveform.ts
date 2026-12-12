import { retryAfterMs } from '../api/client.ts';

interface Segment {
	start: number;
	end: number;
	url: URL;
}

interface DecodedSegment extends Segment {
	audio: AudioBuffer;
}

function readPlaylist(text: string, playlist: URL): Segment[] {
	const segments: Segment[] = [];
	let start = NaN;
	let duration = NaN;
	for (const line of text.split(/\r?\n/)) {
		if (line.startsWith('#EXT-X-PROGRAM-DATE-TIME:')) {
			start = Date.parse(line.slice('#EXT-X-PROGRAM-DATE-TIME:'.length));
		} else if (line.startsWith('#EXTINF:')) {
			duration = Number.parseFloat(line.slice('#EXTINF:'.length)) * 1000;
		} else if (line && !line.startsWith('#') && Number.isFinite(start) && duration > 0) {
			const url = new URL(line, playlist);
			if (url.origin === playlist.origin && url.pathname.startsWith('/radio/live/')) {
				segments.push({ start, end: start + duration, url });
			}
			start = NaN;
			duration = NaN;
		}
	}
	return segments;
}

function stripTimestamp(bytes: ArrayBuffer): ArrayBuffer {
	const header = new Uint8Array(bytes, 0, Math.min(10, bytes.byteLength));
	if (header.length < 10 || header[0] !== 0x49 || header[1] !== 0x44 || header[2] !== 0x33) {
		return bytes;
	}
	const length = (header[6] << 21) | (header[7] << 14) | (header[8] << 7) | header[9];
	return bytes.slice(10 + length);
}

/** Independent native HLS analysis. Never attach an audio graph to the player. */
export class NativeWaveform {
	private readonly player: HTMLAudioElement & { getStartDate?: () => Date };
	private readonly playlist: URL;
	private readonly playingDate: () => number | undefined;
	private readonly decoder = new OfflineAudioContext(1, 1, 44100);
	private segments: Segment[] = [];
	private decoded: DecodedSegment[] = [];
	private request: AbortController | null = null;
	private retryAt = 0;
	private edgeOffsetMs: number | undefined;

	constructor(player: HTMLAudioElement, playlist: URL, playingDate: () => number | undefined = () => undefined) {
		this.player = player;
		this.playlist = playlist;
		this.playingDate = playingDate;
	}

	read(samples: Uint8Array): boolean {
		const time = this.playhead();
		if (!Number.isFinite(time)) {
			void this.load(time);
			return false;
		}
		const segment = this.decoded.find(({ start, end }) => start <= time && time < end);
		// Prefetch just the next segment as the playhead approaches its boundary.
		if (!segment || segment.end - time < 550) {
			void this.load(segment ? segment.end + 10 : time);
		}
		if (!segment) return false;
		const offset = Math.floor(((time - segment.start) * segment.audio.sampleRate) / 1000);
		const windowStart = offset - samples.length + 1;
		const previousSamples = Math.max(0, -windowStart);
		if (previousSamples) {
			const previous = this.decoded.find(({ end }) => Math.abs(end - segment.start) < 2);
			if (previous) {
				this.copySamples(previous.audio, previous.audio.length - previousSamples, samples.subarray(0, previousSamples));
			} else {
				samples.fill(128, 0, previousSamples);
			}
		}
		this.copySamples(segment.audio, Math.max(0, windowStart), samples.subarray(previousSamples));
		return true;
	}

	private copySamples(audio: AudioBuffer, offset: number, samples: Uint8Array): void {
		const left = audio.getChannelData(0);
		const right = audio.numberOfChannels > 1 ? audio.getChannelData(1) : left;
		for (let i = 0; i < samples.length; i += 1) {
			const a = left[offset + i] ?? 0;
			const b = right[offset + i] ?? 0;
			const sample = Math.abs(a) >= Math.abs(b) ? a : b;
			samples[i] = Math.round(Math.max(-1, Math.min(1, sample)) * 127 + 128);
		}
	}

	pause(): void {
		this.request?.abort();
		this.request = null;
	}

	resetClock(): void {
		this.pause();
		this.segments = [];
		this.decoded = [];
		this.retryAt = 0;
		this.edgeOffsetMs = undefined;
	}

	private playhead(): number {
		const absolute = this.playingDate();
		if (absolute !== undefined && Number.isFinite(absolute)) return absolute;
		const position = this.player.currentTime * 1000;
		const nativeStart = this.player.getStartDate?.()?.getTime();
		if (nativeStart !== undefined && Number.isFinite(nativeStart)) return nativeStart + position;

		// Match the browser's seekable edge to the dated playlist once, then
		// advance with the actual media clock. Moving playlist windows alone
		// must never move the waveform while the playhead is stalled or paused.
		const edge = this.segments.at(-1)?.end;
		const seekable = this.player.seekable;
		if (this.edgeOffsetMs === undefined && edge !== undefined && seekable.length) {
			this.edgeOffsetMs = edge - seekable.end(seekable.length - 1) * 1000;
		}
		return position + (this.edgeOffsetMs ?? NaN);
	}

	private async load(time: number): Promise<void> {
		// Native HLS cannot share the decoder's media requests. Give it
		// bandwidth priority whenever the audible stream is buffering.
		if (!this.player.paused && this.player.readyState < 3) return;
		let target = time;
		const includesTime = ({ start, end }: Segment) => start <= target && target < end;
		if (this.request || Date.now() < this.retryAt || this.decoded.some(includesTime)) return;
		const controller = new AbortController();
		this.request = controller;
		const { signal } = controller;
		const timeout = setTimeout(() => controller.abort(), 5000);
		this.retryAt = Date.now() + 1000;
		try {
			let segment = this.segments.find(includesTime);
			if (!segment) {
				const response = await this.fetchWaveform(this.playlist, signal);
				if (!response) return;
				this.segments = readPlaylist(await response.text(), this.playlist);
				if (!Number.isFinite(target)) target = this.playhead();
				segment = this.segments.find(includesTime);
			}
			if (!segment || this.decoded.some((item) => item.start === segment.start)) return;
			const response = await this.fetchWaveform(segment.url, signal);
			if (!response) return;
			const bytes = stripTimestamp(await response.arrayBuffer());
			try {
				const audio = await this.decoder.decodeAudioData(bytes);
				if (!signal.aborted) {
					this.decoded = [...this.decoded.slice(-2), { ...segment, audio }];
					this.retryAt = 0;
				}
			} catch {
				// Some native players can play AAC but cannot decode ADTS for analysis.
				if (!signal.aborted) this.retryAt = Date.now() + 8000;
			}
		} catch {
			// An expired segment or a brief disconnect can recover on the next poll.
		} finally {
			clearTimeout(timeout);
			if (this.request === controller) this.request = null;
		}
	}

	private async fetchWaveform(source: URL, signal: AbortSignal): Promise<Response | null> {
		const url = new URL(source);
		url.searchParams.set('purpose', 'waveform');
		const response = await fetch(url, { signal, redirect: 'error' });
		if (response.status === 429) {
			this.retryAt = Date.now() + Math.max(1_000, retryAfterMs(response) ?? 2_000);
		}
		return response.ok ? response : null;
	}
}
