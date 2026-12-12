<script lang="ts">
	import Artwork from './Artwork.svelte';

	interface Props {
		id: string;
		artUrls: string[];
		eager?: boolean;
		class?: string;
	}

	let { id, artUrls, eager = false, class: className = '' }: Props = $props();

	let tiles = $derived(
		Array.from({ length: 4 }, (_, index) => ({
			key: `${id}:tile:${index}`,
			src: artUrls[index] ?? null
		}))
	);
</script>

<span class="mosaic {className}" aria-hidden="true">
	{#each tiles as tile (tile.key)}
		<span class="tile">
			<Artwork id={tile.key} src={tile.src} {eager} />
		</span>
	{/each}
</span>

<style>
	.mosaic {
		display: grid;
		grid-template-columns: repeat(2, minmax(0, 1fr));
		gap: 4px;
		aspect-ratio: 1;
		border-radius: 8px;
		overflow: hidden;
		background: var(--surface);
	}

	.tile {
		display: block;
		min-width: 0;
		min-height: 0;
		overflow: hidden;
		background: var(--surface);
	}

	.tile :global(.artwork) {
		height: 100%;
	}
</style>
