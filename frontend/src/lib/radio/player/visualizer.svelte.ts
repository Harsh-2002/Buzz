import { NativeWaveform } from './nativeWaveform.ts';

type CapturableAudio = HTMLAudioElement & {
	captureStream?: () => MediaStream;
	mozCaptureStream?: () => MediaStream;
	getStartDate?: () => Date;
};

const SAMPLE_COUNT = 2048;
const DEFAULT_BAR_LIMIT = 64;
const MAX_BARS = 112;
const ATTACK_MS = 110;
const RELEASE_MS = 270;

/** Sample a copy of the media audio without routing playback through Web Audio. */
export class RadioVisualizer {
	private canvas: HTMLCanvasElement | null = null;
	private drawing: CanvasRenderingContext2D | null = null;
	private observer: ResizeObserver | null = null;
	private intersection: IntersectionObserver | null = null;
	private inView = true;
	private motion: MediaQueryList | null = null;
	private audio: CapturableAudio | null = null;
	private context: AudioContext | null = null;
	private stream: MediaStream | null = null;
	private input: MediaStreamAudioSourceNode | null = null;
	private analyser: AnalyserNode | null = null;
	private silentOutput: GainNode | null = null;
	private native: NativeWaveform | null = null;
	private nativeUrl: string | null = null;
	private samples = new Uint8Array(SAMPLE_COUNT);
	private levels = new Float32Array(MAX_BARS);
	private targets = new Float32Array(MAX_BARS);
	private barCount = 1;
	private barLimit = DEFAULT_BAR_LIMIT;
	private barWidth = 0.55;
	private lastFrame = 0;
	private playing = false;
	private frame = 0;
	private signalColor = '';
	private silentSince = 0;

	attach(canvas: HTMLCanvasElement): () => void {
		this.canvas = canvas;
		this.drawing = canvas.getContext('2d');
		if (!this.drawing) return () => this.detach();
		this.signalColor = getComputedStyle(canvas).color;
		this.motion = matchMedia('(prefers-reduced-motion: reduce)');
		this.motion.addEventListener('change', this.update);
		document.addEventListener('visibilitychange', this.update);
		this.observer = new ResizeObserver(this.resize);
		this.observer.observe(canvas);
		this.intersection = new IntersectionObserver(([entry]) => {
			this.inView = entry.isIntersecting;
			this.update();
		});
		this.intersection.observe(canvas);
		this.resize();
		this.update();
		return () => this.detach();
	}

	activate(audio: CapturableAudio): void {
		if (!this.drawing) return;
		const capture = audio.captureStream ?? audio.mozCaptureStream;
		const active = this.audio === audio;
		if (!active) {
			audio.addEventListener('emptied', this.onMediaReset);
			audio.addEventListener('playing', this.update);
			this.audio = audio;
		}
		if (!capture || !window.AudioContext) return;
		try {
			this.context ??= new AudioContext();
			if (this.context.state !== 'running') void this.context.resume().catch(() => {});
			if (this.playing) this.connectStream();
		} catch {
			// The waveform is optional; the media element still owns audio output.
		}
	}

	setPlaying(playing: boolean): void {
		if (this.playing === playing) return;
		this.playing = playing;
		this.update();
	}

	setHlsSource(audio: CapturableAudio | undefined, url: string | null, playingDate: () => number | undefined): void {
		if (url === this.nativeUrl) return;
		this.native?.pause();
		this.native = null;
		this.nativeUrl = url;
		if (audio && url && window.OfflineAudioContext) {
			try {
				this.native = new NativeWaveform(audio, new URL(url, window.location.origin), playingDate);
			} catch {
				// Leave the native audio path alone when analysis is unavailable.
			}
		}
		this.update();
	}

	destroy(): void {
		this.detach();
		this.audio?.removeEventListener('emptied', this.onMediaReset);
		this.audio?.removeEventListener('playing', this.update);
		this.resetStream();
		this.native?.pause();
		this.native = null;
		this.audio = null;
		if (this.context) void this.context.close().catch(() => {});
		this.context = null;
	}

	private connectStream(): void {
		if (this.stream || !this.audio || !this.context) return;
		const capture = this.audio.captureStream ?? this.audio.mozCaptureStream;
		if (!capture) return;
		try {
			this.stream = capture.call(this.audio);
			this.stream.addEventListener('addtrack', this.connectTrack);
			this.connectTrack();
		} catch {
			// Capture can be unsupported for an individual transport.
		}
	}

	private connectTrack = (): void => {
		if (this.input || !this.context || !this.stream?.getAudioTracks().length) return;
		try {
			this.analyser = this.context.createAnalyser();
			this.analyser.fftSize = SAMPLE_COUNT;
			this.silentOutput = this.context.createGain();
			this.silentOutput.gain.value = 0;
			this.silentOutput.connect(this.context.destination);
			this.analyser.connect(this.silentOutput);
			this.input = this.context.createMediaStreamSource(this.stream);
			this.input.connect(this.analyser);
		} catch {
			this.disconnectGraph();
		}
	};

	private disconnectGraph(): void {
		this.input?.disconnect();
		this.analyser?.disconnect();
		this.silentOutput?.disconnect();
		this.input = null;
		this.analyser = null;
		this.silentOutput = null;
	}

	private resetStream = (): void => {
		this.disconnectGraph();
		this.stream?.removeEventListener('addtrack', this.connectTrack);
		for (const track of this.stream?.getTracks() ?? []) track.stop();
		this.stream = null;
		this.silentSince = 0;
	};

	private onMediaReset = (): void => {
		this.native?.resetClock();
		this.resetStream();
		this.update();
	};

	private detach(): void {
		if (this.frame) cancelAnimationFrame(this.frame);
		this.frame = 0;
		this.observer?.disconnect();
		this.intersection?.disconnect();
		this.motion?.removeEventListener('change', this.update);
		if (this.canvas) document.removeEventListener('visibilitychange', this.update);
		this.canvas = null;
		this.drawing = null;
		this.observer = null;
		this.intersection = null;
		this.inView = true;
		this.motion = null;
	}

	private resize = (): void => {
		const canvas = this.canvas;
		if (!canvas) return;
		const scale = Math.min(devicePixelRatio, 2);
		const width = Math.round(canvas.clientWidth * scale);
		const height = Math.round(canvas.clientHeight * scale);
		const style = getComputedStyle(canvas);
		const barWidth = Number.parseFloat(style.getPropertyValue('--waveform-bar-width')) || 0.55;
		const barLimit = Math.min(MAX_BARS, Number.parseInt(style.getPropertyValue('--waveform-bar-limit'), 10) || DEFAULT_BAR_LIMIT);
		if (canvas.width === width && canvas.height === height && this.barLimit === barLimit && this.barWidth === barWidth) return;
		canvas.width = width;
		canvas.height = height;
		this.barLimit = barLimit;
		this.barWidth = barWidth;
		this.barCount = Math.max(1, Math.min(barLimit, Math.floor(canvas.clientWidth / 6)));
		this.draw();
	};

	private update = (): void => {
		if (this.frame) cancelAnimationFrame(this.frame);
		this.frame = 0;
		if (!this.canvas) return;
		this.lastFrame = 0;
		if (!this.playing || this.audio?.paused || this.motion?.matches || document.hidden || !this.inView) {
			this.native?.pause();
			this.resetStream();
			this.levels.fill(0);
			this.draw();
			return;
		}
		this.connectStream();
		if (this.stream || this.native) this.frame = requestAnimationFrame(this.tick);
	};

	private tick = (now: number): void => {
		const captured = !!this.analyser && this.context?.state === 'running';
		if (captured) this.analyser?.getByteTimeDomainData(this.samples);
		const captureHasSignal = captured && this.samples.some((value) => Math.abs(value - 128) > 1);
		if (captureHasSignal) this.silentSince = 0;
		else this.silentSince ||= now;
		const hasSignal = captureHasSignal || (now - this.silentSince >= 250 && this.native?.read(this.samples) === true);
		const elapsed = this.lastFrame ? Math.min(now - this.lastFrame, 50) : 16;
		this.lastFrame = now;
		this.updateLevels(hasSignal, elapsed);
		this.draw();
		this.frame = requestAnimationFrame(this.tick);
	};

	private updateLevels(hasSignal: boolean, elapsed: number): void {
		const count = this.barLimit;
		for (let bar = 0; bar < count; bar += 1) {
			let energy = 0;
			const start = Math.floor((bar * SAMPLE_COUNT) / count);
			const end = Math.floor(((bar + 1) * SAMPLE_COUNT) / count);
			if (hasSignal) {
				for (let index = start; index < end; index += 1) {
					const sample = (this.samples[index] - 128) / 128;
					energy += sample * sample;
				}
			}
			// A gentle curve lifts quieter detail without clipping loud passages.
			// Keep the quantization floor at rest when there is no signal.
			const rms = Math.sqrt(energy / (end - start));
			this.targets[bar] = Math.sqrt(Math.max(0, rms - 1 / 128));
		}
		const attack = 1 - Math.exp(-elapsed / ATTACK_MS);
		const release = 1 - Math.exp(-elapsed / RELEASE_MS);
		for (let bar = 0; bar < count; bar += 1) {
			const target = (this.targets[Math.max(0, bar - 1)] +
				2 * this.targets[bar] + this.targets[Math.min(count - 1, bar + 1)]) / 4;
			const level = this.levels[bar];
			this.levels[bar] = level + (target - level) * (target > level ? attack : release);
		}
	}

	private draw(): void {
		const canvas = this.canvas;
		const ctx = this.drawing;
		if (!canvas || !ctx) return;
		const { width, height } = canvas;
		if (!width || !height) return;
		const count = this.barCount;
		const step = width / count;
		ctx.clearRect(0, 0, width, height);
		ctx.fillStyle = this.signalColor;
		for (let bar = 0; bar < count; bar += 1) {
			const level = this.levels[Math.floor(((bar + 0.5) * this.barLimit) / count)];
			const extent = step * 0.35 + level * (height - step * 0.35);
			ctx.globalAlpha = 0.32 + Math.min(1, level * 5) * 0.6;
			ctx.fillRect(bar * step, (height - extent) / 2, step * this.barWidth, extent);
		}
		ctx.globalAlpha = 1;
	}
}
