<script lang="ts">
	import Skeleton from './Skeleton.svelte';

	interface Props {
		kind?: 'album' | 'artist' | 'genre';
		count?: number;
		label?: string;
	}

	let { kind = 'album', count = 8, label = 'Loading…' }: Props = $props();
	const nameWidths = [72, 58, 66, 48, 76, 62, 54, 70, 60, 50];
	const subWidths = [48, 34, 44, 40, 52, 38, 46, 36, 50, 42];
</script>

<div class="card-skeleton-grid {kind}-skeleton-grid" role="status" aria-busy="true" aria-label={label}>
	{#each Array(count) as _, index (index)}
		<div class="card-skeleton" aria-hidden="true">
			<Skeleton
				class={kind === 'artist' ? 'sk-cover round' : 'sk-cover'}
				width="100%"
				height="auto"
				radius={kind === 'artist' ? '50%' : 'var(--radius)'}
			/>
			<Skeleton
				class="sk-name"
				width={`${nameWidths[index % nameWidths.length]}%`}
				height="0.82rem"
				radius="var(--radius-pill)"
			/>
			<Skeleton
				class="sk-sub"
				width={`${subWidths[index % subWidths.length]}%`}
				height="0.66rem"
				radius="var(--radius-pill)"
			/>
		</div>
	{/each}
</div>

<style>
	.card-skeleton-grid {
		display: grid;
		grid-template-columns: repeat(auto-fill, minmax(min(100%, 136px), 1fr));
		gap: var(--space-5) var(--space-4);
		min-width: 0;
	}

	.card-skeleton {
		display: grid;
		gap: var(--space-2);
		align-content: start;
		min-width: 0;
	}

	.sk-cover {
		aspect-ratio: 1;
		height: auto;
	}

	.sk-name {
		margin-top: var(--space-1);
	}

	@media (min-width: 600px) {
		.card-skeleton-grid {
			grid-template-columns: repeat(auto-fill, minmax(min(100%, 160px), 1fr));
			gap: var(--space-6) var(--space-5);
		}
	}

	@media (min-width: 600px) and (max-height: 520px) {
		.card-skeleton-grid {
			grid-template-columns: repeat(auto-fill, minmax(min(100%, 128px), 1fr));
			gap: var(--space-5) var(--space-4);
		}
	}
</style>
