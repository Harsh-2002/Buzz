<script lang="ts">
	import { invalidateAll } from '$app/navigation';
	import { onDestroy, tick } from 'svelte';
	import AlbumCard from '#lib/components/AlbumCard.svelte';
	import Artwork from '#lib/components/Artwork.svelte';
	import CollectionActions from '#lib/components/CollectionActions.svelte';
	import ErrorState from '#lib/components/ErrorState.svelte';
	import HeartButton from '#lib/components/HeartButton.svelte';
	import Icon from '#lib/components/Icon.svelte';
	import Shelf from '#lib/components/Shelf.svelte';
	import SignInPanel from '#lib/components/SignInPanel.svelte';
	import StatePanel from '#lib/components/StatePanel.svelte';
	import TrackList from '#lib/components/TrackList.svelte';
	import TrackRow from '#lib/components/TrackRow.svelte';
	import type { Track } from '#lib/api/types.ts';
	import { downloads } from '#lib/downloads/manager.svelte.ts';
	import { favorites } from '#lib/state/favorites.svelte.ts';
	import { formatCount, formatTotalDuration } from '#lib/format.ts';
	import { network } from '#lib/state/network.svelte.ts';
	import { player } from '#lib/state/player.svelte.ts';
	import { session } from '#lib/state/session.svelte.ts';
	import type { PageProps } from './$types';

	let { data }: PageProps = $props();

	let album = $derived(data.album);
	let detail = $derived(album.state === 'ok' ? album.value : null);
	let hasTrackNumbers = $derived(detail?.tracks.some((track) => track.trackNumber > 0) ?? false);
	let errorMessage = $derived(album.state === 'error' ? album.message : "Can't reach your server.");
	let notFound = $derived(album.state === 'error' && album.code === 'not_found');
	let discs = $derived.by(() => {
		if (!detail) return [] as Array<{ disc: number; tracks: Track[] }>;
		const groups = new Map<number, Track[]>();
		for (const track of detail.tracks) {
			const list = groups.get(track.discNumber) ?? [];
			list.push(track);
			groups.set(track.discNumber, list);
		}
		return [...groups.entries()]
			.sort(([a], [b]) => a - b)
			.map(([disc, tracks]) => ({ disc, tracks }));
	});
	let albumDownload = $derived(detail ? downloads.album(detail.id) : null);
	let albumJob = $derived(detail ? downloads.albumJob(detail.id) : null);
	let favoriteFailure = $derived(detail ? favorites.failureFor(detail.id) : null);
	let connectionDown = $derived(network.degraded || session.offline);
	let hasTracks = $derived(Boolean(detail && detail.tracks.length > 0));
	let downloadedTrackIds = $derived(
		new Set(albumDownload?.tracks.map((track) => track.trackId) ?? [])
	);
	let hasPlayableDownload = $derived(downloadedTrackIds.size > 0);
	let canPlay = $derived(hasTracks && (!connectionDown || hasPlayableDownload));
	let canDownload = $derived(hasTracks && !connectionDown && downloads.canEnqueue);
	let albumMeta = $derived.by(() => {
		if (!detail) return '';
		return [
			detail.year ? String(detail.year) : null,
			detail.discCount > 1 ? formatCount(detail.discCount, 'disc') : null,
			formatCount(detail.trackCount, 'song'),
			detail.durationMs > 0 ? formatTotalDuration(detail.durationMs) : null
		]
			.filter((part): part is string => Boolean(part))
			.join(' · ');
	});
	let fallbackText = $derived(detail ? initialsFor(detail.title) : '');
	let primaryButton = $state<HTMLButtonElement | undefined>();
	let secondaryButton = $state<HTMLButtonElement>();
	let backLink = $state<HTMLAnchorElement>();
	let albumNotice = $state<string | null>(null);
	let noticeTimer: ReturnType<typeof setTimeout> | null = null;
	let lastAlbumId: string | null = null;

	$effect(() => {
		const id = detail?.id ?? null;
		if (id === lastAlbumId) return;
		lastAlbumId = id;
		albumNotice = null;
		if (noticeTimer) {
			clearTimeout(noticeTimer);
			noticeTimer = null;
		}
	});

	onDestroy(() => {
		if (noticeTimer) clearTimeout(noticeTimer);
	});

	function showAlbumNotice(message: string): void {
		albumNotice = message;
		if (noticeTimer) clearTimeout(noticeTimer);
		noticeTimer = setTimeout(() => {
			albumNotice = null;
			noticeTimer = null;
		}, 4000);
	}

	let downloadProgress = $derived.by(() => {
		if (!albumJob || albumJob.totalBytes <= 0) return 0;
		return Math.min(100, Math.round((albumJob.completedBytes / albumJob.totalBytes) * 100));
	});
	let downloadStatus = $derived.by(() => {
		if (!albumJob) return null;
		if (albumJob.state === 'failed') {
			return albumJob.error
				? `Download failed · ${albumJob.error}`
				: 'Download failed. Retry from Downloads.';
		}
		if (albumJob.state === 'paused') {
			return albumJob.waiting ? 'Waiting for a connection.' : 'Download paused.';
		}
		if (albumJob.state === 'queued') return 'Queued for download.';
		if (albumJob.state === 'preparing') return 'Preparing download…';
		return `Downloading ${downloadProgress}%${
			albumJob.currentTrackTitle ? ` · ${albumJob.currentTrackTitle}` : ''
		}`;
	});
	let baseStatus = $derived.by(() => {
		if (albumDownload) {
			return albumDownload.state === 'partial'
				? `Partial · ${albumDownload.tracks.length} of ${
						albumDownload.tracks.length + albumDownload.missing.length
					} songs`
				: `Downloaded · ${albumDownload.tracks.length} songs`;
		}
		if (downloadStatus) return downloadStatus;
		if (!hasTracks) return 'No songs in this album.';
		if (!downloads.supported) return "Downloads aren't supported in this browser.";
		if (connectionDown) return 'Not downloaded. Connect to play or download.';
		// Idle: the Download album button already says it; keep the row reserved.
		return '';
	});
	let statusMessage = $derived.by(() => {
		if (albumJob?.state === 'failed' || (albumJob?.state === 'paused' && albumJob.waiting)) {
			return baseStatus;
		}
		if (albumNotice) return albumNotice;
		if (albumJob) return baseStatus;
		if (favoriteFailure) return favoriteFailure;
		return baseStatus;
	});
	// Transfer progress stays one line, so a progress update never moves the page.
	let statusIsProgress = $derived(
		albumJob !== null &&
			(albumJob.state === 'queued' ||
				albumJob.state === 'preparing' ||
				albumJob.state === 'downloading') &&
			statusMessage === downloadStatus
	);
	let statusIsError = $derived(
		albumJob?.state === 'failed' ||
			(favoriteFailure !== null && !albumJob && !albumNotice)
	);

	function showsTrackArtist(track: Track): boolean {
		return Boolean(track.artist && track.artist.id !== detail?.artist?.id);
	}

	function initialsFor(title: string): string {
		const words = title.trim().split(/\s+/).filter(Boolean);
		const lettersByWord = words
			.map((word) =>
				Array.from(word).filter((character) => /[\p{L}\p{N}]/u.test(character))
			)
			.filter((letters) => letters.length > 0);
		if (lettersByWord.length === 0) return '';
		if (lettersByWord.length === 1) {
			return lettersByWord[0].slice(0, 2).join('').toLocaleUpperCase();
		}
		return `${lettersByWord[0][0]}${lettersByWord[1][0]}`.toLocaleUpperCase();
	}

	function playAlbum(): void {
		if (!detail || !hasTracks) return;
		if (connectionDown) {
			if (hasPlayableDownload) void player.playDownloadedAlbum(detail.id);
			return;
		}
		void player.playFromTracks(detail.tracks, 0, 'album');
	}

	function shuffleAlbum(): void {
		if (!detail || !hasTracks) return;
		if (connectionDown) {
			if (hasPlayableDownload) {
				player.setShuffle(true);
				void player.playDownloadedAlbum(detail.id);
			}
			return;
		}
		// The player shuffles the upcoming slice and remembers the album order,
		// so turning shuffle off restores it; the flag travels through a Radio
		// or Party handoff with the play action.
		void player.playFromTracks(detail.tracks, 0, 'album', 0, undefined, true);
	}

	function playDownloaded(): void {
		if (detail && hasPlayableDownload) void player.playDownloadedAlbum(detail.id);
	}

	function playTrack(track: Track): void {
		if (!detail) return;
		if (connectionDown) {
			if (downloadedTrackIds.has(track.id)) {
				void player.playDownloadedAlbum(detail.id, track.id);
			} else if (albumDownload) {
				showAlbumNotice("This song isn't downloaded.");
			} else {
				showAlbumNotice('Connect to play or download this album.');
			}
			return;
		}
		const index = detail.tracks.findIndex((entry) => entry.id === track.id);
		void player.playFromTracks(detail.tracks, index >= 0 ? index : 0, 'album');
	}

	async function downloadAlbum(): Promise<void> {
		if (!detail || !canDownload) {
			if (detail && hasTracks) {
				showAlbumNotice(
					!downloads.supported
						? "Downloads aren't supported in this browser."
						: 'Connect to download this album.'
				);
			}
			return;
		}
		if (albumJob?.state === 'paused' || albumJob?.state === 'failed') {
			void downloads.resumeJob(albumJob.key);
			return;
		}
		try {
			await downloads.enqueueAlbum(detail.id, detail.title);
		} catch (error) {
			showAlbumNotice(
				error instanceof Error && error.message
					? error.message
					: "This album can't be downloaded on this device."
			);
		}
	}

	async function removeDownloadedAlbum(): Promise<void> {
		if (!detail) return;
		if (!window.confirm(`Remove the downloaded album “${detail.title}”?`)) return;
		await downloads.removeAlbum(detail.id);
		await tick();
		const target =
			(secondaryButton && !secondaryButton.disabled ? secondaryButton : null) ??
			(primaryButton && !primaryButton.disabled ? primaryButton : null) ??
			backLink;
		target?.focus({ preventScroll: true });
	}
</script>

<svelte:head>
	<title>{detail ? `${detail.title} · Buzz` : 'Album · Buzz'}</title>
</svelte:head>

{#if detail}
	<a class="back-link" href="/library/albums" bind:this={backLink}>
		<Icon name="chevron-left" size={16} />
		Albums
	</a>

	<header class="album-hero">
		<div class="art">
			<Artwork
				id={detail.id}
				src={detail.artUrl}
				decorative={false}
				label={detail.artUrl ? `Artwork for ${detail.title}` : `No artwork for ${detail.title}`}
				fallbackText={fallbackText}
				eager
			/>
		</div>
		<div class="copy">
			<h1 class="page-header__title">{detail.title}</h1>
			{#if detail.artist}
				<a class="artist" href={`/artist/${detail.artist.id}`}>{detail.artist.name}</a>
			{:else}
				<p class="artist artist--unknown">Unknown artist</p>
			{/if}
			{#if albumMeta}
				<p class="page-header__meta meta">{albumMeta}</p>
			{/if}
			{#if detail.genres.length > 0}
				<ul class="genres" aria-label="Genres">
					{#each detail.genres as genre (genre.id)}
						<li><a class="chip" href={`/genre/${genre.id}`}>{genre.name}</a></li>
					{/each}
				</ul>
			{/if}
			<CollectionActions
				label="Album actions"
				onplay={playAlbum}
				onshuffle={shuffleAlbum}
				playDisabled={!canPlay}
				shuffleDisabled={!canPlay || detail.tracks.length < 2}
				bind:playButton={primaryButton}
			>
				<HeartButton item={detail} label="Like album" />
				{#if albumDownload}
					<button
						class="button button--secondary download-action"
						type="button"
						bind:this={secondaryButton}
						disabled={!hasPlayableDownload}
						onclick={playDownloaded}
					>
						<Icon name="download" size={16} />
						Play downloaded
					</button>
				{:else if albumJob}
					<button
						class="button button--secondary download-action"
						type="button"
						bind:this={secondaryButton}
						disabled={
							connectionDown ||
							albumJob.state === 'downloading' ||
							albumJob.state === 'preparing'
						}
						onclick={downloadAlbum}
					>
						<Icon name="download" size={16} />
						{albumJob.state === 'failed'
							? 'Retry download'
							: albumJob.state === 'downloading' || albumJob.state === 'preparing'
								? 'Downloading…'
								: 'Resume download'}
					</button>
				{:else}
					<button
						class="button button--secondary download-action"
						type="button"
						bind:this={secondaryButton}
						disabled={!canDownload}
						onclick={downloadAlbum}
					>
						<Icon name="download" size={16} />
						Download album
					</button>
				{/if}
			</CollectionActions>
			<div class="download-state">
				<p
					class="download-status"
					class:error={statusIsError}
					class:notice={albumNotice !== null && statusMessage === albumNotice}
					class:progress={statusIsProgress}
					title={statusIsProgress ? statusMessage : undefined}
					role="status"
					aria-atomic="true"
				>
					{statusMessage}
				</p>
				{#if albumDownload}
					<button
						class="remove-download"
						type="button"
						onclick={removeDownloadedAlbum}
					>
						Remove download
					</button>
				{/if}
			</div>
		</div>
	</header>

	<section class="tracks" aria-label="Songs">
		{#if hasTracks}
			{#each discs as group (group.disc)}
				<div class="disc-group">
					{#if discs.length > 1}
						<h2 class="disc" id={`disc-${group.disc}-title`}>Disc {group.disc}</h2>
					{/if}
					<TrackList aria-labelledby={discs.length > 1 ? `disc-${group.disc}-title` : undefined}>
						{#each group.tracks as track (track.id)}
							<TrackRow
								{track}
								index={hasTrackNumbers ? (track.trackNumber ?? 0) : undefined}
								showArtwork={false}
								showAlbum={false}
								showArtist={showsTrackArtist(track)}
								source="album"
								onplay={playTrack}
							/>
						{/each}
					</TrackList>
				</div>
			{/each}
		{:else}
			<p class="empty">No songs in this album.</p>
		{/if}
	</section>

	{#if detail.moreByArtist.length > 0 || detail.similar.length > 0}
		<div class="related">
			{#if detail.moreByArtist.length > 0}
				<Shelf id="more-by-artist" title={`More by ${detail.artist?.name ?? 'this artist'}`}>
					{#each detail.moreByArtist as related (related.id)}
						<AlbumCard album={related} />
					{/each}
				</Shelf>
			{/if}
			{#if detail.similar.length > 0}
				<Shelf id="similar" title="Similar albums">
					{#each detail.similar as related (related.id)}
						<AlbumCard album={related} />
					{/each}
				</Shelf>
			{/if}
		</div>
	{/if}
{:else if album.state === 'unauthorized'}
	<SignInPanel />
{:else}
	<!-- Errors keep the page frame: back link and a heading, then the message. -->
	<a class="back-link" href="/library/albums">
		<Icon name="chevron-left" size={16} />
		Albums
	</a>
	<header class="page-header">
		<h1 class="page-header__title">Album</h1>
	</header>
	{#if notFound}
		<StatePanel
			title="Album not found"
			message="It may have been removed from your library."
			actionLabel="Back to albums"
			actionHref="/library/albums"
		/>
	{:else}
		<ErrorState message={errorMessage} onRetry={() => void invalidateAll()} />
	{/if}
{/if}

<style>
	.back-link {
		margin-bottom: var(--space-2);
	}

	.album-hero {
		display: grid;
		grid-template-columns: minmax(0, 1fr);
		gap: var(--space-5);
		align-items: start;
		padding-bottom: var(--space-3);
		border-bottom: 1px solid var(--line);
	}

	.art {
		width: min(160px, 100%);
		border-radius: var(--radius);
		overflow: hidden;
		box-shadow: var(--shadow-art);
	}

	.copy {
		display: flex;
		flex-direction: column;
		align-items: flex-start;
		gap: var(--space-2);
		min-width: 0;
	}

	h1 {
		max-width: 100%;
		overflow-wrap: anywhere;
	}

	.artist {
		display: inline-flex;
		align-items: center;
		min-height: var(--control);
		color: var(--accent);
		font-size: var(--text-body);
		font-weight: 620;
		text-decoration: none;
	}

	.artist--unknown {
		color: var(--muted);
		font-weight: 600;
	}

	@media (hover: hover) and (pointer: fine) {
		a.artist:hover {
			text-decoration: underline;
		}
	}

	.meta {
		font-variant-numeric: tabular-nums;
	}

	/* Chips keep a 32 px look with a 44 px hit area; 12 px between rows stops
	   the hit areas from overlapping. */
	.genres {
		display: flex;
		flex-wrap: wrap;
		gap: var(--space-3) var(--space-2);
		margin-block: var(--space-1);
	}

	.copy :global(.collection-actions) {
		margin-top: var(--space-2);
	}

	/* One reserved text line: enough that a status appearing never moves the
	   tracks, not the 44 px row it used to hold. The Remove download target is
	   still 44 px, but it grows into the hero's bottom padding (see below), not
	   into this row. */
	.download-state {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		justify-content: space-between;
		gap: 0 var(--space-3);
		width: 100%;
		min-height: calc(var(--text-meta) * 1.4);
	}

	/* The status and Remove download share the line at 100%; at large text the
	   status keeps a readable column and Remove wraps below it (it used to
	   collapse the status to nothing). */
	.download-status {
		flex: 1 1 8rem;
		min-width: 0;
		color: var(--muted);
		font-size: var(--text-meta);
		line-height: 1.4;
		font-variant-numeric: tabular-nums;
		overflow-wrap: anywhere;
	}

	/* Transfer progress is one line (the percentage leads, a long song title
	   truncates), so a transfer update can never change the row's height. */
	.download-status.progress {
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.download-status.error {
		color: var(--danger);
	}

	.download-status.notice {
		color: var(--ink);
	}

	.remove-download {
		position: relative;
		flex: none;
		padding: 0 var(--space-2);
		color: var(--faint);
		font-size: var(--text-meta);
		font-weight: 620;
		text-decoration: underline;
		text-underline-offset: 0.22em;
	}

	/* A 44 px hit area without a 44 px row: it extends down into the hero's
	   padding, not up over the Download button. */
	.remove-download::after {
		content: '';
		position: absolute;
		inset: calc(-1 * var(--space-1)) calc(-1 * var(--space-2)) calc(-1 * var(--space-5));
	}

	@media (hover: hover) and (pointer: fine) {
		.remove-download:hover {
			color: var(--danger);
		}
	}

	.remove-download:active {
		color: var(--danger);
	}

	.tracks {
		display: grid;
		gap: var(--space-5);
		margin-top: var(--section-gap);
	}

	.disc-group {
		display: grid;
		gap: var(--space-3);
		min-width: 0;
	}

	.disc {
		display: flex;
		align-items: center;
		gap: var(--space-3);
		color: var(--muted);
		font-size: var(--text-caption);
		font-weight: 680;
		letter-spacing: 0.06em;
		text-transform: uppercase;
	}

	.disc::after {
		flex: 1;
		height: 1px;
		background: var(--line);
		content: '';
	}

	.empty {
		padding: var(--space-4);
		border: 1px dashed var(--line-strong);
		border-radius: var(--radius-sm);
		color: var(--muted);
		font-size: var(--text-meta);
	}

	.related {
		display: grid;
		gap: var(--section-gap);
		margin-top: var(--section-gap);
	}

	/* Tablet, desktop and landscape phones: art beside the copy. */
	@media (min-width: 600px) {
		.album-hero {
			grid-template-columns: 200px minmax(0, 1fr);
			gap: var(--space-6);
			align-items: center;
		}

		.art {
			width: 200px;
		}
	}

	@media (min-width: 1024px) {
		.album-hero {
			grid-template-columns: 240px minmax(0, 1fr);
		}

		.art {
			width: 240px;
		}
	}

	/* Landscape phones: a smaller cover keeps the title and actions above the fold. */
	@media (min-width: 600px) and (max-height: 520px) {
		.album-hero {
			grid-template-columns: 160px minmax(0, 1fr);
			gap: var(--space-5);
			align-items: start;
		}

		.art {
			width: 160px;
		}
	}
</style>
