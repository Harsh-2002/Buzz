<script lang="ts">
	import LibraryTabs from '#lib/components/LibraryTabs.svelte';
	import { onMount } from 'svelte';
	import Artwork from '#lib/components/Artwork.svelte';
	import Icon from '#lib/components/Icon.svelte';
	import SignInPanel from '#lib/components/SignInPanel.svelte';
	import { downloads } from '#lib/downloads/manager.svelte.ts';
	import {
		downloadPercent,
		downloadStateText,
		queueSummary
	} from '#lib/downloads/queue.ts';
	import type { DownloadJob, LocalAlbumManifest, LocalAlbumTrack } from '#lib/downloads/types.ts';
	import { formatDuration } from '#lib/format.ts';
	import { network } from '#lib/state/network.svelte.ts';
	import { player } from '#lib/state/player.svelte.ts';
	import { session } from '#lib/state/session.svelte.ts';

	let jobs = $derived(downloads.activeJobs);
	let albums = $derived(
		[...downloads.albumManifests].sort((a, b) => b.addedAt.localeCompare(a.addedAt))
	);
	let songs = $derived(
		[...downloads.trackManifests].sort((a, b) => b.addedAt.localeCompare(a.addedAt))
	);
	// Verified tracks that play without a connection. Partial albums mean this
	// can be lower than the album and song counts beside it.
	let playable = $derived(new Set(downloads.trackRecords.map((record) => record.trackId)).size);
	let offline = $derived(!network.online || session.offline);
	let bytes = $derived(
		[...downloads.trackRecords].reduce((sum, record) => sum + record.bytes, 0) +
			[...downloads.artRecords].reduce((sum, record) => sum + record.bytes, 0)
	);

	onMount(() => {
		void session.ensure().then(() => downloads.activate(session.accountKey));
	});


	function formatBytes(value: number): string {
		if (!value) return '0 MB';
		if (value < 1024 * 1024) return `${Math.round(value / 1024)} KB`;
		if (value < 1024 * 1024 * 1024) return `${(value / (1024 * 1024)).toFixed(1)} MB`;
		return `${(value / (1024 * 1024 * 1024)).toFixed(2)} GB`;
	}

	function albumTotal(album: LocalAlbumManifest): number {
		return album.tracks.length + album.missing.length;
	}

	type AlbumRow =
		| { kind: 'track'; track: LocalAlbumTrack }
		| { kind: 'missing'; track: LocalAlbumManifest['missing'][number] };

	function albumRows(album: LocalAlbumManifest): AlbumRow[] {
		const rows: AlbumRow[] = [
			...album.tracks.map((track) => ({ kind: 'track' as const, track })),
			...album.missing.map((track) => ({ kind: 'missing' as const, track }))
		];
		return rows.sort(
			(a, b) =>
				a.track.disc - b.track.disc ||
				a.track.no - b.track.no ||
				a.track.title.localeCompare(b.track.title) ||
				a.track.trackId.localeCompare(b.track.trackId)
		);
	}

	function discs(album: LocalAlbumManifest): Array<{ disc: number; rows: AlbumRow[] }> {
		const groups = new Map<number, AlbumRow[]>();
		for (const row of albumRows(album)) {
			const list = groups.get(row.track.disc) ?? [];
			list.push(row);
			groups.set(row.track.disc, list);
		}
		return [...groups.entries()]
			.sort(([a], [b]) => a - b)
			.map(([disc, rows]) => ({ disc, rows }));
	}

	async function removeAlbum(album: LocalAlbumManifest): Promise<void> {
		if (!window.confirm(`Remove the downloaded album “${album.title}”?`)) return;
		await downloads.removeAlbum(album.albumId);
	}

	async function removeSong(trackId: string, title: string): Promise<void> {
		if (!window.confirm(`Remove the download “${title}”?`)) return;
		await downloads.removeTrack(trackId);
	}

	async function cancelJob(job: DownloadJob): Promise<void> {
		if (
			!window.confirm(
				`Remove “${job.title}” from the download queue? Any partial download data will be deleted.`
			)
		) {
			return;
		}
		await downloads.cancelJob(job.key);
	}
</script>

<svelte:head>
	<title>Downloads · Buzz</title>
</svelte:head>

<header class="page-header">
	<h1 class="page-header__title">Downloads</h1>
	<p class="page-header__meta">
		{#if albums.length || songs.length}
			{[
				`${albums.length} album${albums.length === 1 ? '' : 's'}`,
				`${songs.length} song${songs.length === 1 ? '' : 's'}`,
				formatBytes(bytes),
				// The status dock already says the app is offline; this adds only
				// what can still be played.
				...(offline && playable > 0
					? [`${playable} track${playable === 1 ? '' : 's'} playable offline`]
					: [])
			].join(' · ')}
		{:else}
			Keep albums and songs on this device.
		{/if}
	</p>
</header>

<LibraryTabs />

{#if !session.signedIn}
	<SignInPanel />
{:else if !downloads.supported}
	<div class="empty-state" role="status">
		<span class="empty-mark" aria-hidden="true"><Icon name="album" size={22} /></span>
		<h2>Downloads aren't supported here</h2>
		<p>This browser cannot keep audio on the device. Try Chrome or Edge.</p>
		<a class="button button--secondary" href="/library/albums">Browse library</a>
	</div>
{:else}
	<div class="content">
		{#if jobs.length > 0}
			<section class="section" aria-labelledby="active-title">
				<header class="section-head">
					<h2 id="active-title">Download queue</h2>
					<p class="queue-count" aria-live="polite">{queueSummary(jobs)}</p>
				</header>
				<ul class="job-list">
					{#each jobs as job (job.key)}
						<li class="job" data-state={job.state}>
							<div class="job-copy">
								<span class="job-title" title={job.title}>{job.title}</span>
								<span class="job-state" title={downloadStateText(job)}>
									{downloadStateText(job)}
								</span>
							</div>
							<div
								class="progress"
								role="progressbar"
								aria-label={`${job.title} download progress`}
								aria-valuemin="0"
								aria-valuemax="100"
								aria-valuenow={downloadPercent(job)}
								aria-valuetext={downloadStateText(job)}
							>
								<span style={`transform:scaleX(${downloadPercent(job) / 100})`}></span>
							</div>
							<div class="job-actions">
								{#if job.state === 'paused' || job.state === 'failed'}
									<button
										class="button button--secondary"
										type="button"
										onclick={() => void downloads.resumeJob(job.key)}
									>
										{job.state === 'failed' ? 'Retry' : 'Resume'}
									</button>
								{:else}
									<button
										class="button button--secondary"
										type="button"
										disabled={job.state === 'preparing'}
										onclick={() => void downloads.pauseJob(job.key)}
									>
										Pause
									</button>
								{/if}
								<button
									class="button button--quiet"
									type="button"
									onclick={() => void cancelJob(job)}
								>
									Cancel
								</button>
							</div>
						</li>
					{/each}
				</ul>
			</section>
		{/if}

		{#if albums.length > 0}
			<section class="section" aria-labelledby="albums-title">
				<h2 id="albums-title">Albums</h2>
				<div class="album-list">
					{#each albums as album (album.albumId)}
						<article class="download-album">
							<header class="album-head">
								<div class="album-art">
									<Artwork
										id={album.albumId}
										src={downloads.artUrl(album.albumId, album.artVersion)}
										decorative={false}
										label={`Artwork for ${album.title}`}
									/>
								</div>
								<div class="album-copy">
									<h3>{album.title}</h3>
									<p>{album.artist?.name ?? 'Unknown artist'}</p>
									<p class="state" class:partial={album.state === 'partial'}>
										{album.state === 'partial'
											? `Partial · ${album.tracks.length} of ${albumTotal(album)} songs`
											: `Ready · ${album.tracks.length} songs`}
									</p>
								</div>
								<div class="album-actions">
									<button
										class="button button--primary"
										type="button"
										disabled={album.tracks.length === 0}
										onclick={() => void player.playDownloadedAlbum(album.albumId)}
									>
										<Icon name="play" size={16} filled />
										Play
									</button>
									<button
										class="button button--quiet"
										type="button"
										onclick={() => void removeAlbum(album)}
									>
										Remove
									</button>
								</div>
							</header>
							<details class="tracks">
								<summary>
									<span>{albumTotal(album)} songs</span>
									<Icon name="chevron-down" size={16} />
								</summary>
								{#each discs(album) as group (group.disc)}
									{#if discs(album).length > 1}
										<h4>Disc {group.disc}</h4>
									{/if}
									<ol class="track-list">
										{#each group.rows as row (`${row.kind}-${row.track.trackId}`)}
											{#if row.kind === 'missing'}
												<li class="track-row missing">
													<span class="number">{row.track.no}</span>
													<span class="track-copy">
														<span class="track-title">{row.track.title}</span>
														<span class="track-meta">Not downloaded</span>
													</span>
													<span class="track-time">{formatDuration(row.track.durationMs)}</span>
												</li>
											{:else}
												<li class="track-row">
													<button
														class="row-hit"
														type="button"
														disabled={player.lockedByParty}
														tabindex="-1"
														aria-hidden="true"
														onclick={() =>
															void player.playDownloadedAlbum(album.albumId, row.track.trackId)}
													></button>
													<button
														class="play-button"
														type="button"
														aria-label={`Play ${row.track.title}`}
														onclick={() =>
															void player.playDownloadedAlbum(album.albumId, row.track.trackId)}
													>
														<Icon name="play" size={14} filled />
													</button>
													<span class="number">{row.track.no}</span>
													<span class="track-copy">
														<span class="track-title">{row.track.title}</span>
														<span class="track-meta">{row.track.artist?.name ?? album.artist?.name ?? ''}</span>
													</span>
													<span class="track-time">{formatDuration(row.track.durationMs)}</span>
												</li>
											{/if}
										{/each}
									</ol>
								{/each}
							</details>
						</article>
					{/each}
				</div>
			</section>
		{/if}

		{#if songs.length > 0}
			<section class="section" aria-labelledby="songs-title">
				<h2 id="songs-title">Songs</h2>
				<ol class="song-list">
					{#each songs as song (song.trackId)}
						<li class="song">
							<button
								class="row-hit"
								type="button"
								disabled={player.lockedByParty}
								tabindex="-1"
								aria-hidden="true"
								onclick={() => void player.playDownloadedTrack(song.trackId)}
							></button>
							<button
								class="play-button"
								type="button"
								aria-label={`Play ${song.title}`}
								onclick={() => void player.playDownloadedTrack(song.trackId)}
							>
								<Icon name="play" size={14} filled />
							</button>
							<span class="song-art">
								<Artwork
									id={song.albumId ?? song.trackId}
									src={downloads.artUrl(song.albumId ?? '', song.artVersion)}
								/>
							</span>
							<span class="track-copy">
								<span class="track-title">{song.title}</span>
								<span class="track-meta">{song.artist?.name ?? 'Unknown artist'}</span>
							</span>
							<span class="track-time">{formatDuration(song.durationMs)}</span>
							<button
								class="icon-button"
								type="button"
								aria-label={`Remove ${song.title} download`}
								onclick={() => void removeSong(song.trackId, song.title)}
							>
								<Icon name="close" size={16} />
							</button>
						</li>
					{/each}
				</ol>
			</section>
		{/if}

		{#if jobs.length === 0 && albums.length === 0 && songs.length === 0}
			<div class="empty-state" role="status">
				<span class="empty-mark" aria-hidden="true"><Icon name="album" size={22} /></span>
				<h2>No downloads yet</h2>
				<p>Open an album or song menu to download it for offline listening.</p>
				<a class="button button--secondary" href="/library/albums">Browse albums</a>
			</div>
		{/if}
	</div>
{/if}
<style>
	h1:focus {
		outline: none;
	}

	.content {
		display: grid;
		grid-template-columns: minmax(0, 1fr);
		gap: var(--section-gap);
	}

	/* The grid gap owns spacing between sections. */
	.content > .section {
		margin-top: 0;
	}

	h2 {
		font-size: var(--text-h2);
		line-height: 1.2;
	}

	.section-head {
		display: flex;
		flex-wrap: wrap;
		align-items: baseline;
		justify-content: space-between;
		gap: var(--space-1) var(--space-3);
	}

	.queue-count {
		color: var(--muted);
		font-size: var(--text-meta);
		line-height: 1.35;
		text-align: right;
		font-variant-numeric: tabular-nums;
	}

	.empty-mark {
		display: grid;
		place-items: center;
		width: var(--control);
		height: var(--control);
		border-radius: 50%;
		background: var(--bg);
		color: var(--accent);
	}

	.empty-state h2 {
		color: var(--ink);
	}

	.empty-state p {
		font-size: var(--text-body);
		line-height: 1.5;
	}

	.job-list,
	.album-list {
		display: grid;
		grid-template-columns: minmax(0, 1fr);
		gap: var(--row-gap);
	}

	.song-list,
	.track-list {
		display: grid;
		grid-template-columns: minmax(0, 1fr);
		gap: var(--space-1);
	}

	.job {
		display: grid;
		grid-template-columns: minmax(0, 1fr) auto;
		align-items: center;
		gap: var(--space-2) var(--space-4);
		min-height: 5rem;
		padding: var(--space-4);
		border: 1px solid var(--line);
		border-radius: var(--radius-md);
		background: var(--surface);
	}

	.job-copy {
		display: grid;
		gap: var(--space-1);
		min-width: 0;
	}

	.job-title,
	.job-state {
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.job-title {
		font-size: var(--text-body);
		font-weight: 650;
	}

	.job-state {
		min-height: 1.2rem;
		color: var(--muted);
		font-size: var(--text-meta);
	}

	.job[data-state='failed'] .job-state {
		color: var(--danger);
	}

	.job[data-state='paused'] .job-state {
		color: var(--faint);
	}

	.job[data-state='queued'] .job-state {
		color: var(--muted);
	}

	.progress {
		grid-column: 1 / -1;
		height: 4px;
		border-radius: var(--radius-pill);
		background: var(--line-strong);
		overflow: hidden;
	}

	.progress span {
		display: block;
		width: 100%;
		height: 100%;
		background: var(--accent);
		transform-origin: left center;
	}

	.job-actions {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: var(--control-gap);
	}

	.job-actions .button {
		max-width: 100%;
		white-space: normal;
	}

	@media (width < 600px) {
		.job {
			grid-template-columns: minmax(0, 1fr);
		}

		.job-actions {
			justify-content: flex-start;
		}
	}

	.download-album {
		display: grid;
		grid-template-columns: minmax(0, 1fr);
		gap: var(--space-3);
		padding: var(--card-pad);
		border: 1px solid var(--line);
		border-radius: var(--radius-md);
		background: var(--surface);
	}

	.album-head {
		display: grid;
		grid-template-columns: auto minmax(0, 1fr);
		align-items: center;
		gap: var(--space-3) var(--space-4);
	}

	.album-art {
		width: 72px;
		border-radius: var(--radius-sm);
		overflow: hidden;
	}

	.album-copy {
		display: grid;
		gap: var(--space-1);
		min-width: 0;
	}

	.album-copy h3 {
		overflow: hidden;
		font-size: var(--text-body);
		line-height: 1.25;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.album-copy p {
		overflow: hidden;
		color: var(--muted);
		font-size: var(--text-meta);
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.album-copy .state {
		min-height: 1.2rem;
		color: var(--faint);
		font-variant-numeric: tabular-nums;
	}

	.album-copy .state.partial {
		color: var(--accent);
	}

	.album-actions {
		grid-column: 1 / -1;
		display: flex;
		flex-wrap: wrap;
		gap: var(--control-gap);
	}

	.tracks {
		border-top: 1px solid var(--line);
		padding-top: var(--space-1);
	}

	.tracks summary {
		display: flex;
		align-items: center;
		justify-content: space-between;
		min-height: var(--control);
		color: var(--muted);
		cursor: pointer;
		font-size: var(--text-meta);
		list-style: none;
	}

	.tracks summary::-webkit-details-marker {
		display: none;
	}

	.tracks[open] summary :global(svg) {
		rotate: 180deg;
	}

	h4 {
		margin: var(--space-3) 0 var(--space-1);
		color: var(--faint);
		font-size: var(--text-caption);
		font-weight: 650;
		letter-spacing: 0.04em;
		text-transform: uppercase;
	}

	.track-row,
	.song {
		position: relative;
		display: grid;
		grid-template-columns: auto auto minmax(0, 1fr) auto;
		align-items: center;
		gap: var(--row-gap);
		min-height: var(--row-compact);
		padding: var(--row-pad-y) var(--row-pad-x);
		border-radius: var(--radius-sm);
	}

	/* The whole row plays: this transparent button sits behind the copy
	   (which passes clicks through) and under the row's own buttons. */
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

	.track-row .play-button,
	.song .play-button,
	.song .icon-button {
		position: relative;
		z-index: 1;
	}

	.number,
	.track-copy,
	.track-time,
	.song-art {
		position: relative;
		z-index: 1;
		pointer-events: none;
	}

	.song {
		grid-template-columns: auto auto minmax(0, 1fr) auto auto;
	}

	@media (hover: hover) and (pointer: fine) {
		.track-row:hover,
		.song:hover {
			background: var(--surface-hover);
		}
	}

	.track-row:active,
	.song:active {
		background: var(--surface-hover);
	}

	.track-row.missing {
		grid-template-columns: auto minmax(0, 1fr) auto;
		opacity: 0.55;
	}

	.play-button {
		display: grid;
		place-items: center;
		width: var(--control);
		height: var(--control);
		border-radius: 50%;
		color: var(--muted);
	}

	@media (hover: hover) and (pointer: fine) {
		.play-button:hover {
			background: var(--surface-hover);
			color: var(--ink);
		}
	}

	.play-button:active {
		background: var(--surface-hover);
		color: var(--ink);
	}

	.number {
		min-width: 1.25rem;
		color: var(--faint);
		font-size: var(--text-caption);
		font-variant-numeric: tabular-nums;
		text-align: right;
	}

	.song-art {
		width: var(--control);
		border-radius: var(--radius-sm);
		overflow: hidden;
	}

	.track-copy {
		display: grid;
		gap: var(--space-1);
		min-width: 0;
	}

	.track-title,
	.track-meta {
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.track-title {
		font-size: var(--text-body);
		font-weight: 600;
	}

	.track-meta {
		min-height: 1.05rem;
		color: var(--muted);
		font-size: var(--text-meta);
	}

	.track-time {
		color: var(--faint);
		font-size: var(--text-meta);
		font-variant-numeric: tabular-nums;
	}


	/* The play button already identifies a song row on a phone; dropping the
	   thumbnail keeps the title readable at 320 px and 200% text. */
	@media (width < 600px) {
		.song-art {
			display: none;
		}

		.song {
			grid-template-columns: auto minmax(0, 1fr) auto auto;
		}
	}

	@media (min-width: 600px) {
		.album-head {
			grid-template-columns: auto minmax(0, 1fr) auto;
		}

		.album-actions {
			grid-column: auto;
			flex-wrap: nowrap;
		}

		.album-art {
			width: 88px;
		}
	}
</style>
