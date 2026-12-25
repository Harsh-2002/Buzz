<script lang="ts">
	import type { PlaylistSummary } from '#lib/api/types.ts';
	import { playPlaylistById } from '#lib/state/quick-play.ts';
	import { player } from '#lib/state/player.svelte.ts';
	import Icon from './Icon.svelte';
	import PlaylistMosaic from './PlaylistMosaic.svelte';

	interface Props {
		playlist: PlaylistSummary;
	}

	let { playlist }: Props = $props();
	let busy = $state(false);

	/** Play without opening the playlist: the badge on the cover. */
	async function play(): Promise<void> {
		if (busy || player.lockedByParty) return;
		busy = true;
		try {
			await playPlaylistById(playlist.id, playlist.name);
		} finally {
			busy = false;
		}
	}

	// One vocabulary everywhere: `N songs`, or `Shared · N songs` for a playlist
	// someone else owns. Visibility is shown on the playlist itself.
	let subtitle = $derived.by(() => {
		const count = `${playlist.trackCount} ${playlist.trackCount === 1 ? 'song' : 'songs'}`;
		return playlist.owner === 'shared' ? `Shared · ${count}` : count;
	});
</script>

<div class="playlist-card-wrap">
	<a class="playlist-card" href={`/playlist/${playlist.id}`}>
		<span class="art">
			<PlaylistMosaic id={playlist.id} artUrls={playlist.artUrls} />
		</span>
		<span class="title" title={playlist.name}>{playlist.name}</span>
		<span class="subtitle">{subtitle}</span>
	</a>
	{#if playlist.trackCount > 0}
		<!-- A frame the size of the cover; only the badge inside it takes taps. -->
		<span class="cover-frame">
			<button
				class="quick-play"
				type="button"
				aria-label={`Play ${playlist.name}`}
				aria-busy={busy}
				disabled={player.lockedByParty}
				onclick={() => void play()}
			>
				<span class="badge" aria-hidden="true"><Icon name="play" size={16} filled /></span>
			</button>
		</span>
	{/if}
</div>

<style>
	.playlist-card-wrap {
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

	.playlist-card {
		display: grid;
		gap: var(--space-2);
		min-width: 0;
		text-decoration: none;
	}

	.art {
		display: block;
		border-radius: var(--radius-md);
		background: var(--surface);
		overflow: hidden;
	}

	/* Two title lines and one subtitle line are always reserved, like every
	   other card, so a short name never changes the row height. */
	.title {
		display: -webkit-box;
		-webkit-line-clamp: 2;
		line-clamp: 2;
		-webkit-box-orient: vertical;
		overflow: hidden;
		min-height: 2.5em;
		font-size: var(--text-body);
		font-weight: 650;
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
		.playlist-card:hover .title {
			text-decoration: underline;
		}
	}

	@media (prefers-reduced-motion: no-preference) {
		.art {
			transition: scale var(--motion-feedback) var(--ease-out);
		}

		.playlist-card:active .art {
			scale: 0.985;
		}
	}

	@media (prefers-reduced-motion: no-preference) and (hover: hover) and (pointer: fine) {
		.playlist-card:hover .art {
			scale: 1.015;
		}
	}
</style>
