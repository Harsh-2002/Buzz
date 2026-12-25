<script lang="ts">
	import Skeleton from './Skeleton.svelte';

	interface Props {
		rows?: number;
		showIndex?: boolean;
		showArt?: boolean;
		label?: string;
		class?: string;
	}

	let {
		rows = 8,
		showIndex = false,
		showArt = true,
		label = 'Loading songs…',
		class: className = ''
	}: Props = $props();

	const titleWidths = [46, 34, 52, 40, 58, 36, 48, 42, 55, 38];
	const metaWidths = [32, 26, 38, 29, 35, 24, 33, 28, 36, 25];
</script>

<div class="track-skeleton {className}" role="status" aria-busy="true" aria-label={label}>
	{#each Array(rows) as _, index (index)}
		<div
			class="track-skeleton-row"
			class:with-index={showIndex}
			class:with-art={showArt}
			aria-hidden="true"
		>
			{#if showIndex}
				<Skeleton class="sk-index" width="1rem" height="0.7rem" radius="var(--radius-pill)" />
			{/if}
			{#if showArt}
				<Skeleton class="sk-art" width="40px" height="40px" radius="var(--radius-sm)" />
			{/if}
			<span class="sk-copy">
				<Skeleton
					class="sk-title"
					width={`${titleWidths[index % titleWidths.length]}%`}
					height="0.82rem"
					radius="var(--radius-pill)"
				/>
				<Skeleton
					class="sk-meta"
					width={`${metaWidths[index % metaWidths.length]}%`}
					height="0.66rem"
					radius="var(--radius-pill)"
				/>
			</span>
			<Skeleton class="sk-duration" width="2.25rem" height="0.65rem" radius="var(--radius-pill)" />
		</div>
	{/each}
</div>

<style>
	.track-skeleton {
		display: grid;
		grid-template-columns: minmax(0, 1fr);
		gap: var(--row-gap);
		min-width: 0;
		container: track-skeleton / inline-size;
	}

	.track-skeleton-row {
		display: grid;
		grid-template-columns: minmax(0, 1fr) auto;
		align-items: center;
		column-gap: var(--row-gap);
		min-height: var(--row);
		padding: var(--row-pad-y) var(--row-pad-x);
	}

	.track-skeleton-row.with-art {
		grid-template-columns: 40px minmax(0, 1fr) auto;
	}

	.track-skeleton-row.with-index {
		grid-template-columns: 1.75rem minmax(0, 1fr) auto;
	}

	.track-skeleton-row.with-index.with-art {
		grid-template-columns: 1.75rem 40px minmax(0, 1fr) auto;
	}

	.sk-index {
		justify-self: center;
	}

	.sk-copy {
		display: grid;
		gap: var(--space-2);
		min-width: 0;
	}

	@media (width < 600px) {
		.sk-duration {
			display: none;
		}
	}

	@container (max-width: 19rem) {
		.sk-duration {
			display: none;
		}
	}
</style>
