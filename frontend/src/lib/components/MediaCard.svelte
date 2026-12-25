<script lang="ts">
	import Artwork from './Artwork.svelte';
	import Icon from './Icon.svelte';
	import type { HomeItem } from '#lib/api/types.ts';
	import { playAlbumById } from '#lib/state/quick-play.ts';
	import { playArtistById, playGenreById } from '#lib/state/quick-play-collections.ts';
	import { player } from '#lib/state/player.svelte.ts';

	interface Props {
		item: HomeItem;
		onplay?: (item: HomeItem) => void;
		busy?: boolean;
		feedback?: string | null;
	}

	let { item, onplay, busy = false, feedback = null }: Props = $props();

	function href(): string | null {
		if (item.type === 'album') return `/album/${item.id}`;
		if (item.type === 'artist') return `/artist/${item.id}`;
		if (item.type === 'genre') return `/genre/${item.id}`;
		return null;
	}

	function play(): void {
		if (item.type !== 'track') return;
		onplay?.(item);
	}

	let albumBusy = $state(false);

	/** An album plays from its cover without opening it. */
	async function playAlbum(): Promise<void> {
		if (albumBusy) return;
		albumBusy = true;
		try {
			await playAlbumById(item.id);
		} finally {
			albumBusy = false;
		}
	}

	let collectionBusy = $state(false);

	/** An artist or genre plays from its cover without opening it. */
	async function playCollection(): Promise<void> {
		if (collectionBusy) return;
		collectionBusy = true;
		try {
			if (item.type === 'artist') await playArtistById(item.id);
			else if (item.type === 'genre') await playGenreById(item.id);
		} finally {
			collectionBusy = false;
		}
	}
</script>

{#if href() && item.type === 'album'}
	<div class="card-wrap">
		<a class="media-card" href={href()}>
			<span class="art"><Artwork id={item.id} src={item.artUrl} /></span>
			<span class="title">{item.title}</span>
			<span class="subtitle">{item.subtitle}</span>
		</a>
		<span class="cover-frame">
			<button
				class="quick-play"
				type="button"
				aria-label={`Play ${item.title}`}
				aria-busy={albumBusy}
				onclick={() => void playAlbum()}
			>
				<span class="badge" aria-hidden="true"><Icon name="play" size={16} filled /></span>
			</button>
		</span>
	</div>
{:else if href()}
	<div class="card-wrap">
		<a class="media-card" href={href()}>
			<span class="art"><Artwork id={item.id} src={item.artUrl} /></span>
			<span class="title">{item.title}</span>
			<span class="subtitle">{item.subtitle}</span>
		</a>
		<!-- A frame the size of the cover; only the badge inside it takes taps. -->
		<span class="cover-frame">
			<button
				class="quick-play"
				type="button"
				aria-label={`Play ${item.title}`}
				aria-busy={collectionBusy}
				disabled={player.lockedByParty}
				onclick={() => void playCollection()}
			>
				<span class="badge" aria-hidden="true"><Icon name="play" size={16} filled /></span>
			</button>
		</span>
	</div>
{:else}
	<button
		class="media-card"
		type="button"
		onclick={play}
		aria-label={`Play ${item.title}`}
		aria-busy={busy}
		disabled={busy}
	>
		<span class="art">
			<Artwork id={item.id} src={item.artUrl} />
			<span class="play-badge" aria-hidden="true">
				{#if busy}…{:else}<Icon name="play" size={16} filled />{/if}
			</span>
		</span>
		<span class="title">{item.title}</span>
		<span class="subtitle" title={feedback ?? undefined}>{feedback ?? item.subtitle}</span>
	</button>
{/if}

<style>
	.card-wrap {
		position: relative;
		min-width: 0;
	}

	.cover-frame {
		position: absolute;
		inset: 0 0 auto;
		aspect-ratio: 1;
		pointer-events: none;
	}

	.quick-play {
		position: absolute;
		right: 0;
		bottom: 0;
		display: grid;
		place-items: center;
		width: var(--control);
		height: var(--control);
		pointer-events: auto;
	}

	.quick-play .badge {
		display: grid;
		place-items: center;
		width: 32px;
		height: 32px;
		border-radius: 50%;
		background: var(--accent);
		color: var(--accent-ink);
		box-shadow: var(--shadow-1);
	}

	.media-card {
		display: grid;
		gap: var(--space-1);
		min-width: 0;
		color: inherit;
		text-align: left;
		text-decoration: none;
	}

	.art {
		position: relative;
		display: block;
		margin-bottom: var(--space-1);
		border-radius: var(--radius);
		overflow: hidden;
		background: var(--surface);
	}

	.title {
		display: -webkit-box;
		-webkit-line-clamp: 2;
		line-clamp: 2;
		-webkit-box-orient: vertical;
		overflow: hidden;
		min-height: 2.5em;
		font-size: var(--text-body);
		font-weight: 640;
		line-height: 1.25;
		overflow-wrap: anywhere;
	}

	.subtitle {
		overflow: hidden;
		min-height: 1.35em;
		color: var(--muted);
		font-size: var(--text-meta);
		line-height: 1.35;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.play-badge {
		position: absolute;
		right: var(--space-2);
		bottom: var(--space-2);
		display: grid;
		place-items: center;
		width: 32px;
		height: 32px;
		border-radius: 50%;
		background: var(--accent);
		color: var(--accent-ink);
		box-shadow: var(--shadow-1);
	}

	@media (hover: hover) and (pointer: fine) {
		.media-card:hover .title {
			text-decoration: underline;
		}
	}

	@media (prefers-reduced-motion: no-preference) {
		.art {
			transition: scale var(--motion-feedback) var(--ease-out);
		}

		a.media-card:active .art {
			scale: 0.985;
		}
	}
</style>
