<script lang="ts">
	import Icon from './Icon.svelte';
	import type { AlbumSummary, Track } from '#lib/api/types.ts';
	import { favorites } from '#lib/state/favorites.svelte.ts';
	import { session } from '#lib/state/session.svelte.ts';

	interface Props {
		item: Track | AlbumSummary;
		label?: string;
	}

	let { item, label = 'Like' }: Props = $props();
	let isTrack = $derived('trackNumber' in item);
	let active = $derived(
		isTrack
			? favorites.effectiveTrack(item as Track)
			: favorites.effectiveAlbum(item as AlbumSummary)
	);
	let pending = $derived(favorites.isPending(item.id));
	let failure = $derived(favorites.failureFor(item.id));
	let queued = $derived(favorites.isQueued(item.id));
	let accessible = $derived(active ? 'Remove from Liked Songs' : 'Add to Liked Songs');

	async function toggle(): Promise<void> {
		if (isTrack) await favorites.setTrack(item as Track);
		else await favorites.setAlbum(item as AlbumSummary);
	}
</script>

<button
	class="heart"
	class:active
	class:pending
	class:failed={failure !== null}
	type="button"
	aria-label={failure ? `${accessible}. ${failure}` : accessible}
	aria-pressed={active}
	title={failure ?? (queued ? 'Saved on this device. Syncs when you’re online.' : accessible)}
	disabled={pending || !session.signedIn}
	onclick={toggle}
>
	<Icon name="heart" size={18} filled={active} />
</button>

<style>
	.heart {
		display: inline-grid;
		place-items: center;
		width: 44px;
		height: 44px;
		border-radius: 50%;
		color: var(--muted);
		flex: none;
	}

	@media (hover: hover) and (pointer: fine) {
		.heart:hover:not(:disabled) {
			background: var(--surface);
			color: var(--ink);
		}
	}

	.heart:active:not(:disabled) {
		background: var(--surface);
	}

	.heart.active {
		color: var(--accent);
	}

	.heart.failed {
		color: var(--danger);
	}

	.heart:disabled {
		opacity: 0.55;
	}

	.heart.active:disabled {
		opacity: 0.8;
	}

	/* A like being written is not a dimmed state: the optimistic heart is
	   already showing, and fading it for the round trip reads as a flicker
	   on every copy of this track. The button stays disabled so a second
	   tap cannot double-write. */
	.heart.pending:disabled {
		opacity: 1;
	}
</style>
