<script lang="ts">
	import {
		APP_GLYPH_PATH,
		APP_GLYPH_STROKE,
		APP_TILE_RADIUS
	} from '#lib/state/app-icon-spec.ts';

	interface Props {
		size?: number;
		/** The official tile: accent rounded square, glyph in accent-ink. */
		tile?: boolean;
		class?: string;
	}

	let { size = 28, tile = true, class: className = '' }: Props = $props();
	let glyph = $derived(tile ? 'var(--accent-ink)' : 'var(--accent)');
</script>

<!-- Decorative: the surrounding link or heading carries the name. The path,
	 stroke and tile radius come from app-icon-spec.ts, the same source the
	 icon generator and boot shell use, so the mark cannot drift. -->
<svg
	class={className}
	width={size}
	height={size}
	viewBox="0 0 512 512"
	aria-hidden="true"
	focusable="false"
	data-app-logo
>
	{#if tile}
		<rect width="512" height="512" rx={APP_TILE_RADIUS} fill="var(--accent)" />
	{/if}
	<path
		d={APP_GLYPH_PATH}
		fill={glyph}
		stroke={glyph}
		stroke-width={APP_GLYPH_STROKE}
		stroke-linejoin="round"
	/>
</svg>

<style>
	svg {
		display: block;
		flex: none;
	}
</style>
