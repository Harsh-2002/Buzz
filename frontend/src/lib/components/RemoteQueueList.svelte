<script lang="ts">
	import Icon from './Icon.svelte';
	import { formatDuration } from '#lib/format.ts';
	import { devices } from '#lib/devices/store.svelte.ts';
	import type { DeviceQueueEntry } from '#lib/devices/api.ts';

	interface Props {
		/** Entries after the current one, in server order. */
		items: DeviceQueueEntry[];
		onAnnounce?: (message: string) => void;
	}

	let { items, onAnnounce = () => {} }: Props = $props();

	async function playEntry(entry: DeviceQueueEntry): Promise<void> {
		const outcome = await devices.dispatch('play_entry', { entryId: entry.entryId });
		if (outcome.status === 'applied') onAnnounce(`Playing ${entry.title}.`);
	}

	async function removeEntry(entry: DeviceQueueEntry, at: number): Promise<void> {
		const outcome = await devices.dispatch('queue_remove', { entryId: entry.entryId });
		if (outcome.status === 'applied') {
			onAnnounce(`Removed ${entry.title}.`);
			requestAnimationFrame(() => {
				const buttons = document.querySelectorAll<HTMLElement>('.remote-rows .row-remove');
				buttons[Math.min(at, buttons.length - 1)]?.focus({ preventScroll: true });
			});
		}
	}

	async function moveEntry(entry: DeviceQueueEntry, at: number, direction: -1 | 1): Promise<void> {
		// Indices are over the whole server queue; the current entry sits before
		// this list, so upcoming index = at + currentIndex + 1.
		const pb = devices.playback;
		const base = pb ? pb.currentIndex + 1 : 1;
		const target = base + at + direction;
		if (target < base || target >= (pb?.queue.length ?? 0)) return;
		const outcome = await devices.dispatch('queue_move', { entryId: entry.entryId, index: target });
		if (outcome.status === 'applied') {
			onAnnounce(`Moved ${entry.title} to position ${target + 1} of ${pb?.queue.length ?? 0}.`);
		}
	}
</script>

<ul class="remote-rows">
	{#each items as entry, at (entry.entryId)}
		<li class="remote-row">
			<button class="row-main" type="button" aria-label={`Play ${entry.title}`} onclick={() => void playEntry(entry)}>
				<span class="row-copy">
					<span class="row-title" title={entry.title}>{entry.title}</span>
					<span class="row-sub" title={entry.subtitle}>{entry.subtitle || 'Song'}</span>
				</span>
				{#if entry.durationMs}
					<span class="row-time">{formatDuration(entry.durationMs)}</span>
				{/if}
			</button>
			<span class="row-actions">
				<button
					class="icon-button"
					type="button"
					aria-label={`Move ${entry.title} up`}
					disabled={at === 0}
					onclick={() => void moveEntry(entry, at, -1)}
				>
					<Icon name="chevron-up" size={18} />
				</button>
				<button
					class="icon-button"
					type="button"
					aria-label={`Move ${entry.title} down`}
					disabled={at === items.length - 1}
					onclick={() => void moveEntry(entry, at, 1)}
				>
					<Icon name="chevron-down" size={18} />
				</button>
				<button
					class="icon-button row-remove"
					type="button"
					aria-label={`Remove ${entry.title}`}
					onclick={() => void removeEntry(entry, at)}
				>
					<Icon name="close" size={18} />
				</button>
			</span>
		</li>
	{/each}
</ul>

<style>
	.remote-rows {
		display: grid;
		margin: 0;
		padding: 0;
		list-style: none;
	}

	.remote-row {
		display: grid;
		grid-template-columns: minmax(0, 1fr) auto;
		align-items: center;
		min-height: var(--row);
		border-bottom: 1px solid var(--line);
	}

	.row-main {
		display: grid;
		grid-template-columns: minmax(0, 1fr) auto;
		align-items: center;
		gap: var(--space-3);
		min-height: var(--control);
		padding: var(--row-pad-y) var(--row-pad-x);
		border: 0;
		background: transparent;
		color: var(--ink);
		text-align: left;
		cursor: pointer;
		min-width: 0;
	}

	@media (hover: hover) and (pointer: fine) {
		.row-main:hover {
			background: var(--wash);
		}
	}

	.row-copy {
		display: grid;
		gap: var(--space-1);
		min-width: 0;
	}

	.row-title,
	.row-sub {
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.row-title {
		font-size: var(--text-body);
		font-weight: 600;
		line-height: 1.3;
	}

	.row-sub {
		color: var(--muted);
		font-size: var(--text-meta);
		line-height: 1.3;
	}

	.row-time {
		color: var(--faint);
		font-size: var(--text-meta);
		font-variant-numeric: tabular-nums;
	}

	.row-actions {
		display: flex;
		align-items: center;
	}
</style>
