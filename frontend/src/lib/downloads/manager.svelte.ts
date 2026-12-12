import type {
	DownloadAlbumManifest,
	DownloadTrackManifest,
	Track
} from '#lib/api/types.ts';
import { idbDelete, idbDeletePrefix, idbGet, idbGetAll, idbPut } from '#lib/cache/idb.ts';
import { detectAudioFormats, supportsContentType } from '#lib/audio/formats.ts';
import {
	artFileName,
	deleteAccountDownloads,
	deleteDownloadFile,
	getDownloadFile,
	getFileHandle,
	listDownloadFileNames,
	opfsSupported,
	truncateDownloadFile,
	writeDownloadFile
} from '#lib/downloads/opfs.ts';
import type {
	DownloadJob,
	LocalAlbumManifest,
	LocalAlbumMissing,
	LocalAlbumTrack,
	LocalArtRecord,
	LocalPartRecord,
	LocalTrackManifest,
	LocalTrackRecord
} from '#lib/downloads/types.ts';
import { broadcast } from '#lib/state/broadcast.ts';
import { network } from '#lib/state/network.svelte.ts';
import { session } from '#lib/state/session.svelte.ts';
import { compareQueueJobs } from '#lib/downloads/queue.ts';

const ACCOUNT_CAP_BYTES = 2 * 1024 * 1024 * 1024;
const PROGRESS_SAVE_MS = 350;
const PART_SUFFIX = '.part';
const CHECKPOINT_BYTES = 2 * 1024 * 1024;
// A sweep is a reconciliation pass, not a migration. Bound how much it removes
// per run so a corrupt or hostile directory cannot stall the page; the next
// activation continues where it stopped.
const MAX_SWEEP_REMOVALS = 500;

interface DeferredAudio {
	accountKey: string;
	url: string;
	path: string;
	renditionId: string;
}

interface StreamState {
	reader: ReadableStreamDefaultReader<Uint8Array>;
	pending: Uint8Array | null;
}

async function readExactly(state: StreamState, size: number): Promise<Uint8Array> {
	const out = new Uint8Array(size);
	let filled = 0;
	while (filled < size) {
		if (!state.pending || state.pending.byteLength === 0) {
			const { done, value } = await state.reader.read();
			if (done) break;
			state.pending = value;
			continue;
		}
		const take = Math.min(state.pending.byteLength, size - filled);
		out.set(state.pending.subarray(0, take), filled);
		filled += take;
		state.pending =
			take === state.pending.byteLength ? null : state.pending.subarray(take);
	}
	if (filled !== size) throw new Error('The download was incomplete.');
	return out;
}

class StaleDownloadError extends Error {}
class BusyDownloadError extends Error {}
export class DownloadUnsupportedError extends Error {}

function manifestURL(path: string): string {
	const query = new URLSearchParams();
	const formats = detectAudioFormats();
	for (const format of formats) query.append('audioFormats', format);
	// Always send the parameter, even when empty, so the server can distinguish
	// "this device can play nothing" from an older client that declared nothing.
	if (formats.length === 0) query.append('audioFormats', '');
	return `${path}?${query.toString()}`;
}

interface LockManagerLike {
	request(
		name: string,
		options: { ifAvailable?: boolean; mode?: 'exclusive' | 'shared' },
		callback: (lock: unknown) => Promise<void>
	): Promise<void>;
}

function sleep(ms: number, signal: AbortSignal): Promise<void> {
	return new Promise((resolve, reject) => {
		if (signal.aborted) {
			reject(new DOMException('Aborted', 'AbortError'));
			return;
		}
		const timer = setTimeout(() => {
			signal.removeEventListener('abort', onAbort);
			resolve();
		}, ms);
		const onAbort = () => {
			clearTimeout(timer);
			reject(new DOMException('Aborted', 'AbortError'));
		};
		signal.addEventListener('abort', onAbort, { once: true });
	});
}

function now(): string {
	return new Date().toISOString();
}

// An unsupported format is an eligibility answer, not a transfer failure.
// Older builds journaled it as failed; drop that stale row on reload.
function unsupportedJob(job: DownloadJob): boolean {
	return job.state === 'failed' && /can't be downloaded/i.test(job.error ?? '');
}

function hex(buffer: ArrayBuffer): string {
	return [...new Uint8Array(buffer)].map((byte) => byte.toString(16).padStart(2, '0')).join('');
}

async function sha256Hex(data: ArrayBuffer): Promise<string> {
	return hex(await crypto.subtle.digest('SHA-256', data));
}

function compareRows(
	a: { disc: number; no: number; title: string; trackId: string },
	b: { disc: number; no: number; title: string; trackId: string }
): number {
	return (
		a.disc - b.disc ||
		a.no - b.no ||
		a.title.localeCompare(b.title) ||
		a.trackId.localeCompare(b.trackId)
	);
}

function contentRange(value: string | null): { start: number; end: number; total: number } | null {
	if (!value) return null;
	const match = /^bytes\s+(\d+)-(\d+)\/(\d+)$/i.exec(value.trim());
	if (!match) return null;
	const start = Number(match[1]);
	const end = Number(match[2]);
	const total = Number(match[3]);
	if (![start, end, total].every(Number.isSafeInteger) || start < 0 || end < start) return null;
	return { start, end, total };
}

async function responseError(response: Response): Promise<Error> {
	if (response.status === 401) {
		session.markSignedOut();
		return new Error('Session expired. Sign in again.');
	}
	let message = 'Download failed.';
	try {
		const body = (await response.json()) as { error?: { message?: string } };
		if (typeof body.error?.message === 'string') message = body.error.message;
	} catch {
		// A binary error body has no message.
	}
	if (response.status === 403 || response.status === 404) return new Error("This download isn't available.");
	if (response.status === 410) return new Error("This track isn't available.");
	if (response.status === 415) return new Error(message);
	if (response.status === 429) return new Error('Downloads are busy. Try again shortly.');
	if (response.status === 502) return new Error(message || "Couldn't prepare this download.");
	return new Error(message);
}

function retryAfterMs(value: string | null): number {
	if (!value) return 1000;
	const seconds = Number(value);
	if (Number.isFinite(seconds)) {
		return Math.max(500, Math.min(10000, seconds * 1000));
	}
	const date = Date.parse(value);
	if (Number.isFinite(date)) {
		return Math.max(500, Math.min(10000, date - Date.now()));
	}
	return 1000;
}

class DownloadsStore {
	accountKey = $state<string | null>(null);
	supported = $state(true);
	jobs = $state<DownloadJob[]>([]);
	albumManifests = $state<LocalAlbumManifest[]>([]);
	trackManifests = $state<LocalTrackManifest[]>([]);
	trackRecords = $state<LocalTrackRecord[]>([]);
	artRecords = $state<LocalArtRecord[]>([]);
	artUrls = $state<Record<string, string>>({});
	usage = $state(0);
	quota = $state(0);

	private audioUrls = new Map<string, string>();
	private deferredAudio = new Map<string, DeferredAudio>();
	private watchedAudio: HTMLAudioElement | null = null;
	private pendingArt = new Map<string, Promise<string | null>>();
	private controller: AbortController | null = null;
	private running = false;
	private accountLockKey: string | null = null;
	private sweepPromise: Promise<void> | null = null;
	private activeJobKey: string | null = null;
	private progressSaveAt = 0;
	private tabId = crypto.randomUUID();

	get activeJobs(): DownloadJob[] {
		return this.jobs.filter((job) => job.state !== 'complete').sort(compareQueueJobs);
	}

	get canEnqueue(): boolean {
		return Boolean(this.accountKey && this.supported && network.online && !session.offline);
	}

	get downloadedCount(): number {
		return this.albumManifests.length + this.trackManifests.length;
	}

	async activate(accountKey: string | null): Promise<void> {
		if (this.accountKey === accountKey) return;
		this.deactivate();
		this.accountKey = accountKey;
		this.supported = opfsSupported();
		if (!accountKey || !this.supported) return;
		await this.reload();
		void this.refreshStorage();
		// Reconcile leftover rows and files before the queue starts, so a
		// completed job or a crash during deletion cannot pin storage forever.
		void this.sweep().then(() => this.run());
	}

	deactivate(): void {
		this.controller?.abort();
		this.controller = null;
		this.accountKey = null;
		this.jobs = [];
		this.albumManifests = [];
		this.trackManifests = [];
		this.trackRecords = [];
		this.artRecords = [];
		this.artUrls = {};
		this.revokeUrls();
		this.running = false;
		this.accountLockKey = null;
		this.activeJobKey = null;
	}

	async reload(): Promise<void> {
		const accountKey = this.accountKey;
		if (!accountKey) return;
		const [jobs, manifests, records, art] = await Promise.all([
			idbGetAll<DownloadJob>('downloadJobs'),
			idbGetAll<LocalAlbumManifest | LocalTrackManifest>('downloadManifests'),
			idbGetAll<LocalTrackRecord>('downloadTracks'),
			idbGetAll<LocalArtRecord>('downloadArt')
		]);
		if (this.accountKey !== accountKey) return;
		const accountJobs = jobs
			.filter((job) => job.accountKey === accountKey)
			.filter((job) => !unsupportedJob(job))
			.map((job) =>
				job.state === 'downloading' || job.state === 'preparing'
					? { ...job, state: 'queued' as const, error: null, waiting: false, updatedAt: now() }
					: { ...job, waiting: job.waiting ?? false }
			);
		for (const job of jobs) {
			if (job.accountKey === accountKey && unsupportedJob(job)) {
				void idbDelete('downloadJobs', job.key).catch(() => undefined);
			}
		}
		const accountManifests = manifests.filter((manifest) => manifest.accountKey === accountKey);
		this.jobs = accountJobs;
		this.trackManifests = accountManifests.filter(
			(manifest): manifest is LocalTrackManifest => 'trackId' in manifest
		);
		this.albumManifests = accountManifests.filter(
			(manifest): manifest is LocalAlbumManifest => !('trackId' in manifest)
		);
		this.trackRecords = records.filter((record) => record.accountKey === accountKey);
		this.artRecords = art.filter((record) => record.accountKey === accountKey);
		for (const job of accountJobs) {
			if (job.state === 'queued') void idbPut('downloadJobs', job.key, job);
		}
		for (const record of this.artRecords) void this.cacheArtUrl(record);
	}

	async sync(): Promise<void> {
		if (!this.accountKey || this.running) return;
		const accountKey = this.accountKey;
		const [jobs, manifests, records, art] = await Promise.all([
			idbGetAll<DownloadJob>('downloadJobs'),
			idbGetAll<LocalAlbumManifest | LocalTrackManifest>('downloadManifests'),
			idbGetAll<LocalTrackRecord>('downloadTracks'),
			idbGetAll<LocalArtRecord>('downloadArt')
		]);
		if (this.accountKey !== accountKey) return;
		this.jobs = jobs.filter(
			(job) => job.accountKey === accountKey && !unsupportedJob(job)
		);
		const accountManifests = manifests.filter((manifest) => manifest.accountKey === accountKey);
		this.trackManifests = accountManifests.filter(
			(manifest): manifest is LocalTrackManifest => 'trackId' in manifest
		);
		this.albumManifests = accountManifests.filter(
			(manifest): manifest is LocalAlbumManifest => !('trackId' in manifest)
		);
		this.trackRecords = records.filter((record) => record.accountKey === accountKey);
		this.artRecords = art.filter((record) => record.accountKey === accountKey);
		for (const record of this.artRecords) void this.cacheArtUrl(record);
		void this.run();
	}

	async refreshStorage(): Promise<void> {
		try {
			const estimate = await navigator.storage?.estimate?.();
			if (estimate) {
				this.usage = estimate.usage ?? 0;
				this.quota = estimate.quota ?? 0;
			}
		} catch {
			// Storage estimates are optional.
		}
	}

	album(albumId: string): LocalAlbumManifest | null {
		return this.albumManifests.find((album) => album.albumId === albumId) ?? null;
	}

	trackDownload(trackId: string): LocalTrackManifest | null {
		return this.trackManifests.find((track) => track.trackId === trackId) ?? null;
	}

	albumJob(albumId: string): DownloadJob | null {
		return (
			this.jobs.find(
				(job) => job.kind === 'album' && job.id === albumId && job.state !== 'complete'
			) ?? null
		);
	}

	trackJob(trackId: string): DownloadJob | null {
		return (
			this.jobs.find(
				(job) => job.kind === 'track' && job.id === trackId && job.state !== 'complete'
			) ?? null
		);
	}

	isTrackDownloaded(trackId: string): boolean {
		if (this.trackManifests.some((track) => track.trackId === trackId)) return true;
		return this.albumManifests.some((album) =>
			album.tracks.some((track) => track.trackId === trackId)
		);
	}

	trackState(trackId: string): 'none' | 'downloading' | 'paused' | 'failed' | 'downloaded' {
		if (this.isTrackDownloaded(trackId)) return 'downloaded';
		const direct = this.trackJob(trackId);
		if (direct) return this.jobPhase(direct);
		const albumJob = this.jobs.find(
			(job) =>
				job.kind === 'album' &&
				job.state !== 'complete' &&
				(job.manifest as DownloadAlbumManifest | null)?.tracks?.some(
					(track) => track.trackId === trackId
				)
		);
		if (albumJob) return this.jobPhase(albumJob);
		return 'none';
	}

	albumState(
		albumId: string
	): 'none' | 'downloading' | 'paused' | 'failed' | 'complete' | 'partial' {
		const manifest = this.album(albumId);
		if (manifest) return manifest.state;
		const job = this.albumJob(albumId);
		return job ? this.jobPhase(job) : 'none';
	}

	private jobPhase(job: DownloadJob): 'downloading' | 'paused' | 'failed' {
		if (job.state === 'paused') return 'paused';
		if (job.state === 'failed') return 'failed';
		return 'downloading';
	}

	recordFor(trackId: string, renditionId?: string | null): LocalTrackRecord | null {
		return (
			this.trackRecords.find(
				(record) =>
					record.trackId === trackId &&
					(renditionId === undefined || renditionId === null || record.renditionId === renditionId)
			) ?? null
		);
	}

	recordForRendition(renditionId: string): LocalTrackRecord | null {
		return this.trackRecords.find((record) => record.renditionId === renditionId) ?? null;
	}

	artRecord(albumId: string, version?: string | null): LocalArtRecord | null {
		const records = this.artRecords.filter((record) => record.albumId === albumId);
		if (records.length === 0) return null;
		if (version) return records.find((record) => record.version === version) ?? records[0];
		return records[0];
	}

	artUrl(albumId: string, version?: string | null): string | null {
		const record = this.artRecord(albumId, version);
		if (!record) return null;
		const cached = this.artUrls[record.key];
		if (cached) return cached;
		void this.cacheArtUrl(record);
		return null;
	}

	async ensureArtUrl(albumId: string, version?: string | null): Promise<string | null> {
		const record = this.artRecord(albumId, version);
		if (!record) return null;
		return this.cacheArtUrl(record);
	}

	private async cacheArtUrl(record: LocalArtRecord): Promise<string | null> {
		const existing = this.artUrls[record.key];
		if (existing) return existing;
		const pending = this.pendingArt.get(record.key);
		if (pending) return pending;
		const task = (async () => {
			try {
				if (this.accountKey !== record.accountKey) return null;
				const file = await getDownloadFile(record.accountKey, record.path);
				if (!file) return null;
				if (this.accountKey !== record.accountKey) return null;
				const blob = new Blob([file], { type: record.contentType });
				const url = URL.createObjectURL(blob);
				this.artUrls = { ...this.artUrls, [record.key]: url };
				return url;
			} catch {
				return null;
			} finally {
				this.pendingArt.delete(record.key);
			}
		})();
		this.pendingArt.set(record.key, task);
		return task;
	}

	async resolveAudio(
		trackId: string,
		renditionId?: string | null
	): Promise<{ url: string; durationMs: number } | null> {
		const record = this.recordFor(trackId, renditionId);
		if (!record) return null;
		// A stored rendition from a different browser or era may use a format
		// this device cannot decode. Let the player report it instead of trying
		// to stream or failing with a decoder error.
		if (!supportsContentType(record.contentType)) return null;
		const cached = this.audioUrls.get(record.key);
		if (cached) return { url: cached, durationMs: record.durationMs };
		try {
			const file = await getDownloadFile(record.accountKey, record.path);
			if (!file || file.size !== record.bytes || this.accountKey !== record.accountKey ||
				this.recordFor(trackId, renditionId)?.key !== record.key) return null;
			const existing = this.audioUrls.get(record.key);
			if (existing) return { url: existing, durationMs: record.durationMs };
			const url = URL.createObjectURL(file);
			this.audioUrls.set(record.key, url);
			return { url, durationMs: record.durationMs };
		} catch {
			return null;
		}
	}

	async playableTrack(track: Track): Promise<LocalTrackManifest | null> {
		const direct = this.trackDownload(track.id);
		if (direct) return direct;
		const album = track.album?.id ? this.album(track.album.id) : null;
		if (!album) return null;
		const row = album.tracks.find((entry) => entry.trackId === track.id);
		if (!row) return null;
		const record = this.recordForRendition(row.renditionId);
		if (!record) return null;
		return {
			key: `local|track|${track.id}`,
			accountKey: album.accountKey,
			trackId: track.id,
			renditionId: row.renditionId,
			title: track.title,
			artist: track.artist,
			albumId: album.albumId,
			artKey: album.artKey,
			artVersion: album.artVersion,
			disc: row.disc,
			no: row.no,
			durationMs: row.durationMs,
			bytes: row.bytes,
			sha256: row.sha256,
			etag: row.etag,
			contentType: row.contentType,
			addedAt: album.addedAt
		};
	}

	/**
	 * Checks a manifest before a job exists. An unsupported-format response is
	 * an inline eligibility failure, not a failed download: no journal row is
	 * created. A 202 is a normal preparing answer and leaves the job path to
	 * the normal retry loop.
	 */
	private async preflightTrack(trackId: string): Promise<void> {
		let response: Response;
		try {
			response = await fetch(manifestURL(`/api/v1/downloads/tracks/${encodeURIComponent(trackId)}`), {
				credentials: 'same-origin'
			});
		} catch {
			// A transient network failure is handled by the job and its retry
			// state; only a definitive unsupported answer blocks enqueueing.
			return;
		}
		if (response.status === 202) return;
		if (!response.ok) {
			if (response.status === 415) {
				throw new DownloadUnsupportedError(
					(await responseError(response)).message || "This format can't be downloaded here."
				);
			}
			if (response.status === 401) session.markSignedOut();
			return;
		}
		const manifest = (await response.json().catch(() => null)) as DownloadTrackManifest | null;
		if (!manifest || !supportsContentType(manifest.contentType)) {
			throw new DownloadUnsupportedError(
				"This device can't play this download format. Try another browser."
			);
		}
	}

	private async preflightAlbum(albumId: string): Promise<void> {
		let response: Response;
		try {
			response = await fetch(manifestURL(`/api/v1/downloads/albums/${encodeURIComponent(albumId)}`), {
				credentials: 'same-origin'
			});
		} catch {
			return;
		}
		if (response.status === 202) return;
		if (!response.ok) {
			if (response.status === 415) {
				throw new DownloadUnsupportedError(
					(await responseError(response)).message || "This album can't be downloaded here."
				);
			}
			if (response.status === 401) session.markSignedOut();
			return;
		}
		const manifest = (await response.json().catch(() => null)) as DownloadAlbumManifest | null;
		if (manifest && manifest.tracks.length === 0 && manifest.missing.length > 0) {
			throw new DownloadUnsupportedError(
				"No songs in this album can be played offline on this device."
			);
		}
	}

	async enqueueTrack(track: Track): Promise<void> {
		if (!this.canDownload()) return;
		if (this.trackDownload(track.id)) {
			return;
		}
		const existing = this.trackJob(track.id);
		if (existing) {
			if (existing.state === 'failed' || existing.state === 'paused') await this.resumeJob(existing.key);
			return;
		}
		const existingRow = await idbGet<DownloadJob>(
			'downloadJobs',
			this.jobKey('track', track.id)
		);
		if (existingRow && existingRow.state !== 'complete') {
			this.jobs = [...this.jobs.filter((entry) => entry.key !== existingRow.key), existingRow];
			if (existingRow.state === 'failed' || existingRow.state === 'paused') {
				await this.resumeJob(existingRow.key);
			}
			return;
		}
		if (existingRow) {
			this.jobs = this.jobs.filter((entry) => entry.key !== existingRow.key);
			await idbDelete('downloadJobs', existingRow.key).catch(() => undefined);
		}
		await this.preflightTrack(track.id);
		const job: DownloadJob = {
			key: this.jobKey('track', track.id),
			accountKey: this.accountKey!,
			kind: 'track',
			id: track.id,
			title: track.title,
			state: 'queued',
			manifest: null,
			totalTracks: 1,
			completedTracks: 0,
			totalBytes: 0,
			completedBytes: 0,
			currentTrackTitle: null,
			error: null,
			waiting: false,
			addedAt: now(),
			updatedAt: now()
		};
		await idbPut('downloadJobs', job.key, job);
		this.jobs = [...this.jobs, job];
		this.broadcast();
		void this.run();
	}

	async enqueueAlbum(albumId: string, title = 'Album'): Promise<void> {
		if (!this.canDownload()) return;
		if (this.album(albumId)) {
			return;
		}
		const existing = this.albumJob(albumId);
		if (existing) {
			if (existing.state === 'failed' || existing.state === 'paused') await this.resumeJob(existing.key);
			return;
		}
		const existingRow = await idbGet<DownloadJob>(
			'downloadJobs',
			this.jobKey('album', albumId)
		);
		if (existingRow && existingRow.state !== 'complete') {
			this.jobs = [...this.jobs.filter((entry) => entry.key !== existingRow.key), existingRow];
			if (existingRow.state === 'failed' || existingRow.state === 'paused') {
				await this.resumeJob(existingRow.key);
			}
			return;
		}
		if (existingRow) {
			this.jobs = this.jobs.filter((entry) => entry.key !== existingRow.key);
			await idbDelete('downloadJobs', existingRow.key).catch(() => undefined);
		}
		await this.preflightAlbum(albumId);
		const job: DownloadJob = {
			key: this.jobKey('album', albumId),
			accountKey: this.accountKey!,
			kind: 'album',
			id: albumId,
			title,
			state: 'queued',
			manifest: null,
			totalTracks: 0,
			completedTracks: 0,
			totalBytes: 0,
			completedBytes: 0,
			currentTrackTitle: null,
			error: null,
			waiting: false,
			addedAt: now(),
			updatedAt: now()
		};
		await idbPut('downloadJobs', job.key, job);
		this.jobs = [...this.jobs, job];
		this.broadcast();
		void this.run();
	}

	async pauseJob(jobKey: string): Promise<void> {
		const job = this.jobs.find((entry) => entry.key === jobKey);
		if (!job || job.state === 'complete') return;
		this.setJob(job, { state: 'paused', error: null });
		if (this.activeJobKey === jobKey) this.controller?.abort();
		this.broadcast();
	}

	async resumeJob(jobKey: string): Promise<void> {
		const job = this.jobs.find((entry) => entry.key === jobKey);
		if (!job || job.state === 'complete') return;
		this.setJob(job, { state: 'queued', error: null, waiting: false });
		this.broadcast();
		void this.run();
	}

	resumeWaiting(): void {
		let changed = false;
		this.jobs = this.jobs.map((job) => {
			if (job.state !== 'paused' || !job.waiting) return job;
			changed = true;
			return { ...job, state: 'queued', error: null, waiting: false, updatedAt: now() };
		});
		if (changed) {
			for (const job of this.jobs) {
				if (job.state !== 'queued') continue;
				const stored = JSON.parse(JSON.stringify(job)) as DownloadJob;
				void idbPut('downloadJobs', stored.key, stored).catch(() => undefined);
			}
			void this.run();
		}
	}

	async cancelJob(jobKey: string): Promise<void> {
		const job = this.jobs.find((entry) => entry.key === jobKey);
		if (!job) return;
		if (this.activeJobKey === jobKey) this.controller?.abort();
		this.jobs = this.jobs.filter((entry) => entry.key !== jobKey);
		await idbDelete('downloadJobs', jobKey).catch(() => undefined);
		await this.deleteJobParts(job);
		await this.sweep();
		this.broadcast();
	}

	private async deleteJobParts(job: DownloadJob): Promise<void> {
		if (!this.accountKey || !job.manifest) return;
		if ('trackId' in job.manifest) {
			await this.deletePart(this.accountKey, job.manifest.renditionId);
			return;
		}
		for (const track of job.manifest.tracks) {
			await this.deletePart(this.accountKey, track.renditionId);
		}
	}

	async removeTrack(trackId: string): Promise<void> {
		const manifest = this.trackDownload(trackId);
		if (!manifest) return;
		// A stale journal row (failed, paused, or a completed row that survived
		// a reload) must not pin the rendition after its manifest is gone.
		await this.cancelJobFor('track', trackId);
		this.trackManifests = this.trackManifests.filter((entry) => entry.trackId !== trackId);
		await idbDelete('downloadManifests', manifest.key).catch(() => undefined);
		await this.sweep();
		void this.refreshStorage();
		this.broadcast();
	}

	async removeAlbum(albumId: string): Promise<void> {
		const manifest = this.album(albumId);
		if (!manifest) return;
		await this.cancelJobFor('album', albumId);
		this.albumManifests = this.albumManifests.filter((entry) => entry.albumId !== albumId);
		await idbDelete('downloadManifests', manifest.key).catch(() => undefined);
		await this.sweep();
		void this.refreshStorage();
		this.broadcast();
	}

	private async cancelJobFor(kind: 'track' | 'album', id: string): Promise<void> {
		const key = this.jobKey(kind, id);
		// Only this tab's live journal can be cancelled safely. A row owned by
		// another tab is left alone; the sweep drops finished history and keeps
		// an active transfer's pin.
		if (this.jobs.some((entry) => entry.key === key)) {
			await this.cancelJob(key);
		}
	}

	async purgeAccount(accountKey: string): Promise<void> {
		if (this.accountKey === accountKey) {
			this.controller?.abort();
			this.controller = null;
			this.revokeUrls();
			this.jobs = [];
			this.albumManifests = [];
			this.trackManifests = [];
			this.trackRecords = [];
			this.artRecords = [];
			this.artUrls = {};
		}
		await deleteAccountDownloads(accountKey);
		await Promise.all([
			idbDeletePrefix('downloadJobs', `${accountKey}|`),
			idbDeletePrefix('downloadManifests', `${accountKey}|`),
			idbDeletePrefix('downloadTracks', `${accountKey}|`),
			idbDeletePrefix('downloadArt', `${accountKey}|`),
			idbDeletePrefix('downloadParts', `${accountKey}|`)
		]);
		if (this.accountKey === accountKey) await this.reload();
		void this.refreshStorage();
		this.broadcast();
	}

	private canDownload(): boolean {
		if (!this.canEnqueue) return false;
		void navigator.storage?.persist?.()?.catch(() => undefined);
		return true;
	}

	private async run(): Promise<void> {
		if (this.running || !this.accountKey || !this.supported) return;
		const accountKey = this.accountKey;
		this.running = true;
		try {
			const acquired = await this.withAccountLock(accountKey, async () => {
				while (this.accountKey === accountKey) {
					const job = this.activeJobs.find(
						(entry) => entry.state === 'queued' || entry.state === 'preparing'
					);
					if (!job) break;
					await this.processJob(job);
				}
			});
			if (!acquired && this.accountKey === accountKey) {
				// Our own startup or deletion sweep may hold the account lock
				// briefly. Wait for it, then retry; another tab's lock is left to
				// that tab, as before.
				const sweep = this.sweepPromise;
				if (sweep) {
					await sweep;
					if (
						this.accountKey === accountKey &&
						this.activeJobs.some(
							(entry) => entry.state === 'queued' || entry.state === 'preparing'
						)
					) {
						setTimeout(() => void this.run(), 0);
					}
				}
			}
		} finally {
			this.running = false;
		}
	}

	private async withAccountLock(
		accountKey: string,
		task: () => Promise<void>
	): Promise<boolean> {
		const locks = (navigator as Navigator & { locks?: LockManagerLike }).locks;
		if (locks?.request) {
			let acquired = false;
			await locks.request(
				`music-download-account:${accountKey}`,
				{ ifAvailable: true, mode: 'exclusive' },
				async (lock) => {
					if (!lock) return;
					acquired = true;
					this.accountLockKey = accountKey;
					try {
						await task();
					} finally {
						this.accountLockKey = null;
					}
				}
			);
			return acquired;
		}
		const leaseKey = `music.downloadLock.${accountKey}`;
		if (!this.acquireLease(leaseKey)) return false;
		this.accountLockKey = accountKey;
		try {
			await task();
			return true;
		} finally {
			this.accountLockKey = null;
			this.releaseLease(leaseKey);
		}
	}

	private async withRenditionLock<T>(
		accountKey: string,
		renditionId: string,
		task: () => Promise<T>
	): Promise<T> {
		const locks = (navigator as Navigator & { locks?: LockManagerLike }).locks;
		if (!locks?.request) return task();
		let value: T | undefined;
		let acquired = false;
		await locks.request(
			`music-download-rendition:${accountKey}:${renditionId}`,
			{ ifAvailable: true, mode: 'exclusive' },
			async (lock) => {
				if (!lock) return;
				acquired = true;
				value = await task();
			}
		);
		if (!acquired) throw new BusyDownloadError('This track is downloading in another tab.');
		return value as T;
	}

	private acquireLease(key: string): boolean {
		try {
			const raw = localStorage.getItem(key);
			if (raw) {
				const lease = JSON.parse(raw) as { id?: string; expires?: number };
				if (lease.id !== this.tabId && (lease.expires ?? 0) > Date.now()) return false;
			}
			localStorage.setItem(
				key,
				JSON.stringify({ id: this.tabId, expires: Date.now() + 2 * 60 * 1000 })
			);
			return true;
		} catch {
			return true;
		}
	}

	private releaseLease(key: string): void {
		try {
			const raw = localStorage.getItem(key);
			if (!raw) return;
			const lease = JSON.parse(raw) as { id?: string };
			if (lease.id === this.tabId) localStorage.removeItem(key);
		} catch {
			// Best effort.
		}
	}

	private async processJob(job: DownloadJob): Promise<void> {
		const controller = new AbortController();
		this.controller = controller;
		this.activeJobKey = job.key;
		try {
			if (job.kind === 'track') await this.processTrackJob(job, controller.signal);
			else await this.processAlbumJob(job, controller.signal);
		} catch (error) {
			const current = this.jobs.find((entry) => entry.key === job.key);
			if (!current) return;
			if (controller.signal.aborted && current.state === 'paused') return;
			const message =
				error instanceof BusyDownloadError
					? error.message
					: !network.online
						? 'Waiting for a connection.'
						: error instanceof Error
							? error.message
							: 'Download failed.';
			this.setJob(current, {
				state: error instanceof BusyDownloadError || !network.online ? 'paused' : 'failed',
				error: message,
				waiting: !network.online && !(error instanceof BusyDownloadError)
			});
			this.broadcast();
		} finally {
			if (this.controller === controller) this.controller = null;
			if (this.activeJobKey === job.key) this.activeJobKey = null;
			void this.refreshStorage();
		}
	}

	private async processTrackJob(job: DownloadJob, signal: AbortSignal): Promise<void> {
		job = this.setJob(job, { state: 'preparing', error: null }) ?? job;
		let manifest = await this.loadTrackManifest(job.id, signal);
		job = this.setJob(job, {
			state: 'downloading',
			manifest,
			totalTracks: 1,
			totalBytes: manifest.bytes,
			completedBytes: 0,
			currentTrackTitle: manifest.title
		}) ?? job;
		let art = await this.ensureArt(manifest.art, signal);
		let record: LocalTrackRecord;
		try {
			record = await this.ensureTrack(manifest, signal, job, 0, manifest.bytes);
		} catch (error) {
			if (!(error instanceof StaleDownloadError)) throw error;
			await this.invalidateTrack(manifest);
			manifest = await this.loadTrackManifest(job.id, signal);
			job = this.setJob(job, {
				manifest,
				totalBytes: manifest.bytes,
				completedBytes: 0,
				currentTrackTitle: manifest.title
			}) ?? job;
			art = await this.ensureArt(manifest.art, signal);
			record = await this.ensureTrack(manifest, signal, job, 0, manifest.bytes);
		}
		const local: LocalTrackManifest = {
			key: this.manifestKey('track', manifest.trackId),
			accountKey: job.accountKey,
			trackId: manifest.trackId,
			renditionId: manifest.renditionId,
			title: manifest.title,
			artist: manifest.artist,
			albumId: manifest.albumId,
			artKey: art?.key ?? null,
			artVersion: manifest.art?.version ?? null,
			disc: manifest.disc,
			no: manifest.no,
			durationMs: manifest.durationMs,
			bytes: manifest.bytes,
			sha256: manifest.sha256,
			etag: manifest.etag,
			contentType: manifest.contentType,
			addedAt: now()
		};
		await idbPut('downloadManifests', local.key, local);
		this.trackManifests = [
			...this.trackManifests.filter((entry) => entry.trackId !== local.trackId),
			local
		];
		this.setJob(job, {
			state: 'complete',
			completedTracks: 1,
			completedBytes: record.bytes,
			currentTrackTitle: null
		});
		this.removeJobLater(job.key);
		this.broadcast();
	}

	private async processAlbumJob(job: DownloadJob, signal: AbortSignal): Promise<void> {
		job = this.setJob(job, { state: 'preparing', error: null }) ?? job;
		let manifest = await this.loadAlbumManifest(job.id, signal);
		let tracks = [...manifest.tracks].sort(compareRows);
		let art = await this.ensureArt(manifest.art, signal);
		let totalBytes = tracks.reduce((sum, track) => sum + track.bytes, 0);
		job =
			this.setJob(job, {
				state: 'downloading',
				manifest,
				totalTracks: tracks.length,
				completedTracks: 0,
				totalBytes,
				completedBytes: 0,
				currentTrackTitle: null
			}) ?? job;
		let completedBytes = 0;
		let completedTracks = 0;
		let index = 0;
		while (index < tracks.length) {
			if (signal.aborted) throw new DOMException('Aborted', 'AbortError');
			let track = tracks[index];
			job =
				this.setJob(job, {
					currentTrackTitle: track.title,
					completedTracks,
					completedBytes
				}) ?? job;
			let record: LocalTrackRecord;
			try {
				record = await this.ensureTrack(track, signal, job, completedBytes, totalBytes);
			} catch (error) {
				if (!(error instanceof StaleDownloadError)) throw error;
				await this.invalidateTrack(track);
				manifest = await this.loadAlbumManifest(job.id, signal);
				tracks = [...manifest.tracks].sort(compareRows);
				art = await this.ensureArt(manifest.art, signal);
				totalBytes = tracks.reduce((sum, entry) => sum + entry.bytes, 0);
				job =
					this.setJob(job, {
						manifest,
						totalTracks: tracks.length,
						totalBytes,
						currentTrackTitle: null
					}) ?? job;
				const replacement = tracks.find((entry) => entry.trackId === track.trackId);
				if (!replacement) continue;
				track = replacement;
				record = await this.ensureTrack(track, signal, job, completedBytes, totalBytes);
			}
			completedBytes += record.bytes;
			completedTracks += 1;
			index += 1;
		}
		const local: LocalAlbumManifest = {
			key: this.manifestKey('album', manifest.albumId),
			accountKey: job.accountKey,
			albumId: manifest.albumId,
			title: manifest.title,
			artist: manifest.artist,
			year: manifest.year,
			artKey: art?.key ?? null,
			artVersion: manifest.art?.version ?? null,
			state: manifest.missing.length > 0 ? 'partial' : 'complete',
			tracks: tracks.map((track) => ({
				trackId: track.trackId,
				renditionId: track.renditionId,
				disc: track.disc,
				no: track.no,
				title: track.title,
				artist: track.artist,
				durationMs: track.durationMs,
				bytes: track.bytes,
				sha256: track.sha256,
				etag: track.etag,
				contentType: track.contentType,
				url: track.url
			})),
			missing: [...manifest.missing].sort(compareRows) as LocalAlbumMissing[],
			addedAt: now(),
			verifiedAt: now()
		};
		await idbPut('downloadManifests', local.key, local);
		this.albumManifests = [
			...this.albumManifests.filter((entry) => entry.albumId !== local.albumId),
			local
		];
		this.setJob(job, {
			state: 'complete',
			completedTracks,
			completedBytes,
			currentTrackTitle: null
		});
		this.removeJobLater(job.key);
		this.broadcast();
	}

	private async ensureTrack(
		track: DownloadTrackManifest | LocalAlbumTrack,
		signal: AbortSignal,
		job: DownloadJob,
		completedBytes: number,
		totalBytes: number
	): Promise<LocalTrackRecord> {
		const accountKey = job.accountKey;
		const existing = this.recordForRendition(track.renditionId);
		if (existing) {
			const file = await getDownloadFile(accountKey, existing.path);
			if (
				file &&
				file.size === track.bytes &&
				existing.bytes === track.bytes &&
				existing.sha256 === track.sha256 &&
				existing.etag === track.etag
			) {
				await this.deletePart(accountKey, track.renditionId);
				this.updateProgress(job, completedBytes + track.bytes, totalBytes, track.title);
				return existing;
			}
			await this.invalidateTrack(track);
		}

		return this.withRenditionLock(accountKey, track.renditionId, async () => {
			const partPath = this.audioPath(track.renditionId, true);
			const finalPath = this.audioPath(track.renditionId, false);
			const partKey = this.partKey(track.renditionId);
			let offset = await this.resumeOffset(track, partPath, partKey);

			const estimated = (await navigator.storage?.estimate?.()) ?? null;
			if (estimated?.quota && estimated.usage) {
				const accountBytes = this.trackRecords.reduce((sum, entry) => sum + entry.bytes, 0);
				if (
					estimated.usage + Math.max(0, track.bytes - offset) > estimated.quota * 0.9 ||
					accountBytes + track.bytes > ACCOUNT_CAP_BYTES
				) {
					throw new Error('Not enough space for this download.');
				}
			}

			let preparingRetries = 0;
			while (offset < track.bytes) {
				if (signal.aborted) throw new DOMException('Aborted', 'AbortError');
				const start = offset;
				const requestedEnd = Math.min(start + CHECKPOINT_BYTES - 1, track.bytes - 1);
				const requestedLength = requestedEnd - start + 1;
				const headers: HeadersInit = { Range: `bytes=${start}-${requestedEnd}` };
				if (start > 0) headers['If-Range'] = track.etag;
				const response = await fetch(track.url, {
					credentials: 'same-origin',
					headers,
					signal
				});
				if (response.status === 410 || response.status === 416) {
					throw new StaleDownloadError('The download changed.');
				}
				if (response.status === 409) {
					preparingRetries += 1;
					if (preparingRetries > 40) throw new Error('The download is still preparing.');
					await sleep(retryAfterMs(response.headers.get('retry-after')), signal);
					continue;
				}
				if (!response.ok) throw await responseError(response);
				const etag = response.headers.get('etag');
				if (!etag || etag !== track.etag) throw new StaleDownloadError('The download changed.');
				if (!this.contentTypeMatches(response.headers.get('content-type'), track.contentType)) {
					throw new Error('The server returned the wrong audio type.');
				}
				const reader = response.body?.getReader();
				if (!reader) throw new Error('The download had no body.');
				const stream: StreamState = { reader, pending: null };

				if (response.status === 206) {
					const range = contentRange(response.headers.get('content-range'));
					if (
						!range ||
						range.start !== start ||
						range.end !== requestedEnd ||
						range.total !== track.bytes
					) {
						throw new Error('The download range was invalid.');
					}
					const declaredLength = Number(response.headers.get('content-length'));
					if (
						!Number.isSafeInteger(declaredLength) ||
						declaredLength !== requestedLength
					) {
						throw new Error('The download length was invalid.');
					}
					const data = await readExactly(stream, requestedLength);
					offset = await this.commitCheckpoint(
						track,
						partPath,
						partKey,
						start,
						data,
						job,
						completedBytes,
						totalBytes
					);
					continue;
				}

				if (response.status === 200) {
					const declaredLength = Number(response.headers.get('content-length'));
					if (
						!Number.isSafeInteger(declaredLength) ||
						declaredLength !== track.bytes
					) {
						throw new Error('The download length was invalid.');
					}
					// A 200 is a legal full response when the server ignored Range or
					// If-Range. It always starts at zero, so discard any earlier part and
					// rebuild it in bounded, separately committed checkpoints.
					if (start > 0) {
						await this.deletePart(accountKey, track.renditionId);
						offset = 0;
					}
					let written = 0;
					while (written < track.bytes) {
						const size = Math.min(CHECKPOINT_BYTES, track.bytes - written);
						const data = await readExactly(stream, size);
						offset = await this.commitCheckpoint(
							track,
							partPath,
							partKey,
							written,
							data,
							job,
							completedBytes,
							totalBytes
						);
						written += size;
					}
					continue;
				}

				throw new Error('The server returned an invalid download response.');
			}

			const part = await getDownloadFile(accountKey, partPath);
			if (!part || part.size !== track.bytes) throw new Error('The download was incomplete.');
			const digest = await sha256Hex(await part.arrayBuffer());
			if (digest !== track.sha256) {
				await this.deletePart(accountKey, track.renditionId);
				throw new Error('The downloaded file did not match its digest.');
			}
			await writeDownloadFile(accountKey, finalPath, part.stream());
			const final = await getDownloadFile(accountKey, finalPath);
			if (!final || final.size !== track.bytes) {
				await deleteDownloadFile(accountKey, finalPath);
				throw new Error('The downloaded file was incomplete.');
			}
			await this.deletePart(accountKey, track.renditionId);
			const record: LocalTrackRecord = {
				key: this.trackKey(track.renditionId),
				accountKey,
				renditionId: track.renditionId,
				trackId: track.trackId,
				title: track.title,
				artist: track.artist,
				albumId: 'albumId' in track ? track.albumId : null,
				disc: track.disc,
				no: track.no,
				durationMs: track.durationMs,
				bytes: track.bytes,
				sha256: track.sha256,
				etag: track.etag,
				contentType: track.contentType,
				path: finalPath,
				verifiedAt: now()
			};
			await idbPut('downloadTracks', record.key, record);
			this.trackRecords = [
				...this.trackRecords.filter((entry) => entry.renditionId !== record.renditionId),
				record
			];
			this.updateProgress(job, completedBytes + track.bytes, totalBytes, track.title);
			return record;
		});
	}

	private contentTypeMatches(actual: string | null, expected: string): boolean {
		if (!actual) return false;
		return (
			actual.split(';', 1)[0].trim().toLowerCase() ===
			expected.split(';', 1)[0].trim().toLowerCase()
		);
	}

	private async resumeOffset(
		track: DownloadTrackManifest | LocalAlbumTrack,
		partPath: string,
		partKey: string
	): Promise<number> {
		const accountKey = this.accountKey;
		if (!accountKey) return 0;
		const part = await getDownloadFile(accountKey, partPath);
		const journal = await idbGet<LocalPartRecord>('downloadParts', partKey);
		if (
			!journal ||
			journal.accountKey !== accountKey ||
			journal.renditionId !== track.renditionId ||
			journal.etag !== track.etag ||
			journal.bytes !== track.bytes ||
			journal.offset < 0 ||
			journal.offset > track.bytes
		) {
			await deleteDownloadFile(accountKey, partPath);
			await idbDelete('downloadParts', partKey).catch(() => undefined);
			return 0;
		}
		if (part && part.size >= journal.offset) {
			if (part.size > journal.offset) {
				await truncateDownloadFile(accountKey, partPath, journal.offset);
			}
			return journal.offset;
		}
		if (part && part.size < journal.offset) {
			await this.writePartRecord(track, partKey, part.size);
			return part.size;
		}
		await deleteDownloadFile(accountKey, partPath);
		await idbDelete('downloadParts', partKey).catch(() => undefined);
		return 0;
	}

	private async commitCheckpoint(
		track: DownloadTrackManifest | LocalAlbumTrack,
		partPath: string,
		partKey: string,
		offset: number,
		data: Uint8Array,
		job: DownloadJob,
		completedBytes: number,
		totalBytes: number
	): Promise<number> {
		const accountKey = this.accountKey;
		if (!accountKey) throw new Error('Sign in to download.');
		const handle = await getFileHandle(accountKey, partPath, true);
		const writable = await handle.createWritable(
			offset > 0 ? { keepExistingData: true } : undefined
		);
		try {
			if (offset > 0) await writable.seek(offset);
			const copy = new Uint8Array(data.byteLength);
			copy.set(data);
			await writable.write(copy);
			await writable.close();
		} catch (error) {
			try {
				await writable.abort();
			} catch {
				// The stream may already be closed.
			}
			throw error;
		}
		const part = await getDownloadFile(accountKey, partPath);
		const next = offset + data.byteLength;
		if (!part || part.size !== next) throw new Error('The download checkpoint was incomplete.');
		await this.writePartRecord(track, partKey, next);
		this.updateProgress(job, completedBytes + next, totalBytes, track.title);
		return next;
	}

	private async writePartRecord(
		track: DownloadTrackManifest | LocalAlbumTrack,
		partKey: string,
		offset: number
	): Promise<void> {
		const accountKey = this.accountKey;
		if (!accountKey) throw new Error('Sign in to download.');
		const record: LocalPartRecord = {
			key: partKey,
			accountKey,
			renditionId: track.renditionId,
			etag: track.etag,
			bytes: track.bytes,
			offset,
			updatedAt: now()
		};
		await idbPut('downloadParts', partKey, record);
	}

	private async deletePart(accountKey: string, renditionId: string): Promise<void> {
		await deleteDownloadFile(accountKey, this.audioPath(renditionId, true));
		await idbDelete('downloadParts', this.partKey(renditionId)).catch(() => undefined);
	}

	private async ensureArt(
		art: { id: string; version: string; url: string } | null,
		signal: AbortSignal
	): Promise<LocalArtRecord | null> {
		if (!art || !this.accountKey) return null;
		const accountKey = this.accountKey;
		const key = this.artKey(art.id, art.version);
		const existing = this.artRecords.find((record) => record.key === key);
		if (existing) {
			const file = await getDownloadFile(accountKey, existing.path);
			if (file && file.size === existing.bytes) return existing;
			await idbDelete('downloadArt', key).catch(() => undefined);
			this.artRecords = this.artRecords.filter((record) => record.key !== key);
		}
		const response = await fetch(art.url, { credentials: 'same-origin', signal });
		if (!response.ok) throw await responseError(response);
		const contentType = response.headers.get('content-type') ?? '';
		if (!contentType.toLowerCase().startsWith('image/')) {
			throw new Error('The album artwork was invalid.');
		}
		const blob = await response.blob();
		if (blob.size === 0) throw new Error('The album artwork was empty.');
		const path = `art/${artFileName(art.id, art.version)}`;
		await writeDownloadFile(accountKey, path, blob);
		const record: LocalArtRecord = {
			key,
			accountKey,
			albumId: art.id,
			version: art.version,
			path,
			contentType,
			bytes: blob.size,
			etag: response.headers.get('etag'),
			addedAt: now()
		};
		await idbPut('downloadArt', key, record);
		this.artRecords = [...this.artRecords.filter((entry) => entry.key !== key), record];
		return record;
	}

	private async loadTrackManifest(
		trackId: string,
		signal: AbortSignal
	): Promise<DownloadTrackManifest> {
		for (let attempt = 0; attempt < 60; attempt += 1) {
			const response = await fetch(manifestURL(`/api/v1/downloads/tracks/${encodeURIComponent(trackId)}`), {
				credentials: 'same-origin',
				signal
			});
			if (response.status === 202) {
				const body = (await response.json().catch(() => null)) as {
					retryAfterMs?: number;
				} | null;
				await sleep(Math.max(250, Math.min(5000, body?.retryAfterMs ?? 1500)), signal);
				continue;
			}
			if (!response.ok) throw await responseError(response);
			const manifest = (await response.json()) as DownloadTrackManifest;
			if (manifest.state !== 'ready') throw new Error('The download was not ready.');
			return manifest;
		}
		throw new Error('The download is still preparing.');
	}

	private async loadAlbumManifest(
		albumId: string,
		signal: AbortSignal
	): Promise<DownloadAlbumManifest> {
		for (let attempt = 0; attempt < 60; attempt += 1) {
			const response = await fetch(manifestURL(`/api/v1/downloads/albums/${encodeURIComponent(albumId)}`), {
				credentials: 'same-origin',
				signal
			});
			if (response.status === 202) {
				const body = (await response.json().catch(() => null)) as {
					retryAfterMs?: number;
				} | null;
				await sleep(Math.max(250, Math.min(5000, body?.retryAfterMs ?? 1500)), signal);
				continue;
			}
			if (!response.ok) throw await responseError(response);
			return (await response.json()) as DownloadAlbumManifest;
		}
		throw new Error('The album download is still preparing.');
	}

	private async invalidateTrack(
		track: DownloadTrackManifest | LocalAlbumTrack
	): Promise<void> {
		const accountKey = this.accountKey;
		if (!accountKey) return;
		const existing = this.recordForRendition(track.renditionId);
		if (existing && existing.accountKey === accountKey) {
			await idbDelete('downloadTracks', existing.key).catch(() => undefined);
			this.trackRecords = this.trackRecords.filter((entry) => entry.key !== existing.key);
			await this.releaseAudioRecord(existing, true);
		}
		await this.deletePart(accountKey, track.renditionId);
	}

	/**
	 * Deletes manifest-less renditions, artwork, journals, part rows, and files.
	 * Completed jobs are history, never pins. Only this account's namespace is
	 * touched. Playback keeps an object URL alive while the audio element still
	 * uses it, and the file is removed when that playback ends.
	 */
	private sweep(): Promise<void> {
		const accountKey = this.accountKey;
		if (!accountKey) return Promise.resolve();
		if (this.sweepPromise) return this.sweepPromise;
		let sweep!: Promise<void>;
		sweep = (async () => {
			try {
				// While this tab holds the account lock, no other tab can be
				// writing a rendition; in-memory journals close the write gap.
				if (this.running && this.accountLockKey === accountKey) {
					await this.performSweep(accountKey);
				} else {
					await this.withAccountLock(accountKey, () => this.performSweep(accountKey));
				}
			} catch {
				// Reconciliation is best effort. A failed sweep must not block
				// queue processing or the delete the caller already committed.
			} finally {
				if (this.sweepPromise === sweep) this.sweepPromise = null;
			}
		})();
		this.sweepPromise = sweep;
		return sweep;
	}

	private async performSweep(accountKey: string): Promise<void> {
		if (this.accountKey !== accountKey) return;
		const [manifests, storedJobs, records, art, parts] = await Promise.all([
			idbGetAll<LocalAlbumManifest | LocalTrackManifest>('downloadManifests'),
			idbGetAll<DownloadJob>('downloadJobs'),
			idbGetAll<LocalTrackRecord>('downloadTracks'),
			idbGetAll<LocalArtRecord>('downloadArt'),
			idbGetAll<LocalPartRecord>('downloadParts')
		]);
		if (this.accountKey !== accountKey) return;

		const referencedTracks = new Set<string>();
		const referencedArt = new Set<string>();
		const jobRenditions = new Set<string>();
		for (const manifest of manifests) {
			if (manifest.accountKey !== accountKey) continue;
			if ('trackId' in manifest) {
				referencedTracks.add(manifest.renditionId);
				if (manifest.artKey) referencedArt.add(manifest.artKey);
			} else {
				for (const track of manifest.tracks) referencedTracks.add(track.renditionId);
				if (manifest.artKey) referencedArt.add(manifest.artKey);
			}
		}
		const addJob = (job: DownloadJob): void => {
			if (job.accountKey !== accountKey || job.state === 'complete' || !job.manifest) return;
			if ('trackId' in job.manifest) {
				referencedTracks.add(job.manifest.renditionId);
				jobRenditions.add(job.manifest.renditionId);
				if (job.manifest.art) {
					referencedArt.add(this.artKey(job.manifest.art.id, job.manifest.art.version));
				}
			} else {
				for (const track of job.manifest.tracks) {
					referencedTracks.add(track.renditionId);
					jobRenditions.add(track.renditionId);
				}
				if (job.manifest.art) {
					referencedArt.add(this.artKey(job.manifest.art.id, job.manifest.art.version));
				}
			}
		};
		for (const job of storedJobs) addJob(job);
		// In-memory journals cover the gap between a completed transfer and its
		// asynchronous IndexedDB write.
		for (const job of this.jobs) addJob(job);

		const pinsRendition = (renditionId: string): boolean =>
			referencedTracks.has(renditionId) || this.activeJobRendition(renditionId, accountKey);
		const pinsArt = (key: string): boolean =>
			referencedArt.has(key) || this.activeJobArt(key, accountKey);

		let removed = 0;
		for (const job of storedJobs) {
			if (job.accountKey !== accountKey) continue;
			if (job.state !== 'complete' && !unsupportedJob(job)) continue;
			const live = this.jobs.find((entry) => entry.key === job.key);
			if (live && live.state !== 'complete') continue;
			await idbDelete('downloadJobs', job.key).catch(() => undefined);
		}
		this.jobs = this.jobs.filter(
			(job) => job.accountKey !== accountKey || job.state !== 'complete'
		);

		for (const record of records) {
			if (record.accountKey !== accountKey || pinsRendition(record.renditionId)) continue;
			if (removed >= MAX_SWEEP_REMOVALS) break;
			await idbDelete('downloadTracks', record.key).catch(() => undefined);
			await this.releaseAudioRecord(record, true);
			removed += 1;
		}
		this.trackRecords = this.trackRecords.filter(
			(record) => record.accountKey !== accountKey || pinsRendition(record.renditionId)
		);

		for (const record of art) {
			if (record.accountKey !== accountKey || pinsArt(record.key)) continue;
			if (removed >= MAX_SWEEP_REMOVALS) break;
			await idbDelete('downloadArt', record.key).catch(() => undefined);
			await deleteDownloadFile(accountKey, record.path);
			this.revokeArt(record.key);
			removed += 1;
		}
		this.artRecords = this.artRecords.filter(
			(record) => record.accountKey !== accountKey || pinsArt(record.key)
		);
		this.artUrls = Object.fromEntries(
			Object.entries(this.artUrls).filter(([key]) => pinsArt(key))
		);

		for (const part of parts) {
			if (part.accountKey !== accountKey) continue;
			if (
				jobRenditions.has(part.renditionId) ||
				this.activeJobRendition(part.renditionId, accountKey)
			) {
				continue;
			}
			if (removed >= MAX_SWEEP_REMOVALS) break;
			await deleteDownloadFile(accountKey, this.audioPath(part.renditionId, true));
			await idbDelete('downloadParts', part.key).catch(() => undefined);
			removed += 1;
		}

		// Reconcile files that lost their index row (an interrupted delete or a
		// page closed mid-cleanup). Only this account's own audio/art directory
		// is inspected, and unknown file names are left alone.
		const keepAudio = new Set<string>();
		for (const record of records) {
			if (
				record.accountKey === accountKey &&
				(referencedTracks.has(record.renditionId) ||
					this.activeJobRendition(record.renditionId, accountKey))
			) {
				keepAudio.add(this.fileName(record.path));
			}
		}
		for (const record of this.trackRecords) {
			if (record.accountKey === accountKey) keepAudio.add(this.fileName(record.path));
		}
		for (const renditionId of jobRenditions) {
			keepAudio.add(this.fileName(this.audioPath(renditionId, false)));
			keepAudio.add(this.fileName(this.audioPath(renditionId, true)));
		}
		for (const entry of this.deferredAudio.values()) {
			if (entry.accountKey === accountKey) keepAudio.add(this.fileName(entry.path));
		}
		for (const name of await listDownloadFileNames(accountKey, 'audio')) {
			if (keepAudio.has(name)) continue;
			if (removed >= MAX_SWEEP_REMOVALS) break;
			const match = /^(.+?)(\.bin|\.part)$/.exec(name);
			if (!match) continue;
			if (this.activeJobRendition(match[1], accountKey)) continue;
			await deleteDownloadFile(accountKey, `audio/${name}`);
			removed += 1;
		}

		const keepArt = new Set<string>();
		for (const record of art) {
			if (
				record.accountKey === accountKey &&
				(referencedArt.has(record.key) || this.activeJobArt(record.key, accountKey))
			) {
				keepArt.add(this.fileName(record.path));
			}
		}
		for (const record of this.artRecords) {
			if (record.accountKey === accountKey) keepArt.add(this.fileName(record.path));
		}
		for (const job of storedJobs) {
			if (job.accountKey !== accountKey || job.state === 'complete') continue;
			const jobArt = job.manifest?.art;
			if (jobArt) keepArt.add(artFileName(jobArt.id, jobArt.version));
		}
		for (const job of this.jobs) {
			if (job.accountKey !== accountKey || job.state === 'complete') continue;
			const jobArt = job.manifest?.art;
			if (jobArt) keepArt.add(artFileName(jobArt.id, jobArt.version));
		}
		for (const name of await listDownloadFileNames(accountKey, 'art')) {
			if (keepArt.has(name)) continue;
			if (removed >= MAX_SWEEP_REMOVALS) break;
			if (!name.endsWith('.img')) continue;
			await deleteDownloadFile(accountKey, `art/${name}`);
			removed += 1;
		}
	}

	private activeJobRendition(renditionId: string, accountKey: string | null): boolean {
		return this.jobs.some((job) => {
			if (
				job.accountKey !== accountKey ||
				job.state === 'complete' ||
				!job.manifest
			) {
				return false;
			}
			if ('trackId' in job.manifest) return job.manifest.renditionId === renditionId;
			return job.manifest.tracks.some((track) => track.renditionId === renditionId);
		});
	}

	private activeJobArt(key: string, accountKey: string | null): boolean {
		return this.jobs.some((job) => {
			if (job.accountKey !== accountKey || job.state === 'complete') return false;
			const art = job.manifest?.art;
			return Boolean(art && this.artKey(art.id, art.version) === key);
		});
	}

	private async releaseAudioRecord(
		record: LocalTrackRecord,
		removeFile: boolean
	): Promise<void> {
		const url = this.audioUrls.get(record.key);
		if (url && this.audioUses(url)) {
			// The element may still be streaming this blob. Keep the URL valid
			// and remove the file once playback lets go of it.
			const previous = this.deferredAudio.get(record.key);
			if (previous && previous.url !== url && !this.audioUses(previous.url)) {
				URL.revokeObjectURL(previous.url);
			}
			this.deferredAudio.set(record.key, {
				accountKey: record.accountKey,
				url,
				path: record.path,
				renditionId: record.renditionId
			});
			this.watchAudioElement();
			if (removeFile) {
				await deleteDownloadFile(record.accountKey, this.audioPath(record.renditionId, true));
			}
			return;
		}
		if (url) {
			URL.revokeObjectURL(url);
			this.audioUrls.delete(record.key);
		}
		if (removeFile) {
			await deleteDownloadFile(record.accountKey, record.path);
			await deleteDownloadFile(record.accountKey, this.audioPath(record.renditionId, true));
		}
	}

	private audioElement(): HTMLAudioElement | null {
		if (typeof document === 'undefined') return null;
		return document.querySelector('audio');
	}

	private audioUses(url: string): boolean {
		const audio = this.audioElement();
		if (!audio || !audio.getAttribute('src') || audio.ended) return false;
		return audio.src === url || audio.currentSrc === url;
	}

	private watchAudioElement(): void {
		const audio = this.audioElement();
		if (!audio || this.watchedAudio === audio) return;
		this.watchedAudio = audio;
		const flush = () => void this.flushDeferredAudio();
		for (const type of ['emptied', 'ended', 'error', 'abort', 'loadstart']) {
			audio.addEventListener(type, flush);
		}
	}

	private async flushDeferredAudio(): Promise<void> {
		if (this.deferredAudio.size === 0) return;
		for (const [key, entry] of [...this.deferredAudio]) {
			if (this.audioUses(entry.url)) continue;
			this.deferredAudio.delete(key);
			URL.revokeObjectURL(entry.url);
			if (this.audioUrls.get(key) === entry.url) this.audioUrls.delete(key);
			// A re-download may have written a fresh record at the same path.
			// Its file belongs to that record, not to this stale URL, and a
			// rendition lock from another tab must win.
			const replaced = this.trackRecords.some(
				(record) => record.accountKey === entry.accountKey && record.path === entry.path
			);
			if (!replaced) {
				await this.withAvailableRenditionLock(entry.accountKey, entry.renditionId, () =>
					deleteDownloadFile(entry.accountKey, entry.path)
				);
			}
		}
		void this.refreshStorage();
	}

	private async withAvailableRenditionLock(
		accountKey: string,
		renditionId: string,
		task: () => Promise<void>
	): Promise<boolean> {
		const locks = (navigator as Navigator & { locks?: LockManagerLike }).locks;
		if (!locks?.request) {
			await task();
			return true;
		}
		let acquired = false;
		await locks.request(
			`music-download-rendition:${accountKey}:${renditionId}`,
			{ ifAvailable: true, mode: 'exclusive' },
			async (lock) => {
				if (!lock) return;
				acquired = true;
				await task();
			}
		);
		return acquired;
	}

	private fileName(path: string): string {
		return path.split('/').filter(Boolean).pop() ?? path;
	}

	private setJob(job: DownloadJob, patch: Partial<DownloadJob>): DownloadJob | null {
		const next: DownloadJob = { ...job, ...patch, updatedAt: now() };
		const index = this.jobs.findIndex((entry) => entry.key === next.key);
		if (index < 0) return null;
		this.jobs = this.jobs.map((entry) => (entry.key === next.key ? next : entry));
		// `next` can inherit Svelte state proxies through `job.manifest`, and
		// IndexedDB cannot structured-clone a proxy. Persist a plain snapshot so
		// a failed or paused journal survives a reload.
		const stored = JSON.parse(JSON.stringify(next)) as DownloadJob;
		void idbPut('downloadJobs', stored.key, stored).catch(() => undefined);
		return next;
	}

	private updateProgress(
		job: DownloadJob,
		downloadedBytes: number,
		totalBytes: number,
		currentTrackTitle: string | null
	): void {
		const stamp = Date.now();
		const save = stamp - this.progressSaveAt >= PROGRESS_SAVE_MS;
		if (save) this.progressSaveAt = stamp;
		const current = this.jobs.find((entry) => entry.key === job.key);
		if (!current) return;
		const next: DownloadJob = {
			...current,
			state: 'downloading',
			completedBytes: Math.max(0, Math.min(downloadedBytes, totalBytes || downloadedBytes)),
			totalBytes: totalBytes || current.totalBytes,
			currentTrackTitle,
			updatedAt: now()
		};
		this.jobs = this.jobs.map((entry) => (entry.key === next.key ? next : entry));
		if (save) {
			const stored = JSON.parse(JSON.stringify(next)) as DownloadJob;
			void idbPut('downloadJobs', stored.key, stored).catch(() => undefined);
		}
	}

	private removeJobLater(key: string): void {
		setTimeout(() => {
			this.jobs = this.jobs.filter((entry) => entry.key !== key || entry.state !== 'complete');
			// A new download of the same track may already own this key. Only
			// delete the journal row if it is still the finished one.
			void idbGet<DownloadJob>('downloadJobs', key)
				.then((stored) => {
					if (!stored || stored.state === 'complete') return idbDelete('downloadJobs', key);
				})
				.catch(() => undefined);
		}, 1200);
	}

	private broadcast(): void {
		if (!this.accountKey) return;
		broadcast({ type: 'downloads', accountKey: this.accountKey });
	}

	private jobKey(kind: 'track' | 'album', id: string): string {
		return `${this.accountKey}|${kind}|${id}`;
	}

	private manifestKey(kind: 'track' | 'album', id: string): string {
		return `${this.accountKey}|${kind}|${id}`;
	}

	private trackKey(renditionId: string): string {
		return `${this.accountKey}|${renditionId}`;
	}

	private partKey(renditionId: string): string {
		return `${this.accountKey}|${renditionId}`;
	}

	private artKey(albumId: string, version: string): string {
		return `${this.accountKey}|${albumId}|${version}`;
	}

	private audioPath(renditionId: string, part: boolean): string {
		return `audio/${renditionId}${part ? PART_SUFFIX : '.bin'}`;
	}

	private revokeArt(key: string): void {
		const url = this.artUrls[key];
		if (url) URL.revokeObjectURL(url);
		this.artUrls = Object.fromEntries(Object.entries(this.artUrls).filter(([entry]) => entry !== key));
	}

	private revokeUrls(): void {
		for (const url of this.audioUrls.values()) URL.revokeObjectURL(url);
		this.audioUrls.clear();
		for (const entry of this.deferredAudio.values()) URL.revokeObjectURL(entry.url);
		this.deferredAudio.clear();
		for (const url of Object.values(this.artUrls)) URL.revokeObjectURL(url);
		this.artUrls = {};
		this.pendingArt.clear();
	}
}

export const downloads = new DownloadsStore();
