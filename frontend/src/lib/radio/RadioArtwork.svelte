<script lang="ts">
	import Icon from '#lib/components/Icon.svelte';
	import type { Track } from './api/types.ts';

	let { track, eager = false }: { track: Track | null; eager?: boolean } = $props();
	let failed = $state('');
	let source = $derived.by(() => {
		const path = track?.artUrl;
		return path && /^\/api\/v1\/radio\/tracks\/[^/?#]+\/art(?:\?[^#]*)?$/.test(path) ? path : null;
	});
</script>

<div class="art" aria-hidden="true">
	<Icon name="album" size={eager ? 32 : 18} strokeWidth={1.5} />
	{#if source && source !== failed}
		{#key source}
			<img src={source} alt="" loading={eager ? 'eager' : 'lazy'} decoding="async" onerror={() => (failed = source ?? '')} />
		{/key}
	{/if}
</div>

<style>
	.art {
		position: relative;
		display: grid;
		width: 100%;
		height: 100%;
		overflow: hidden;
		place-items: center;
		border-radius: inherit;
		background: var(--surface);
		color: var(--faint);
	}
	img {
		position: absolute;
		inset: 0;
		width: 100%;
		height: 100%;
		object-fit: cover;
	}
</style>
