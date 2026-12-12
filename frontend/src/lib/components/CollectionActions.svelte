<script lang="ts">
	import type { Snippet } from 'svelte';
	import Icon from './Icon.svelte';

	interface Props {
		/** Accessible name for the action group, e.g. "Album actions". */
		label: string;
		onplay: () => void;
		onshuffle: () => void;
		playDisabled?: boolean;
		shuffleDisabled?: boolean;
		busy?: boolean;
		/** Extra collection actions (Like, Download…) placed after Shuffle. */
		children?: Snippet;
		playButton?: HTMLButtonElement | undefined;
	}

	let {
		label,
		onplay,
		onshuffle,
		playDisabled = false,
		shuffleDisabled = false,
		busy = false,
		children,
		playButton = $bindable()
	}: Props = $props();
</script>

<!-- One action row for album, artist, genre and Liked Songs: Play and Shuffle
     first, then whatever else applies. It wraps on 8 px gaps and every control
     keeps a 44 px target. -->
<div class="actions collection-actions" role="group" aria-label={label} aria-busy={busy}>
	<button
		class="button button--primary"
		type="button"
		bind:this={playButton}
		disabled={playDisabled || busy}
		onclick={onplay}
	>
		<Icon name="play" size={16} filled />
		Play
	</button>
	<button
		class="button button--secondary shuffle-action"
		type="button"
		disabled={shuffleDisabled || busy}
		onclick={onshuffle}
	>
		<Icon name="shuffle" size={18} />
		Shuffle
	</button>
	{@render children?.()}
</div>

<style>
	.collection-actions {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: var(--control-gap);
		min-width: 0;
		max-width: 100%;
	}

	.collection-actions :global(.button) {
		flex: 0 0 auto;
		max-width: 100%;
	}
</style>
