<script lang="ts">
	import { invalidateAll } from '$app/navigation';
	import { onDestroy } from 'svelte';
	import AlbumCard from '#lib/components/AlbumCard.svelte';
	import CardGrid from '#lib/components/CardGrid.svelte';
	import CollectionActions from '#lib/components/CollectionActions.svelte';
	import ErrorState from '#lib/components/ErrorState.svelte';
	import Icon from '#lib/components/Icon.svelte';
	import SignInPanel from '#lib/components/SignInPanel.svelte';
	import StatePanel from '#lib/components/StatePanel.svelte';
	import { formatCount } from '#lib/format.ts';
	import { playGenreDetail } from '#lib/state/quick-play-collections.ts';
	import { network } from '#lib/state/network.svelte.ts';
	import { session } from '#lib/state/session.svelte.ts';
	import type { PageProps } from './$types';

	let { data }: PageProps = $props();
	let genre = $derived(data.genre);
	let detail = $derived(genre.state === 'ok' ? genre.value : null);
	let errorMessage = $derived(genre.state === 'error' ? genre.message : "Can't reach your server.");
	let notFound = $derived(genre.state === 'error' && genre.code === 'not_found');
	let loading = $state(false);
	let feedback = $state<{ id: string; message: string } | null>(null);
	let offline = $derived(!network.online || session.offline);
	let mounted = true;

	onDestroy(() => {
		mounted = false;
	});

	async function playGenre(shuffle = false): Promise<void> {
		if (!detail || loading || offline) return;
		const selected = detail;
		loading = true;
		feedback = null;
		try {
			const outcome = await playGenreDetail(selected, {
				shuffle,
				shouldContinue: () => mounted && detail?.id === selected.id
			});
			if (outcome === 'failed') {
				feedback = { id: selected.id, message: 'Couldn’t load songs. Try again.' };
			} else if (outcome === 'empty') {
				feedback = { id: selected.id, message: 'No songs available.' };
			}
		} finally {
			loading = false;
		}
	}
</script>

<svelte:head>
	<title>{detail ? `${detail.name} · Buzz` : 'Genre · Buzz'}</title>
</svelte:head>

{#if detail}
	<a class="back-link" href="/library/genres">
		<Icon name="chevron-left" size={16} />
		Genres
	</a>

	<header class="genre-head">
		<h1 class="page-header__title">{detail.name}</h1>
		<p class="page-header__meta meta">
			{formatCount(detail.albumCount, 'album')} · {formatCount(detail.trackCount, 'song')}
		</p>
		<CollectionActions
			label="Genre actions"
			onplay={() => void playGenre()}
			onshuffle={() => void playGenre(true)}
			playDisabled={detail.trackCount === 0 || offline}
			shuffleDisabled={detail.trackCount === 0 || offline}
			busy={loading}
		/>
		<p class="play-feedback" role="status">
			{#if offline}Connect to play.
			{:else if loading}Loading songs…
			{:else if feedback?.id === detail.id}{feedback.message}
			{/if}
		</p>
	</header>

	{#if detail.albums.length > 0}
		<CardGrid kind="album">
			{#each detail.albums as album (album.id)}
				<li><AlbumCard {album} /></li>
			{/each}
		</CardGrid>
	{:else}
		<p class="empty">No music in this genre.</p>
	{/if}
{:else if genre.state === 'unauthorized'}
	<SignInPanel />
{:else}
	<!-- Errors keep the page frame: back link and a heading, then the message. -->
	<a class="back-link" href="/library/genres">
		<Icon name="chevron-left" size={16} />
		Genres
	</a>
	<header class="page-header">
		<h1 class="page-header__title">Genre</h1>
	</header>
	{#if notFound}
		<StatePanel
			title="Genre not found"
			message="It may have been removed from your library."
			actionLabel="Back to genres"
			actionHref="/library/genres"
		/>
	{:else}
		<ErrorState message={errorMessage} onRetry={() => void invalidateAll()} />
	{/if}
{/if}

<style>
	.back-link {
		margin-bottom: var(--space-2);
	}

	.genre-head {
		display: grid;
		gap: var(--space-2);
		justify-items: start;
		margin-bottom: var(--section-gap);
		padding-bottom: var(--section-gap);
		border-bottom: 1px solid var(--line);
	}

	h1 {
		max-width: 100%;
		overflow-wrap: anywhere;
	}

	.genre-head :global(.collection-actions) {
		margin-top: var(--space-2);
	}

	.play-feedback {
		min-height: 1.4em;
		color: var(--muted);
		font-size: var(--text-meta);
		line-height: 1.4;
	}

	.empty {
		color: var(--muted);
		font-size: var(--text-meta);
	}
</style>
