<script lang="ts">
	import type { PlaylistDetail } from '#lib/api/types.ts';
	import { formatCount, formatTotalDuration } from '#lib/format.ts';
	import Icon from './Icon.svelte';
	import PlaylistMoreMenu from './PlaylistMoreMenu.svelte';
	import PlaylistMosaic from './PlaylistMosaic.svelte';

	interface Props {
		playlist: PlaylistDetail;
		onplay: () => void;
		onshuffle: () => void;
		onqueue: () => void;
		canManage?: boolean;
		busy?: boolean;
	}

	let {
		playlist,
		onplay,
		onshuffle,
		onqueue,
		canManage = playlist.canEdit || playlist.canDelete,
		busy = false
	}: Props = $props();

	let empty = $derived(playlist.tracks.length === 0 && playlist.total === 0);
	// Parts join with a no-break space before the dot, so a wrapped line never
	// starts with a lone "·".
	let meta = $derived.by(() => {
		const parts = [formatCount(playlist.total, 'song')];
		if (playlist.durationMs > 0) parts.push(formatTotalDuration(playlist.durationMs));
		parts.push(playlist.canDelete ? (playlist.isPublic ? 'Public' : 'Private') : 'Shared');
		const hidden = Math.max(0, playlist.trackCount - playlist.total);
		if (hidden > 0) parts.push(`${hidden} hidden`);
		if (playlist.unavailableCount > 0) {
			parts.push(`${playlist.unavailableCount} unavailable`);
		}
		return parts.join(' · ');
	});
</script>

<a class="back-link" href="/library/playlists">
	<Icon name="chevron-left" size={16} />
	Playlists
</a>

<header class="playlist-head">
	<div class="art">
		<PlaylistMosaic id={playlist.id} artUrls={playlist.artUrls} eager />
	</div>
	<div class="copy">
		<h1>{playlist.name}</h1>
		<p class="meta">{meta}</p>
	</div>
	<div class="actions" role="group" aria-label="Playlist actions" aria-busy={busy}>
		<button
			class="button button--primary"
			type="button"
			disabled={empty || busy}
			onclick={onplay}
		>
			<Icon name="play" size={18} filled /> Play
		</button>
		<button
			class="button button--secondary"
			type="button"
			disabled={empty || playlist.total < 2 || busy}
			onclick={onshuffle}
		>
			<Icon name="shuffle" size={18} /> Shuffle
		</button>
		<button
			class="button button--secondary circle"
			type="button"
			disabled={empty || busy}
			aria-label="Add to queue"
			title="Add to queue"
			onclick={onqueue}
		>
			<Icon name="queue" size={18} />
		</button>
		{#if canManage}
			<PlaylistMoreMenu
				{playlist}
				label={`More options for ${playlist.name}`}
				class="more circle"
			/>
		{/if}
	</div>
</header>

<style>
	.back-link {
		margin-bottom: var(--space-2);
	}

	.playlist-head {
		display: grid;
		grid-template-columns: minmax(0, 1fr);
		gap: var(--space-4);
		margin-bottom: var(--section-gap);
	}

	.art {
		width: min(60vw, 200px);
		border-radius: var(--radius-md);
		overflow: hidden;
		background: var(--surface);
		box-shadow: var(--shadow-1);
	}

	.copy {
		display: grid;
		gap: var(--space-2);
		min-width: 0;
	}

	/* The title wraps to as many lines as it needs: there is no clamp, so a long
	   name can always be read in full on touch. */
	h1 {
		font-size: var(--text-h1);
		font-weight: 720;
		letter-spacing: -0.03em;
		line-height: 1.1;
		overflow-wrap: break-word;
		text-wrap: balance;
	}

	.meta {
		color: var(--muted);
		font-size: var(--text-meta);
		line-height: 1.5;
	}

	.actions {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: var(--control-gap);
	}

	/* One style family for the four actions: Play primary, the rest secondary,
	   Add to queue and More as matching 44 px circles. */
	.actions :global(.circle) {
		flex: none;
		width: var(--control);
		min-width: var(--control);
		height: var(--control);
		min-height: var(--control);
		padding: 0;
		border: 1px solid var(--line);
		border-radius: 50%;
		background: var(--surface);
		color: var(--ink);
	}

	@media (hover: hover) and (pointer: fine) {
		.actions :global(.circle:hover:not(:disabled)) {
			border-color: var(--line-strong);
			background: var(--surface-hover);
			color: var(--ink);
		}
	}

	.actions :global(.circle:active:not(:disabled)) {
		background: var(--surface-hover);
	}

	.actions :global(.circle:disabled) {
		color: var(--faint);
	}

	/* The narrowest phones: Play and Shuffle share the first row evenly, the
	   two circles take the second, so the wrap is always 2 + 2. */
	@media (width < 360px) {
		.actions > :global(.button:not(.circle)) {
			flex: 1 1 calc(50% - var(--space-1));
		}
	}

	@media (width >= 600px) {
		.playlist-head {
			grid-template-columns: 232px minmax(0, 1fr);
			grid-template-areas:
				'art copy'
				'art actions';
			grid-template-rows: 1fr auto;
			align-items: end;
			gap: var(--space-3) var(--space-5);
		}

		.art {
			grid-area: art;
			width: 232px;
		}

		.copy {
			grid-area: copy;
			align-self: end;
		}

		.actions {
			grid-area: actions;
			margin-top: var(--space-1);
		}
	}
</style>
