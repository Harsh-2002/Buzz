<script lang="ts">
	import Artwork from './Artwork.svelte';
	import Icon from './Icon.svelte';
	import type { ArtistSummary } from '#lib/api/types.ts';
	import { formatCount } from '#lib/format.ts';
	import { playArtistById } from '#lib/state/quick-play-collections.ts';
	import { player } from '#lib/state/player.svelte.ts';

	interface Props {
		artist: ArtistSummary;
	}

	let { artist }: Props = $props();
	let busy = $state(false);

	/** Play without opening the artist: the badge on the cover. */
	async function play(): Promise<void> {
		if (busy) return;
		busy = true;
		try {
			await playArtistById(artist.id);
		} finally {
			busy = false;
		}
	}
</script>

<div class="artist-card-wrap">
	<a class="artist-card" href={`/artist/${artist.id}`}>
		<span class="art">
			<Artwork id={artist.id} src={artist.artUrl} />
		</span>
		<span class="title">{artist.name}</span>
		<span class="subtitle">{formatCount(artist.albumCount, 'album')}</span>
	</a>
	<!-- A frame the size of the cover; only the badge inside it takes taps. -->
	<span class="cover-frame">
		<button
			class="quick-play"
			type="button"
			aria-label={`Play ${artist.name}`}
			aria-busy={busy}
			disabled={player.lockedByParty}
			onclick={() => void play()}
		>
			<span class="badge" aria-hidden="true"><Icon name="play" size={16} filled /></span>
		</button>
	</span>
</div>

<style>
	.artist-card-wrap {
		position: relative;
		min-width: 0;
	}

	.cover-frame {
		position: absolute;
		inset: 0 0 auto;
		aspect-ratio: 1;
		pointer-events: none;
	}

	/* A 44 px target around the 32 px badge, tucked into the cover's corner. */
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

	.badge {
		display: grid;
		place-items: center;
		width: 32px;
		height: 32px;
		border-radius: 50%;
		background: var(--accent);
		color: var(--accent-ink);
		box-shadow: var(--shadow-1);
	}

	.quick-play:active .badge {
		scale: 0.94;
	}

	.artist-card {
		display: grid;
		gap: var(--space-1);
		min-width: 0;
		color: inherit;
		text-align: left;
		text-decoration: none;
	}

	.art {
		display: block;
		margin-bottom: var(--space-1);
		border-radius: 50%;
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

	@media (hover: hover) and (pointer: fine) {
		.artist-card:hover .title {
			text-decoration: underline;
		}
	}

	@media (prefers-reduced-motion: no-preference) {
		.art {
			transition: scale var(--motion-feedback) var(--ease-out);
		}

		.artist-card:active .art {
			scale: 0.985;
		}
	}

	@media (prefers-reduced-motion: no-preference) and (hover: hover) and (pointer: fine) {
		.artist-card:hover .art {
			scale: 1.015;
		}
	}
</style>
