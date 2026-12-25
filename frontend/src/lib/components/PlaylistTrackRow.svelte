<script lang="ts">
	import type { PlaylistEntry } from '#lib/api/types.ts';
	import { formatDuration } from '#lib/format.ts';
	import Artwork from './Artwork.svelte';
	import HeartButton from './HeartButton.svelte';
	import TrackActions, { type PlaylistTrackMenu } from './TrackActions.svelte';
	import { player } from '#lib/state/player.svelte.ts';

	interface Props {
		entry: PlaylistEntry;
		index: number;
		current: boolean;
		playing: boolean;
		canEdit: boolean;
		total: number;
		reorderBlocked: boolean;
		reorderNoteId: string;
		onplay: () => void;
		onadd: () => void;
		onmoveup: () => void;
		onmovedown: () => void;
		onmovetop: () => void;
		onmoveposition: () => void;
		onremove: () => void;
	}

	let {
		entry,
		index,
		current,
		playing,
		canEdit,
		total,
		reorderBlocked,
		reorderNoteId,
		onplay,
		onadd,
		onmoveup,
		onmovedown,
		onmovetop,
		onmoveposition,
		onremove
	}: Props = $props();

	let menu = $derived<PlaylistTrackMenu>({
		canEdit,
		position: entry.position,
		total,
		reorderBlocked,
		reorderNoteId,
		onMoveUp: onmoveup,
		onMoveDown: onmovedown,
		onMoveTop: onmovetop,
		onMovePosition: onmoveposition,
		onRemove: onremove
	});
</script>

<li class="playlist-row" class:current data-position={entry.position}>
	<span class="index" aria-hidden="true">
		{#if current}
			<span class="bars" class:paused={!playing}>
				<span></span><span></span><span></span>
			</span>
		{:else}
			{index + 1}
		{/if}
	</span>
	<button
		class="row-hit"
		type="button"
		aria-label={current && playing ? `Pause ${entry.title}` : `Play ${entry.title}`}
		disabled={player.lockedByParty}
		title={player.lockedByParty ? 'Only the host controls playback.' : undefined}
		onclick={() => {
			if (!player.lockedByParty) onplay();
		}}
	></button>
	<span class="art">
		<Artwork
			id={entry.album?.id ?? entry.id}
			src={entry.album ? `/api/v1/art/${entry.album.id}?w=320` : null}
		/>
	</span>
	<span class="copy">
		<span class="title" title={entry.title}>{entry.title}{#if current}<span class="sr-only">{playing ? 'Now playing' : 'Paused'}</span>{/if}</span>
		<span class="meta">
			{#if entry.artist}
				<a class="artist-link" href={`/artist/${entry.artist.id}`}>
					<span class="link-label">{entry.artist.name}</span>
				</a>
			{:else}
				<span>Unknown artist</span>
			{/if}
			{#if entry.album}
				<span class="dot" aria-hidden="true">·</span>
				<span class="album">{entry.album.title}</span>
			{/if}
		</span>
	</span>
	<HeartButton item={entry} />
	<TrackActions
		track={entry}
		active={current && playing}
		play={onplay}
		playNext={onadd}
		add={onadd}
		similar={() => {}}
		variant="playlist"
		playlist={menu}
	/>
	<span class="duration">{formatDuration(entry.durationMs)}</span>
</li>

<style>
	/* Same action set and metrics as the Songs rows: index, art, title and
	   credits, Like, More, duration, on 64 px rows with 8/12 px padding. At
	   phone widths the index and duration go, and at 360 px and below Like moves
	   into the More menu, so the title keeps room to read. */
	.playlist-row {
		position: relative;
		display: grid;
		grid-template-columns: 40px minmax(0, 1fr) var(--control) var(--control);
		align-items: center;
		column-gap: var(--space-3);
		min-height: var(--row);
		padding: var(--row-pad-y) var(--row-pad-x);
		border-radius: var(--radius-sm);
	}

	.playlist-row.current {
		background: color-mix(in oklab, var(--accent) 10%, transparent);
	}

	@media (hover: hover) and (pointer: fine) {
		.playlist-row:hover {
			background: var(--surface);
		}

		.playlist-row.current:hover {
			background: color-mix(in oklab, var(--accent) 14%, transparent);
		}
	}

	.index {
		display: none;
		position: relative;
		z-index: 1;
		place-items: center;
		width: var(--space-6);
		color: var(--faint);
		font-size: var(--text-meta);
		font-variant-numeric: tabular-nums;
		text-align: center;
		pointer-events: none;
	}

	.bars {
		display: flex;
		align-items: end;
		gap: 2px;
		height: 14px;
		color: var(--accent);
	}

	.bars span {
		width: 3px;
		border-radius: 1px;
		background: currentColor;
	}

	.bars span:nth-child(1) {
		height: 8px;
	}

	.bars span:nth-child(2) {
		height: 14px;
	}

	.bars span:nth-child(3) {
		height: 10px;
	}

	@media (prefers-reduced-motion: no-preference) {
		.bars span:nth-child(1) {
			animation: bar-1 1.1s ease-in-out infinite;
		}

		.bars span:nth-child(2) {
			animation: bar-2 1.1s ease-in-out infinite;
		}

		.bars span:nth-child(3) {
			animation: bar-3 1.1s ease-in-out infinite;
		}
	}

	.bars.paused span {
		animation: none;
	}

	@keyframes bar-1 {
		0%,
		100% {
			height: 5px;
		}
		50% {
			height: 13px;
		}
	}

	@keyframes bar-2 {
		0%,
		100% {
			height: 14px;
		}
		50% {
			height: 7px;
		}
	}

	@keyframes bar-3 {
		0%,
		100% {
			height: 8px;
		}
		50% {
			height: 14px;
		}
	}

	.row-hit {
		position: absolute;
		inset: 0;
		z-index: 0;
		width: 100%;
		border-radius: var(--radius-sm);
	}

	.row-hit:focus-visible {
		outline: 2px solid var(--accent);
		outline-offset: -2px;
	}

	.art {
		position: relative;
		z-index: 1;
		width: 100%;
		border-radius: var(--radius-sm);
		overflow: hidden;
		pointer-events: none;
	}

	.copy {
		position: relative;
		z-index: 1;
		display: grid;
		gap: var(--space-1);
		min-width: 0;
		pointer-events: none;
	}

	.title {
		overflow: hidden;
		font-size: var(--text-body);
		font-weight: 620;
		line-height: 1.25;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.current .title {
		color: var(--accent);
	}

	.meta {
		display: flex;
		gap: var(--space-2);
		min-width: 0;
		color: var(--muted);
		font-size: var(--text-meta);
		line-height: 1.3;
		white-space: nowrap;
	}

	/* Small text with a 44 px effective hit area, like the Songs rows: the
	   pseudo-element grows above and below the line without moving it. */
	.artist-link {
		position: relative;
		z-index: 2;
		display: block;
		flex: 0 1 auto;
		min-width: 0;
		text-decoration: none;
		pointer-events: auto;
	}

	.artist-link::after {
		content: '';
		position: absolute;
		inset: -10px -4px -18px;
	}

	.link-label {
		display: block;
		overflow: hidden;
		text-overflow: ellipsis;
	}

	@media (hover: hover) and (pointer: fine) {
		.artist-link:hover .link-label {
			text-decoration: underline;
		}
	}

	.dot {
		color: var(--faint);
	}

	.dot,
	.album {
		display: none;
	}

	.album {
		min-width: 0;
		overflow: hidden;
		text-overflow: ellipsis;
	}

	.duration {
		display: none;
		position: relative;
		z-index: 1;
		color: var(--faint);
		font-size: var(--text-meta);
		font-variant-numeric: tabular-nums;
		pointer-events: none;
	}

	.playlist-row :global(.heart) {
		position: relative;
		z-index: 2;
		grid-area: auto;
	}

	.playlist-row :global(.track-menu) {
		position: relative;
		z-index: 2;
		grid-area: auto;
		align-self: center;
	}

	/* The same narrow-list steps as the Songs rows (the playlist list is a
	   `track-list` container; thresholds are in rem so large text follows):
	   32 px art with a two-line title, then Like moves into the More menu, then
	   the art goes, so the title keeps its width. The tighter phone padding and
	   gap match TrackRow so Songs and Playlist title columns line up. */
	@media (width < 600px) {
		.playlist-row {
			--row-pad-x: var(--space-2);
			column-gap: var(--row-gap);
		}

		@container track-list (width < 22rem) {
			.playlist-row {
				grid-template-columns: 32px minmax(0, 1fr) var(--control) var(--control);
			}

			.title {
				display: -webkit-box;
				-webkit-box-orient: vertical;
				-webkit-line-clamp: 2;
				line-clamp: 2;
				overflow-wrap: anywhere;
				white-space: normal;
			}
		}

		@container track-list (width < calc(11rem + 120px)) {
			.playlist-row {
				grid-template-columns: 32px minmax(0, 1fr) var(--control);
			}

			.playlist-row :global(.heart) {
				display: none;
			}
		}

		@container track-list (width < 14rem) {
			.playlist-row {
				grid-template-columns: minmax(0, 1fr) var(--control);
			}

			.playlist-row :global(.heart),
			.art {
				display: none;
			}
		}
	}

	@media (width >= 600px) {
		.playlist-row {
			grid-template-columns: var(--space-6) 40px minmax(0, 1fr) var(--control) var(--control) auto;
		}

		.index {
			display: grid;
		}

		.duration {
			display: block;
		}
	}

	/* Same 1024 px album cut as the Songs rows. */
	@media (min-width: 1024px) {
		.dot,
		.album {
			display: inline;
		}
	}

	/* Wide lists: the album becomes its own column, like the Songs rows. */
	@container track-list (min-width: 56rem) {
		.copy {
			grid-template-columns: minmax(0, 3fr) minmax(0, 2fr);
			column-gap: var(--space-5);
		}

		.title {
			grid-column: 1;
		}

		.meta {
			display: contents;
		}

		.artist-link,
		.copy > .meta > span:not(.dot):not(.album) {
			grid-column: 1;
			justify-self: start;
			max-width: 100%;
		}

		.dot {
			display: none;
		}

		.album {
			grid-column: 2;
			grid-row: 1 / span 2;
			align-self: center;
			white-space: nowrap;
		}
	}
</style>
