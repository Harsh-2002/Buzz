export function formatDuration(ms: number): string {
	if (!Number.isFinite(ms) || ms < 0) return '0:00';
	const totalSeconds = Math.floor(ms / 1000);
	const seconds = totalSeconds % 60;
	const minutes = Math.floor(totalSeconds / 60) % 60;
	const hours = Math.floor(totalSeconds / 3600);
	const padded = String(seconds).padStart(2, '0');
	return hours > 0 ? `${hours}:${String(minutes).padStart(2, '0')}:${padded}` : `${minutes}:${padded}`;
}

export function formatTotalDuration(ms: number): string {
	if (!Number.isFinite(ms) || ms <= 0) return '0 min';
	const minutes = Math.round(ms / 60000);
	if (minutes < 60) return `${minutes} min`;
	const hours = Math.floor(minutes / 60);
	const rest = minutes % 60;
	return rest === 0 ? `${hours} hr` : `${hours} hr ${rest} min`;
}

/**
 * The Up next / Queue total line: "3 songs · 10 min". The duration appears
 * only when every upcoming item carries a known duration — a partial sum
 * would understate the total, and an all-unknown one rendered as "0:00".
 * Recommendation-sourced queue items have no duration payload, so their
 * queues show the count alone.
 */
export function formatUpNextSummary(
	count: number,
	durationsMs: readonly (number | null | undefined)[]
): string {
	if (count === 0) return 'Nothing up next';
	const label = `${count} ${count === 1 ? 'song' : 'songs'}`;
	const known =
		durationsMs.length === count &&
		durationsMs.every((duration) => typeof duration === 'number' && duration > 0);
	if (!known) return label;
	const total = durationsMs.reduce<number>((sum, duration) => sum + (duration ?? 0), 0);
	return `${label} · ${total < 60000 ? formatDuration(total) : formatTotalDuration(total)}`;
}

export function formatCount(count: number, singular: string, plural = `${singular}s`): string {
	return `${count.toLocaleString()} ${count === 1 ? singular : plural}`;
}

export function formatSyncedAt(iso: string | null | undefined): string | null {
	if (!iso) return null;
	const date = new Date(iso);
	if (Number.isNaN(date.getTime())) return null;
	return new Intl.DateTimeFormat(undefined, {
		month: 'short',
		day: 'numeric',
		hour: 'numeric',
		minute: '2-digit'
	}).format(date);
}
