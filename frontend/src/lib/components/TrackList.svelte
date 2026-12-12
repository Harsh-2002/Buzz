<script lang="ts">
	import type { Snippet } from 'svelte';

	interface Props {
		children: Snippet;
		'aria-label'?: string;
		'aria-labelledby'?: string;
	}

	let { children, 'aria-label': ariaLabel, 'aria-labelledby': labelledBy }: Props = $props();
</script>

<!-- The list is the size container the rows query, so Songs, Search, Liked and
     Album rows share one geometry and one narrow-width fallback. -->
<ul class="track-list" aria-label={ariaLabel} aria-labelledby={labelledBy}>
	{@render children()}
</ul>

<style>
	.track-list {
		display: grid;
		grid-template-columns: minmax(0, 1fr);
		gap: var(--row-gap);
		container: track-list / inline-size;
	}
</style>
