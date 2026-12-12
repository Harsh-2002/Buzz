<script lang="ts">
	import type { Snippet } from 'svelte';

	interface Props {
		/** Names the grid (album-grid, artist-grid, genre-grid) for tests and styling hooks. */
		kind: 'album' | 'artist' | 'genre';
		children: Snippet;
	}

	let { kind, children }: Props = $props();
</script>

<!-- One grid for album, artist and genre cards. Columns follow the width of
     the content frame, not the viewport, so the sidebar can open or collapse
     and the cards keep a comfortable size instead of shrinking as the screen
     grows. -->
<ul class="card-grid {kind}-grid">
	{@render children()}
</ul>

<style>
	.card-grid {
		display: grid;
		grid-template-columns: repeat(auto-fill, minmax(min(100%, 136px), 1fr));
		gap: var(--space-5) var(--space-4);
		min-width: 0;
	}

	/* A card is a grid item: it must be able to shrink to its track even
	   when an unbroken title or name inside it is far wider. */
	.card-grid > :global(*) {
		min-width: 0;
	}

	@media (min-width: 600px) {
		.card-grid {
			grid-template-columns: repeat(auto-fill, minmax(min(100%, 160px), 1fr));
			gap: var(--space-6) var(--space-5);
		}
	}

	/* Landscape phones: smaller covers so a whole row and its titles fit. */
	@media (min-width: 600px) and (max-height: 520px) {
		.card-grid {
			grid-template-columns: repeat(auto-fill, minmax(min(100%, 128px), 1fr));
			gap: var(--space-5) var(--space-4);
		}
	}
</style>
