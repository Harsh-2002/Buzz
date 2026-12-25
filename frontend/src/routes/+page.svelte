<script lang="ts">
	import { invalidateAll } from '$app/navigation';
	import { onDestroy, onMount } from 'svelte';
	import { preloadArt } from '#lib/art/cache.ts';
	import Artwork from '#lib/components/Artwork.svelte';
	import ErrorState from '#lib/components/ErrorState.svelte';
	import MediaCard from '#lib/components/MediaCard.svelte';
	import Shelf from '#lib/components/Shelf.svelte';
	import SignInPanel from '#lib/components/SignInPanel.svelte';
	import { ApiError, request } from '#lib/api/client.ts';
	import type { HomeItem, HomeShelf, Track } from '#lib/api/types.ts';
	import { loadCached } from '#lib/cache/catalog.ts';
	import { formatDuration } from '#lib/format.ts';
	import { network } from '#lib/state/network.svelte.ts';
	import { partySession } from '#lib/state/party-session.svelte.ts';
	import { player } from '#lib/state/player.svelte.ts';
	import { session } from '#lib/state/session.svelte.ts';
	import { stationAvailability } from '#lib/state/station-availability.svelte.ts';
	import { safeInternalHref } from '#lib/url.ts';
	import type { PageProps } from './$types';

	let { data }: PageProps = $props();
	let home = $derived(data.home);
	let hidden = $state<string[]>([]);
	let shelves = $derived(
		home.state === 'ok'
			? home.value.shelves.filter((shelf) => !hidden.includes(shelf.id))
			: []
	);
	let partyQueue = $derived(partySession.room?.source === 'queue');
	let current = $derived(
		partyQueue ? partySession.currentItem : session.signedIn ? player.current : null
	);
	let saved = $derived(home.state === 'ok' ? home.value.continue : null);
	let fallbackHref = $derived(
		home.state === 'ok' ? safeInternalHref(home.value.fallback.href) : null
	);
	// A party with an empty queue owns playback: the personal Continue card
	// must not offer to start old local music underneath the room.
	let continueItem = $derived(partyQueue ? current : (current ?? saved));
	let position = $derived(
		partyQueue ? partySession.positionMs : current ? player.positionMs : (saved?.positionMs ?? 0)
	);
	let duration = $derived(
		partyQueue ? partySession.durationMs : current ? player.durationMs : (saved?.durationMs ?? 0)
	);
	let heroPlaying = $derived(partyQueue ? partySession.playing : player.playing);
	let heroBuffering = $derived(
		partyQueue ? partySession.audioState === 'loading' : player.buffering
	);
	let resumeButtonSize = $derived(`Resume · ${formatDuration(Math.max(position, duration))}`);
	let progress = $derived(duration > 0 ? Math.min(1, position / duration) : 0);
	let needsConnection = $derived(!current && (!network.online || session.offline));
	let retried = $state(false);
	let shelfFeedback = $state<{ id: string; message: string } | null>(null);
	let trackFeedback = $state<{ id: string; message: string } | null>(null);
	let pendingTrack = $state<string | null>(null);
	let playIntent = 0;

	onDestroy(() => {
		playIntent += 1;
	});

	// The installed-PWA splash (app.html) holds until Home has mounted, and
	// the first-screen art is resolved + decoded in the background meanwhile
	// (preloadArt shares the Artwork cache, so this adds no extra request).
	// A browser tab ignores the boot-ready signal.
	onMount(() => {
		if (home.state === 'ok') {
			const accountKey = session.accountKey;
			const urls: (string | null)[] = [home.value.continue?.artUrl ?? null];
			for (const item of shelves[0]?.items.slice(0, 8) ?? []) urls.push(item.artUrl);
			for (const url of urls) {
				if (url) void preloadArt(url, accountKey);
			}
		}
		window.dispatchEvent(new CustomEvent('music:home-ready'));
	});

	$effect(() => {
		if (!retried && session.signedIn && home.state === 'unauthorized') {
			retried = true;
			void invalidateAll();
		}
	});

	function toggleContinue(): void {
		if (partySession.room) {
			partySession.toggleForListener();
			return;
		}
		if (current) void player.toggle();
		else if (saved && !needsConnection) void player.resumeContinue(saved);
	}

	async function dismiss(shelf: HomeShelf): Promise<void> {
		shelfFeedback = null;
		if (!session.canMutate) {
			shelfFeedback = { id: shelf.id, message: 'Connect to make changes.' };
			return;
		}
		try {
			await request<void>('/recommendations/feedback', {
				method: 'POST',
				csrf: session.csrf,
				body: {
					feedbackId: `fb-${crypto.randomUUID()}`,
					shelfId: shelf.id,
					itemId: shelf.items[0]?.id ?? '',
					action: 'dismiss_shelf'
				}
			});
			hidden = [...hidden, shelf.id];
		} catch (error) {
			shelfFeedback = {
				id: shelf.id,
				message: error instanceof ApiError ? error.message : 'Couldn’t update suggestions.'
			};
		}
	}

	async function playItem(shelf: HomeShelf, item: HomeItem): Promise<void> {
		if (item.type !== 'track' || player.lockedByParty) return;
		const intent = ++playIntent;
		pendingTrack = null;
		trackFeedback = null;
		if (!network.online || session.offline) {
			trackFeedback = { id: item.id, message: 'Connect to play.' };
			return;
		}
		pendingTrack = item.id;
		try {
			// Play the shelf's tracks as the queue starting at the tapped card,
			// not the tapped track alone: a one-track queue leaves Next dead.
			// 'shelf' is a valid PlayContextKind (queue-order.ts).
			const trackItems = shelf.items.filter((entry) => entry.type === 'track');
			const tappedIndex = trackItems.findIndex((entry) => entry.id === item.id);
			if (tappedIndex < 0) return;
			const results: (Track | null)[] = trackItems.map(() => null);
			let tappedFailed = false;
			const loads = trackItems.map(async (entry, index) => {
				try {
					const result = await loadCached<Track>(
						fetch,
						`/tracks/${encodeURIComponent(entry.id)}`
					);
					if (result.state === 'ok') results[index] = result.value;
					else if (index === tappedIndex && result.state === 'error') tappedFailed = true;
				} catch {
					if (index === tappedIndex) tappedFailed = true;
				}
			});
			// The tapped track decides: if it cannot load, say so at once instead
			// of waiting on the rest of the shelf.
			await loads[tappedIndex];
			if (intent !== playIntent) return;
			if (!results[tappedIndex]) {
				if (tappedFailed) trackFeedback = { id: item.id, message: 'Can’t play. Try again.' };
				return;
			}
			// Bounded wait for the rest: play with whatever has arrived after a
			// short timeout rather than holding the tapped song hostage to the
			// slowest shelf item. Individual failures are dropped.
			await Promise.race([
				Promise.all(loads),
				new Promise((resolve) => setTimeout(resolve, 2000))
			]);
			if (intent !== playIntent) return;
			const tracks = results.filter((track): track is Track => track !== null);
			const startIndex = tracks.findIndex((track) => track.id === item.id);
			if (startIndex < 0) return;
			await player.playFromTracks(tracks, startIndex, 'shelf', 0, {
				kind: 'shelf',
				title: shelf.title,
				href: '/'
			});
		} finally {
			if (intent === playIntent) pendingTrack = null;
		}
	}

</script>

<svelte:head>
	<title>Home · Buzz</title>
</svelte:head>

<header class="page-header">
	<h1 class="page-header__title">Home</h1>
</header>
<span class="sr-only" role="status">{trackFeedback?.message ?? ''}</span>

{#snippet libraryActions()}
	<a class="button button--secondary" href="/library/liked">Liked Songs</a>
	{#if stationAvailability.enabled}
		<a class="button button--secondary" href="/radio">Live Radio</a>
	{/if}
{/snippet}

{#if home.state === 'ok'}
	{#if continueItem}
		<section class="hero has-continue" aria-labelledby="continue-title">
			<div class="hero-art">
				<button
					class="hero-cover"
					type="button"
					aria-label={current && heroPlaying ? 'Pause' : `Resume ${continueItem.title}`}
					aria-busy={current ? heroBuffering : undefined}
					disabled={needsConnection}
					title={needsConnection ? 'Connect to play' : undefined}
					onclick={toggleContinue}
				>
					<Artwork
						id={continueItem.albumId ?? continueItem.id}
						src={continueItem.artUrl}
						decorative={false}
						label={`Artwork for ${continueItem.title}`}
						eager
					/>
				</button>
			</div>
			<div class="hero-copy">
				<div class="hero-text">
					<h2 id="continue-title" class="eyebrow">Continue listening</h2>
					<p class="hero-line">{continueItem.title}</p>
					<p class="hero-meta">{continueItem.subtitle}</p>
				</div>
				<div class="continue-progress" aria-hidden="true">
					<span style={`transform:scaleX(${progress})`}></span>
				</div>
				<div class="hero-actions">
					<button
						class="button button--primary continue-button"
						type="button"
						data-size={resumeButtonSize}
						disabled={needsConnection}
						title={needsConnection ? 'Connect to play' : undefined}
						aria-busy={current ? heroBuffering : undefined}
						onclick={toggleContinue}
					>
						<span>{current && heroPlaying ? 'Pause' : 'Resume'} · {formatDuration(position)}</span>
					</button>
					{@render libraryActions()}
				</div>
			</div>
		</section>
	{:else}
		<section class="hero" aria-labelledby="continue-title">
			<div class="hero-art">
				<Artwork id="home-hero" decorative={false} label="No track in progress" />
			</div>
			<div class="hero-copy">
				<div class="hero-text">
					<h2 id="continue-title" class="eyebrow">Continue listening</h2>
					<p class="hero-line">Nothing in progress.</p>
					<p class="hero-meta">Pick something from your library.</p>
				</div>
				<div class="hero-actions">
					<a class="button button--primary" href="/library/albums">Browse library</a>
					{@render libraryActions()}
				</div>
			</div>
		</section>
	{/if}

	{#if shelves.length > 0}
		<div class="sections">
			{#each shelves as shelf (shelf.id)}
				<Shelf
					id={shelf.id}
					title={shelf.title}
					reason={shelf.reason}
					signals={shelf.signals}
					dismissible={shelf.dismissible}
					seeAll={shelf.seeAll}
					onDismiss={() => void dismiss(shelf)}
					feedback={shelfFeedback?.id === shelf.id ? shelfFeedback.message : null}
				>
					{#each shelf.items as item (item.id)}
						<MediaCard
							{item}
							onplay={(tapped) => void playItem(shelf, tapped)}
							busy={pendingTrack === item.id}
							feedback={trackFeedback?.id === item.id ? trackFeedback.message : null}
						/>
					{/each}
				</Shelf>
			{/each}
		</div>
	{:else}
		<p class="empty-shelves">Your shelves will appear here.</p>
	{/if}

	{#if fallbackHref}
		<a class="fallback button button--secondary" href={fallbackHref}>{home.value.fallback.label}</a>
	{:else}
		<span class="fallback button button--secondary" aria-disabled="true">{home.value.fallback.label}</span>
	{/if}
{:else if home.state === 'unauthorized'}
	<SignInPanel />
{:else}
	<ErrorState message={home.message} onRetry={() => void invalidateAll()} />
{/if}

<style>
	/*
	 * Home: a quiet hero, then shelves. The hero keeps its two title lines and
	 * meta line reserved so a track change never moves the shelves below it.
	 */
	.hero {
		display: grid;
		grid-template-columns: minmax(0, 1fr);
		gap: var(--space-4);
		align-items: start;
	}

	.hero-art {
		width: 128px;
		border-radius: var(--radius);
		overflow: hidden;
		box-shadow: var(--shadow-art);
	}

	/* The cover itself resumes/pauses, exactly like the Resume button: the
	   button fills the reserved art box (128 px, 160 px from 600 px) so the
	   layout and CLS never move, and its target is the full cover. */
	.hero-cover {
		display: block;
		width: 100%;
		min-height: var(--control);
		text-align: start;
	}

	.hero-cover:disabled {
		opacity: 0.55;
	}

	/* The ring sits inside the cover: the art box clips overflow. */
	.hero-cover:focus-visible {
		outline-offset: -2px;
	}

	.hero-copy {
		display: grid;
		gap: var(--space-2);
		min-width: 0;
	}

	.eyebrow {
		margin-block-end: var(--space-1);
		color: var(--muted);
		font-size: var(--text-caption);
		font-weight: 700;
		letter-spacing: 0.08em;
		line-height: 1.2;
		text-transform: uppercase;
	}

	/* Reserve two title lines without separating the credits from progress. */
	.hero-text {
		display: grid;
		align-content: end;
		gap: var(--space-1);
		min-height: calc(
			1.2 * var(--text-caption) + 2.4 * var(--text-h2) + var(--space-3) + 1.4 * var(--text-meta)
		);
		min-width: 0;
	}

	.hero-line {
		display: -webkit-box;
		-webkit-box-orient: vertical;
		-webkit-line-clamp: 2;
		line-clamp: 2;
		overflow: hidden;
		overflow-wrap: anywhere;
		font-size: var(--text-h2);
		font-weight: 720;
		letter-spacing: -0.03em;
		line-height: 1.2;
		text-overflow: ellipsis;
		text-wrap: balance;
	}

	.hero-meta {
		overflow: hidden;
		color: var(--muted);
		font-size: var(--text-meta);
		line-height: 1.4;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.continue-progress {
		width: min(28rem, 100%);
		height: 3px;
		border-radius: var(--radius-pill);
		background: var(--line-strong);
		overflow: hidden;
	}

	.continue-progress span {
		display: block;
		width: 100%;
		height: 100%;
		background: var(--accent);
		transform-origin: left center;
	}

	.hero-actions {
		display: flex;
		flex-wrap: wrap;
		gap: var(--control-gap);
		margin-top: var(--space-2);
	}

	.continue-button {
		display: inline-grid;
		font-variant-numeric: tabular-nums;
	}

	.continue-button > span,
	.continue-button::before {
		grid-area: 1 / 1;
	}

	/* Reserve the longer action and the time at the end of this track. */
	.continue-button::before {
		content: attr(data-size);
		visibility: hidden;
	}

	@media (width < 600px) {
		.hero-copy {
			container-type: inline-size;
		}

		.hero-actions > .button {
			min-height: calc(var(--control) + var(--space-1));
			padding-inline: var(--space-2);
			font-size: var(--text-meta);
		}
	}

	@container (min-width: 17rem) {
		.hero-actions {
			flex-wrap: nowrap;
		}
	}

	@container (min-width: 22rem) {
		.hero-actions > .button {
			padding-inline: calc(var(--space-2) + var(--space-1) / 2);
		}
	}

	.sections {
		display: grid;
		gap: var(--section-gap);
		margin-top: var(--section-gap);
	}

	.sections :global(.shelf) {
		grid-template-columns: minmax(0, 1fr);
	}

	.sections :global(.shelf h2) {
		overflow-wrap: anywhere;
	}

	.empty-shelves {
		margin-top: var(--section-gap);
		color: var(--muted);
		font-size: var(--text-meta);
	}

	.fallback {
		display: flex;
		width: fit-content;
		margin-top: var(--section-gap);
	}

	/* Tablet and up: art beside the copy, a size that leaves the first shelf
	   visible even on a 1024 x 600 window. */
	@media (min-width: 600px) {
		.hero {
			grid-template-columns: 160px minmax(0, 1fr);
			gap: var(--space-5);
			align-items: center;
		}

		.hero-art {
			width: 160px;
		}
	}
</style>
