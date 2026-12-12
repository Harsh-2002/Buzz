import type { DownloadJob } from './types.ts';

export interface DownloadQueueCounts {
	active: number;
	queued: number;
	paused: number;
	failed: number;
	total: number;
}

export function downloadPercent(job: DownloadJob | null | undefined): number {
	if (!job || job.totalBytes <= 0) return 0;
	return Math.min(100, Math.round((job.completedBytes / job.totalBytes) * 100));
}

export function downloadStateText(job: DownloadJob): string {
	if (job.state === 'failed') {
		return job.error ? `Failed · ${job.error}` : 'Failed';
	}
	if (job.state === 'paused') {
		if (job.waiting) return 'Waiting for a connection';
		return job.error ? `Paused · ${job.error}` : 'Paused';
	}
	if (job.state === 'preparing') return 'Preparing…';
	if (job.state === 'queued') return 'Queued';
	if (job.state === 'complete') return 'Downloaded';
	return `Downloading ${downloadPercent(job)}%${
		job.currentTrackTitle ? ` · ${job.currentTrackTitle}` : ''
	}`;
}

export function queueCounts(jobs: readonly DownloadJob[]): DownloadQueueCounts {
	const counts: DownloadQueueCounts = { active: 0, queued: 0, paused: 0, failed: 0, total: 0 };
	for (const job of jobs) {
		if (job.state === 'complete') continue;
		counts.total += 1;
		if (job.state === 'preparing' || job.state === 'downloading') counts.active += 1;
		else if (job.state === 'queued') counts.queued += 1;
		else if (job.state === 'paused') counts.paused += 1;
		else if (job.state === 'failed') counts.failed += 1;
	}
	return counts;
}

export function queueSummary(jobs: readonly DownloadJob[]): string {
	const counts = queueCounts(jobs);
	if (counts.total === 0) return 'No downloads in progress';
	const parts: string[] = [];
	if (counts.active > 0) {
		parts.push(`${counts.active} active`);
	}
	if (counts.queued > 0) {
		parts.push(`${counts.queued} queued`);
	}
	if (counts.paused > 0) {
		parts.push(`${counts.paused} paused`);
	}
	if (counts.failed > 0) {
		parts.push(`${counts.failed} failed`);
	}
	return parts.join(' · ');
}

export function compareQueueJobs(a: DownloadJob, b: DownloadJob): number {
	return a.addedAt.localeCompare(b.addedAt) || a.key.localeCompare(b.key);
}
