<script lang="ts">
	import Artwork from './Artwork.svelte';
	import HeartButton from './HeartButton.svelte';
	import Icon from './Icon.svelte';
	import TrackActions from './TrackActions.svelte';
	import type { Track } from '#lib/api/types.ts';
	import { formatDuration } from '#lib/format.ts';
	import { favorites } from '#lib/state/favorites.svelte.ts';
	import { partySession } from '#lib/state/party-session.svelte.ts';
	import { player, trackArtUrl, type TrackSource } from '#lib/state/player.svelte.ts';

	interface Props {
		track: Track;
		index?: number;
		showArtwork?: boolean;
		showAlbum?: boolean;
		showArtist?: boolean;
		source?: TrackSource;
		// Required: omitting it drops the list context (the old fallback
		// played the single track only). A queue-less caller must pass a
		// handler that says so itself.
		onplay: (track: Track) => void;
		onplaynext?: (track: Track) => void;
		onadd?: (track: Track) => void;
		onsimilar?: (track: Track) => void;
	}

	let {
		track,
		index,
		showArtwork = true,
		showAlbum = true,
		showArtist = true,
		source = 'queue',
		onplay,
		onplaynext,
		onadd,
		onsimilar
	}: Props = $props();

	let partyQueue = $derived(partySession.room?.source === 'queue');
	let current = $derived(
		partyQueue ? partySession.currentTrack?.id === track.id : player.current?.id === track.id
	);
	let active = $derived(current && (partyQueue ? partySession.playing : player.playing));
	let likeFailure = $derived(favorites.failureFor(track.id));

	function play(): void {
		if (player.lockedByParty) return;
		if (current) {
			void player.toggle();
			return;
		}
		onplay(track);
	}

	function playNext(): void {
		if (onplaynext) onplaynext(track);
		else void player.playNextTrack(track);
	}

	function add(): void {
		if (onadd) onadd(track);
		else void player.addToQueue(track);
	}

	function similar(): void {
		if (onsimilar) onsimilar(track);
		else {
			void player.playSimilar({
				id: track.id,
				title: track.title,
				subtitle: [track.artist?.name, track.album?.title].filter(Boolean).join(' · ') || 'Song',
				artUrl: trackArtUrl(track.album?.id ?? null, track.id),
				durationMs: track.durationMs,
				artistId: track.artist?.id ?? null,
				albumId: track.album?.id ?? null,
				track,
				source
			});
		}
	}
</script>

<li
	class="track-row"
	class:active
	class:no-art={!showArtwork}
	class:has-art={showArtwork}
	class:has-index={index !== undefined}
	class:no-index={index === undefined}
>
	{#if index !== undefined}
		<span class="index" aria-hidden="true">{index > 0 ? index : ''}</span>
	{/if}
	<button
		class="row-play"
		type="button"
		aria-label={active ? `Pause ${track.title}` : `Play ${track.title}`}
		disabled={player.lockedByParty}
		title={player.lockedByParty ? 'Only the host controls playback.' : undefined}
		onclick={play}
	>
		<Icon name={active ? 'pause' : 'play'} size={16} filled />
	</button>
	{#if showArtwork}
		<span class="thumb" aria-hidden="true">
			<Artwork
				id={track.album?.id ?? track.id}
				src={trackArtUrl(track.album?.id ?? null, track.id)}
			/>
		</span>
	{/if}
	<span class="main">
		<span class="title">
			<span class="title-label">{track.title}</span>
			{#if active}
				<span class="sr-only">Playing</span>
			{/if}
		</span>
		{#if likeFailure || showArtist || (showAlbum && track.album)}
			<span class="meta">
			{#if likeFailure}
				<span class="like-feedback" role="status" title={likeFailure}>{likeFailure}</span>
			{:else}
				{#if showArtist}
					{#if track.artist}
						<a class="artist-link" href={`/artist/${track.artist.id}`}>
							<span class="link-label">{track.artist.name}</span>
						</a>
					{:else}
						Unknown artist
					{/if}
				{/if}
				{#if showAlbum && track.album}
					{#if showArtist}<span class="dot" aria-hidden="true">·</span>{/if}
					<span class="album">{track.album.title}</span>
				{/if}
			{/if}
			</span>
		{/if}
	</span>
	<HeartButton item={track} />
	<TrackActions {track} {active} {play} {playNext} {add} {similar} />
	<span class="duration">{formatDuration(track.durationMs)}</span>
</li>

<style>
	/*
	 * One row for every track list (Songs, Search, Liked, Album). Geometry comes
	 * from the row tokens: 64 px tall, 8/12 px padding, 8 px gaps, 40 px art on
	 * an 8 px radius, 4 px between title and subtitle.
	 *
	 * Below 600 px the separate play glyph and the duration are dropped: the art
	 * and title are the play target, which gives the title room to stay readable.
	 * Inside a very narrow list (320 px, or large text) the art shrinks, the
	 * title may take two lines, Like moves into the More menu, and finally the
	 * art and the track number go, so the title is never squeezed to a few
	 * letters. The thresholds are in rem, so they follow the text size.
	 */
	.track-row {
		--play-from: art-start;
		position: relative;
		display: grid;
		align-items: center;
		column-gap: var(--row-gap);
		min-height: var(--row);
		padding: var(--row-pad-y) var(--row-pad-x);
		border-radius: var(--radius-sm);
	}

	.track-row.has-art {
		grid-template-columns: 40px minmax(0, 1fr) var(--control) var(--control);
		grid-template-areas: 'art main heart menu';
	}

	.track-row.no-art.has-index {
		--play-from: index-start;
		grid-template-columns: 28px minmax(0, 1fr) var(--control) var(--control) 40px;
		grid-template-areas: 'index main heart menu duration';
	}

	.track-row.no-art.no-index {
		--play-from: main-start;
		grid-template-columns: minmax(0, 1fr) var(--control) var(--control) 40px;
		grid-template-areas: 'main heart menu duration';
	}

	@media (hover: hover) and (pointer: fine) {
		.track-row:hover {
			background: var(--surface);
		}
	}

	.track-row.active {
		background: color-mix(in oklab, var(--accent) 10%, transparent);
	}

	.track-row.active .title {
		color: var(--accent);
	}

	.index {
		grid-area: index;
		color: var(--faint);
		font-size: var(--text-caption);
		font-variant-numeric: tabular-nums;
		text-align: center;
	}

	.track-row.has-art .index {
		display: none;
	}

	.row-play {
		grid-row: 1;
		grid-column: var(--play-from) / main-end;
		display: grid;
		align-self: stretch;
		align-items: center;
		justify-items: start;
		min-height: var(--control);
		border-radius: var(--radius-sm);
		color: var(--muted);
	}

	/* The glyph only exists once there is room for its own column. */
	.row-play :global(svg) {
		display: none;
	}

	@media (hover: hover) and (pointer: fine) {
		.row-play:hover {
			color: var(--ink);
		}
	}

	.track-row.active .row-play {
		color: var(--accent);
	}

	.thumb {
		grid-area: art;
		pointer-events: none;
		width: 100%;
		border-radius: var(--radius-sm);
		overflow: hidden;
	}

	.main {
		grid-area: main;
		display: grid;
		gap: var(--space-1);
		min-width: 0;
		pointer-events: none;
	}

	.title {
		display: flex;
		align-items: center;
		gap: var(--space-2);
		min-width: 0;
		overflow: hidden;
		font-size: var(--text-body);
		font-weight: 620;
		line-height: 1.3;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.title-label {
		min-width: 0;
		overflow: hidden;
		text-overflow: ellipsis;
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

	/* The artist link is small text with a 44 px effective hit area: the
	   pseudo-element grows above and below the line without moving it. It
	   grows mostly downward (into the row's own bottom padding) so it takes
	   little of the title above, which is the row's play target. */
	.artist-link {
		pointer-events: auto;
		position: relative;
		z-index: 2;
		display: block;
		flex: 0 1 auto;
		min-width: 0;
		text-decoration: none;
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

	.like-feedback {
		min-width: 0;
		overflow: hidden;
		text-overflow: ellipsis;
		color: var(--danger);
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

	.track-row :global(.heart) {
		grid-area: heart;
		position: relative;
		z-index: 2;
	}

	.duration {
		grid-area: duration;
		display: none;
		width: 40px;
		color: var(--faint);
		font-size: var(--text-caption);
		font-variant-numeric: tabular-nums;
		text-align: right;
	}

	/* Phones: keep the title readable at 320 px and 200% text. Rows without
	   art (album track lists) keep their duration while the list is wide
	   enough for it. */
	@media (width < 600px) {
		.track-row {
			--row-pad-x: var(--space-2);
		}

		.track-row.no-art .duration {
			display: block;
		}

		@container track-list (width < 20rem) {
			.track-row.no-art.has-index {
				grid-template-columns: 28px minmax(0, 1fr) var(--control) var(--control);
				grid-template-areas: 'index main heart menu';
			}

			.track-row.no-art.no-index {
				grid-template-columns: minmax(0, 1fr) var(--control) var(--control);
				grid-template-areas: 'main heart menu';
			}

			.track-row.no-art .duration {
				display: none;
			}
		}

		@container track-list (width < 24rem) {
			.track-row.has-art {
				grid-template-columns: 32px minmax(0, 1fr) var(--control) var(--control);
			}

			.title {
				align-items: flex-start;
			}

			.title-label {
				display: -webkit-box;
				-webkit-box-orient: vertical;
				-webkit-line-clamp: 2;
				line-clamp: 2;
				overflow-wrap: anywhere;
				white-space: normal;
			}
		}

		/* Like moves into the row menu once the title column would drop under
		   8rem (a 320 px phone, or 150% text on any phone): 11rem of padding and
		   gaps plus the 44 px More button, 32 px art and 44 px Like in pixels.
		   The 44 px More target stays; the title keeps the freed width. */
		@container track-list (width < calc(11rem + 120px)) {
			.track-row :global(.heart) {
				display: none;
			}

			.track-row.has-art {
				grid-template-columns: 32px minmax(0, 1fr) var(--control);
				grid-template-areas: 'art main menu';
			}

			.track-row.no-art.has-index {
				grid-template-columns: 28px minmax(0, 1fr) var(--control);
				grid-template-areas: 'index main menu';
			}

			.track-row.no-art.no-index {
				grid-template-columns: minmax(0, 1fr) var(--control);
				grid-template-areas: 'main menu';
			}
		}

		/* Then the art and the track number go, so the title keeps the width
		   (200% text on a phone). The title is still the play target. */
		@container track-list (width < 14rem) {
			.track-row :global(.heart) {
				display: none;
			}

			.track-row.has-art,
			.track-row.no-art.has-index,
			.track-row.no-art.no-index {
				--play-from: main-start;
				grid-template-columns: minmax(0, 1fr) var(--control);
				grid-template-areas: 'main menu';
			}

			.thumb,
			.index {
				display: none;
			}
		}
	}

	@media (min-width: 600px) {
		.track-row.has-art,
		.track-row.no-art.has-index,
		.track-row.no-art.no-index {
			--play-from: play-start;
		}

		.row-play {
			padding-inline-start: var(--space-3);
		}

		.row-play :global(svg) {
			display: block;
		}

		.track-row.has-index.has-art {
			grid-template-columns: 28px var(--control) 40px minmax(0, 1fr) var(--control) var(--control) 40px;
			grid-template-areas: 'index play art main heart menu duration';
		}

		.track-row.has-index.has-art .index {
			display: block;
		}

		.track-row.no-index.has-art {
			grid-template-columns: var(--control) 40px minmax(0, 1fr) var(--control) var(--control) 40px;
			grid-template-areas: 'play art main heart menu duration';
		}

		.track-row.has-index.no-art {
			grid-template-columns: 28px var(--control) minmax(0, 1fr) var(--control) var(--control) 40px;
			grid-template-areas: 'index play main heart menu duration';
		}

		.track-row.no-index.no-art {
			grid-template-columns: var(--control) minmax(0, 1fr) var(--control) var(--control) 40px;
			grid-template-areas: 'play main heart menu duration';
		}

		.duration {
			display: block;
		}
	}

	/* The album joins the credits only where the list is wide enough for it;
	   every row type (Songs, Playlist, Queue) uses the same 1024 px cut. */
	@media (min-width: 1024px) {
		.dot,
		.album {
			display: inline;
		}
	}

	/* Wide lists: the album leaves the credits line and becomes its own column
	   inside the row's flexible track, so a row reads Title and artist | Album |
	   Like, More, time instead of leaving a gap in the middle. Every row has the
	   same track width, so the columns line up down the list. */
	@container track-list (min-width: 56rem) {
		.main {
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
		.like-feedback {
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
