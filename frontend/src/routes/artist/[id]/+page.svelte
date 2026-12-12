<script lang="ts">
	import { invalidateAll } from '$app/navigation';
	import { onDestroy } from 'svelte';
	import AlbumCard from '#lib/components/AlbumCard.svelte';
	import Artwork from '#lib/components/Artwork.svelte';
	import CollectionActions from '#lib/components/CollectionActions.svelte';
	import ErrorState from '#lib/components/ErrorState.svelte';
	import Icon from '#lib/components/Icon.svelte';
	import Shelf from '#lib/components/Shelf.svelte';
	import SignInPanel from '#lib/components/SignInPanel.svelte';
	import StatePanel from '#lib/components/StatePanel.svelte';
	import { formatCount } from '#lib/format.ts';
	import { playArtistDetail } from '#lib/state/quick-play-collections.ts';
	import { network } from '#lib/state/network.svelte.ts';
	import { session } from '#lib/state/session.svelte.ts';
	import type { PageProps } from './$types';

	let { data }: PageProps = $props();
	let artist = $derived(data.artist);
	let detail = $derived(artist.state === 'ok' ? artist.value : null);
	let errorMessage = $derived(artist.state === 'error' ? artist.message : "Can't reach your server.");
	let notFound = $derived(artist.state === 'error' && artist.code === 'not_found');
	let playingArtist = $state<string | null>(null);
	let playFeedback = $state<{ id: string; message: string } | null>(null);
	let mounted = true;
	let offline = $derived(!network.online || session.offline);

	onDestroy(() => {
		mounted = false;
	});

	async function playArtist(shuffle = false): Promise<void> {
		if (!detail || playingArtist === detail.id || offline) return;
		const selected = detail;
		const stillSelected = () => mounted && detail?.id === selected.id;
		playingArtist = selected.id;
		playFeedback = null;
		try {
			const outcome = await playArtistDetail(selected, { shuffle, shouldContinue: stillSelected });
			if (outcome === 'failed' && stillSelected()) {
				playFeedback = { id: selected.id, message: 'Couldn’t load songs. Try again.' };
			} else if (outcome === 'empty' && stillSelected()) {
				playFeedback = { id: selected.id, message: 'No songs available.' };
			}
		} finally {
			if (playingArtist === selected.id) playingArtist = null;
		}
	}
</script>

<svelte:head>
	<title>{detail ? `${detail.name} · Buzz` : 'Artist · Buzz'}</title>
</svelte:head>

{#if detail}
	<a class="back-link" href="/library/artists">
		<Icon name="chevron-left" size={16} />
		Artists
	</a>

	<header class="artist-hero">
		<div class="art">
			<Artwork id={detail.id} src={detail.artUrl} decorative={false} label={`Artwork for ${detail.name}`} eager />
		</div>
		<div class="copy">
			<h1 class="page-header__title">{detail.name}</h1>
			<p class="page-header__meta meta">
				{formatCount(detail.albumCount, 'album')} · {formatCount(detail.trackCount, 'song')}
			</p>
			{#if detail.genres.length > 0}
				<ul class="genres" aria-label="Genres">
					{#each detail.genres as genre (genre.id)}
						<li><a class="chip" href={`/genre/${genre.id}`}>{genre.name}</a></li>
					{/each}
				</ul>
			{/if}
			<CollectionActions
				label="Artist actions"
				onplay={() => void playArtist()}
				onshuffle={() => void playArtist(true)}
				playDisabled={detail.albumCount === 0 || offline}
				shuffleDisabled={detail.albumCount === 0 || offline}
				busy={playingArtist === detail.id}
			/>
			<p class="play-feedback" role="status">
				{#if offline}Connect to play.
				{:else if playingArtist === detail.id}Loading songs…
				{:else if playFeedback?.id === detail.id}{playFeedback.message}
				{/if}
			</p>
		</div>
	</header>

	<div class="sections">
		{#if detail.albums.length > 0}
			<Shelf id="artist-albums" title="Albums">
				{#each detail.albums as album (album.id)}
					<AlbumCard {album} />
				{/each}
			</Shelf>
		{:else}
			<p class="empty">No albums by this artist.</p>
		{/if}

		{#if detail.appearsOn.length > 0}
			<Shelf id="appears-on" title="Appears on">
				{#each detail.appearsOn as album (album.id)}
					<AlbumCard {album} />
				{/each}
			</Shelf>
		{/if}
	</div>
{:else if artist.state === 'unauthorized'}
	<SignInPanel />
{:else}
	<!-- Errors keep the page frame: back link and a heading, then the message. -->
	<a class="back-link" href="/library/artists">
		<Icon name="chevron-left" size={16} />
		Artists
	</a>
	<header class="page-header">
		<h1 class="page-header__title">Artist</h1>
	</header>
	{#if notFound}
		<StatePanel
			title="Artist not found"
			message="It may have been removed from your library."
			actionLabel="Back to artists"
			actionHref="/library/artists"
		/>
	{:else}
		<ErrorState message={errorMessage} onRetry={() => void invalidateAll()} />
	{/if}
{/if}

<style>
	.back-link {
		margin-bottom: var(--space-2);
	}

	.artist-hero {
		display: grid;
		grid-template-columns: minmax(0, 1fr);
		gap: var(--space-5);
		align-items: start;
		padding-bottom: var(--section-gap);
		border-bottom: 1px solid var(--line);
	}

	.art {
		width: min(160px, 100%);
		border-radius: 50%;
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

	.play-feedback {
		min-height: 1.4em;
		color: var(--muted);
		font-size: var(--text-meta);
		line-height: 1.4;
	}

	.sections {
		display: grid;
		gap: var(--section-gap);
		margin-top: var(--section-gap);
	}

	.empty {
		color: var(--muted);
		font-size: var(--text-meta);
	}

	@media (min-width: 600px) {
		.artist-hero {
			grid-template-columns: 200px minmax(0, 1fr);
			gap: var(--space-6);
			align-items: center;
		}

		.art {
			width: 200px;
		}
	}

	@media (min-width: 1024px) {
		.artist-hero {
			grid-template-columns: 240px minmax(0, 1fr);
		}

		.art {
			width: 240px;
		}
	}

	@media (min-width: 600px) and (max-height: 520px) {
		.artist-hero {
			grid-template-columns: 160px minmax(0, 1fr);
			gap: var(--space-5);
			align-items: start;
		}

		.art {
			width: 160px;
		}
	}
</style>
