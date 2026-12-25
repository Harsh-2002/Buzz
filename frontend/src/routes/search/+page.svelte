<script lang="ts">
	import { afterNavigate, beforeNavigate, goto, invalidateAll } from '$app/navigation';
	import { navigating, page } from '$app/state';
	import { onDestroy, untrack } from 'svelte';
	import AlbumCard from '#lib/components/AlbumCard.svelte';
	import ArtistCard from '#lib/components/ArtistCard.svelte';
	import Artwork from '#lib/components/Artwork.svelte';
	import CardGrid from '#lib/components/CardGrid.svelte';
	import ErrorState from '#lib/components/ErrorState.svelte';
	import GenreCard from '#lib/components/GenreCard.svelte';
	import Icon from '#lib/components/Icon.svelte';
	import Pager from '#lib/components/Pager.svelte';
	import SignInPanel from '#lib/components/SignInPanel.svelte';
	import StatePanel from '#lib/components/StatePanel.svelte';
	import TrackList from '#lib/components/TrackList.svelte';
	import TrackRow from '#lib/components/TrackRow.svelte';
	import { playAlbumById } from '#lib/state/quick-play.ts';
	import { playArtistById, playGenreById } from '#lib/state/quick-play-collections.ts';
	import { formatCount } from '#lib/format.ts';
	import type { Track } from '#lib/api/types.ts';
	import { player } from '#lib/state/player.svelte.ts';
	import { session } from '#lib/state/session.svelte.ts';
	import type { PageProps } from './$types';

	let { data }: PageProps = $props();

	const scopes = [
		{ value: 'all', label: 'All' },
		{ value: 'songs', label: 'Songs' },
		{ value: 'albums', label: 'Albums' },
		{ value: 'artists', label: 'Artists' },
		{ value: 'genres', label: 'Genres' }
	] as const;

	type SearchType = (typeof scopes)[number]['value'];

	const typeValues = new Set<string>(scopes.map((scope) => scope.value));
	const PAGE_SIZE = 100;
	const RECENT_PREFIX = 'music.recentSearches';
	const LEGACY_RECENT_KEY = RECENT_PREFIX;

	function normalizeQuery(raw: string): string {
		return raw.trim().slice(0, 120);
	}

	let input = $state<HTMLInputElement>();
	let resultsRegion = $state<HTMLElement>();
	let searchTopEl = $state<HTMLElement>();
	let scopesEl = $state<HTMLElement>();
	let stickyOffset = $state(0);
	let value = $state(untrack(() => data.q));
	let timer: ReturnType<typeof setTimeout> | undefined;
	let focusResultsOnArrive = false;
	let legacyCleared = false;

	let recent = $state<string[]>([]);
	let recentAccount = $state<string | null>(null);
	let visibleRecent = $derived(recentAccount === session.accountKey ? recent : []);
	let interactionAccount: string | null = null;
	let searchInteracted = false;

	let busy = $derived(navigating !== null && navigating.to?.url.pathname === '/search');
	let search = $derived(data.search);
	let result = $derived(search?.state === 'ok' ? search.value : null);
	let scoped = $derived(data.scoped);
	let scopedSongs = $derived(scoped?.kind === 'songs' ? scoped.result : null);
	let scopedAlbums = $derived(scoped?.kind === 'albums' ? scoped.result : null);
	let scopedArtists = $derived(scoped?.kind === 'artists' ? scoped.result : null);
	let scopedGenres = $derived(scoped?.kind === 'genres' ? scoped.result : null);
	let topResult = $derived(result?.groups.top ?? null);
	let songs = $derived(result?.groups.songs ?? []);
	let albums = $derived(result?.groups.albums ?? []);
	let artists = $derived(result?.groups.artists ?? []);
	let genres = $derived(result?.groups.genres ?? []);
	let visibleSongs = $derived(
		topResult?.type === 'track'
			? songs.filter((track) => track.id !== topResult.id)
			: songs
	);
	let visibleAlbums = $derived(albums);
	let visibleArtists = $derived(artists);
	let visibleGenres = $derived(genres);
	let active = $derived(
		scoped?.kind === 'songs'
			? scoped.result
			: scoped?.kind === 'albums'
				? scoped.result
				: scoped?.kind === 'artists'
					? scoped.result
					: scoped?.kind === 'genres'
						? scoped.result
						: null
	);
	let allResultCount = $derived.by(() => {
		if (!result) return 0;
		const seen = new Set<string>();
		if (topResult) seen.add(`${topResult.type}:${topResult.id}`);
		for (const track of songs) seen.add(`track:${track.id}`);
		for (const album of albums) seen.add(`album:${album.id}`);
		for (const artist of artists) seen.add(`artist:${artist.id}`);
		for (const genre of genres) seen.add(`genre:${genre.id}`);
		return seen.size;
	});
	let total = $derived(scoped ? (active?.state === 'ok' ? active.value.total : 0) : allResultCount);
	let currentPage = $derived(data.page);
	let totalPages = $derived(Math.max(1, Math.ceil(total / PAGE_SIZE)));
	let hasMore = $derived(active?.state === 'ok' ? active.value.hasMore : false);
	let firstItem = $derived(active?.state === 'ok' ? active.value.offset + 1 : 0);
	let lastItem = $derived(
		active?.state === 'ok' ? active.value.offset + active.value.items.length : 0
	);
	let topTrack = $derived.by(() => {
		const top = topResult;
		if (!top || top.type !== 'track') return null;
		return songs.find((track) => track.id === top.id) ?? null;
	});

	function recentKey(accountKey: string): string {
		return `${RECENT_PREFIX}.${accountKey}`;
	}

	function parseRecent(raw: string | null): string[] {
		if (!raw) return [];
		try {
			const stored: unknown = JSON.parse(raw);
			if (!Array.isArray(stored)) return [];
			const seen = new Set<string>();
			const items: string[] = [];
			for (const item of stored) {
				if (typeof item !== 'string') continue;
				const clean = normalizeQuery(item);
				if (clean.length < 2 || seen.has(clean)) continue;
				seen.add(clean);
				items.push(clean);
				if (items.length === 5) break;
			}
			return items;
		} catch {
			return [];
		}
	}

	function readRecent(accountKey: string): string[] {
		try {
			return parseRecent(localStorage.getItem(recentKey(accountKey)));
		} catch {
			return [];
		}
	}

	function clearRecent(): void {
		recent = [];
		const accountKey = session.accountKey;
		if (!accountKey) return;
		try {
			localStorage.removeItem(recentKey(accountKey));
		} catch {
			// Recent searches are a convenience, not required state.
		}
	}

	$effect(() => {
		const accountKey = session.accountKey;
		if (accountKey === recentAccount) return;
		recentAccount = accountKey;
		if (interactionAccount === null) {
			interactionAccount = accountKey;
			searchInteracted = data.q.length >= 2;
		} else if (interactionAccount !== accountKey) {
			interactionAccount = accountKey;
			searchInteracted = false;
		}
		if (!accountKey) {
			recent = [];
			return;
		}
		if (!legacyCleared) {
			legacyCleared = true;
			try {
				// The old unnamespaced list cannot be attributed to an account.
				if (localStorage.getItem(LEGACY_RECENT_KEY) !== null) {
					localStorage.removeItem(LEGACY_RECENT_KEY);
				}
			} catch {
				// Ignore unavailable storage.
			}
		}
		recent = readRecent(accountKey);
	});

	$effect(() => {
		const accountKey = session.accountKey;
		const loadedQuery = data.q;
		if (!accountKey || recentAccount !== accountKey) return;
		if (interactionAccount !== accountKey || !searchInteracted) return;
		if (loadedQuery.length < 2) return;
		if (loadedQuery !== normalizeQuery(page.url.searchParams.get('q') ?? '')) return;
		const ready = search ? search.state === 'ok' : active?.state === 'ok';
		if (!ready) return;
		const next = [loadedQuery, ...recent.filter((item) => item !== loadedQuery)].slice(0, 5);
		if (next.join('\n') === recent.join('\n')) return;
		recent = next;
		try {
			localStorage.setItem(recentKey(accountKey), JSON.stringify(next));
		} catch {
			// Recent searches are a convenience, not required state.
		}
	});

	beforeNavigate(({ type }) => {
		if (type === 'goto') return;
		cancelTimer();
		focusResultsOnArrive = false;
	});

	afterNavigate(({ from, to, type }) => {
		if (to?.url.pathname !== '/search') return;
		const query = to.url.searchParams.get('q');
		// Live results update the URL, but the field still belongs to the person typing.
		if (type === 'popstate' || (type === 'link' && query !== from?.url.searchParams.get('q'))) {
			value = normalizeQuery(query ?? '');
		}
		if (!focusResultsOnArrive) return;
		focusResultsOnArrive = false;
		resultsRegion?.focus();
	});

	onDestroy(() => {
		if (timer) clearTimeout(timer);
	});

	$effect(() => {
		const element = searchTopEl;
		if (!element) return;
		const update = () => {
			const top = Number.parseFloat(getComputedStyle(element).top) || 0;
			stickyOffset = Math.round(top + element.offsetHeight + 8);
		};
		update();
		const observer = new ResizeObserver(update);
		observer.observe(element);
		window.addEventListener('resize', update);
		return () => {
			observer.disconnect();
			window.removeEventListener('resize', update);
		};
	});

	$effect(() => {
		const type = data.type;
		if (!scopesEl) return;
		void type;
		const selected = scopesEl.querySelector<HTMLElement>('[aria-current="page"]');
		if (!selected) return;
		// Scroll only as far as needed so the current scope is fully visible and
		// the first scopes never get pushed out of view.
		const left = selected.offsetLeft;
		const right = left + selected.offsetWidth;
		if (left < scopesEl.scrollLeft + 8) {
			scopesEl.scrollTo({ left: Math.max(0, left - 8) });
		} else if (right > scopesEl.scrollLeft + scopesEl.clientWidth - 32) {
			scopesEl.scrollTo({ left: right - scopesEl.clientWidth + 32 });
		}
	});

	function keepScopeVisible(event: FocusEvent): void {
		const target = event.target;
		if (!scopesEl || !(target instanceof HTMLElement)) return;
		const targetRect = target.getBoundingClientRect();
		const railRect = scopesEl.getBoundingClientRect();
		if (targetRect.left < railRect.left) {
			scopesEl.scrollLeft -= railRect.left - targetRect.left + 8;
		} else if (targetRect.right > railRect.right) {
			scopesEl.scrollLeft += targetRect.right - railRect.right + 8;
		}
	}

	function currentType(): SearchType {
		const raw = page.url.searchParams.get('type');
		return raw && typeValues.has(raw) ? (raw as SearchType) : 'all';
	}

	function urlFor(queryValue: string, type: SearchType = currentType()): string {
		const next = new URL('/search', window.location.origin);
		const clean = normalizeQuery(queryValue);
		if (clean) next.searchParams.set('q', clean);
		if (type !== 'all') next.searchParams.set('type', type);
		return `${next.pathname}${next.search}`;
	}

	function pageHref(target: number): string {
		const next = new URL(page.url.href);
		if (target <= 1) next.searchParams.delete('page');
		else next.searchParams.set('page', String(target));
		return `${next.pathname}${next.search}${next.hash}`;
	}

	function cancelTimer(): void {
		if (timer) clearTimeout(timer);
		timer = undefined;
	}

	function navigate(
		url: string,
		options: { focusResults?: boolean; replace?: boolean } = {}
	): void {
		if (page.url.pathname !== '/search') return;
		if (url === `${page.url.pathname}${page.url.search}` && !navigating.to) {
			if (options.focusResults) resultsRegion?.focus();
			return;
		}
		focusResultsOnArrive = options.focusResults === true;
		void goto(url, { replace: options.replace === true, reset: focusResultsOnArrive });
	}

	function schedule(): void {
		cancelTimer();
		searchInteracted = true;
		const next = normalizeQuery(value);
		timer = setTimeout(() => {
			timer = undefined;
			navigate(urlFor(next, currentType()), { replace: true });
		}, 220);
	}

	function submit(event: SubmitEvent): void {
		event.preventDefault();
		cancelTimer();
		searchInteracted = true;
		navigate(urlFor(value, currentType()), { focusResults: true });
	}

	function scopeClick(event: MouseEvent, scope: SearchType): void {
		if (event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) {
			return;
		}
		event.preventDefault();
		cancelTimer();
		searchInteracted = true;
		navigate(urlFor(value, scope), { focusResults: event.detail === 0 });
	}

	function clear(): void {
		value = '';
		cancelTimer();
		searchInteracted = true;
		navigate(urlFor('', currentType()));
		input?.focus();
	}

	function choose(next: string): void {
		value = next;
		cancelTimer();
		searchInteracted = true;
		navigate(urlFor(next, currentType()), { focusResults: true });
	}

	function playTrack(track: Track): void {
		const list = result ? visibleSongs : scopedSongs?.state === 'ok' ? scopedSongs.value.items : null;
		if (!list) return;
		const index = list.findIndex((entry) => entry.id === track.id);
		void player.playFromTracks(list, index >= 0 ? index : 0, 'search');
	}

	function playTop(track: Track): void {
		// Reuse the song-row path so Next keeps working: the top track is
		// filtered out of visibleSongs, so play from the full songs list at
		// its index there. Fall back to single-track play when it is absent.
		const list = result
			? songs
			: scopedSongs?.state === 'ok'
				? scopedSongs.value.items
				: null;
		if (!list) {
			void player.playTrack(track, 'search');
			return;
		}
		const index = list.findIndex((entry) => entry.id === track.id);
		if (index < 0) {
			void player.playTrack(track, 'search');
			return;
		}
		void player.playFromTracks(list, index, 'search');
	}

	let topCollectionBusy = $state(false);

	/** An artist or genre top result plays from its badge, like an album's. */
	async function playTopCollection(): Promise<void> {
		if (topCollectionBusy || !topResult) return;
		const top = topResult;
		topCollectionBusy = true;
		try {
			if (top.type === 'artist') await playArtistById(top.id);
			else if (top.type === 'genre') await playGenreById(top.id);
		} finally {
			topCollectionBusy = false;
		}
	}

	function hrefFor(type: 'artist' | 'album' | 'track' | 'genre', id: string): string | null {
		if (type === 'artist') return `/artist/${id}`;
		if (type === 'album') return `/album/${id}`;
		if (type === 'genre') return `/genre/${id}`;
		return null;
	}
</script>

<svelte:head>
	<title>{data.q ? `Search: ${data.q} · Buzz` : 'Search · Buzz'}</title>
</svelte:head>

<header class="page-header">
	<h1 class="page-header__title">Search</h1>
</header>

<div class="search-top" bind:this={searchTopEl}>
	<form class="search-form" role="search" action="/search" method="get" onsubmit={submit}>
		<span class="search-icon" aria-hidden="true"><Icon name="search" size={19} /></span>
		<label class="sr-only" for="search-input">Search your library</label>
		<input
			id="search-input"
			bind:this={input}
			bind:value={value}
			name="q"
			type="search"
			placeholder="Songs, albums, artists"
			autocomplete="off"
			autocapitalize="off"
			spellcheck="false"
			enterkeyhint="search"
			maxlength={120}
			oninput={schedule}
		/>
		{#if value}
			<button class="clear" type="button" aria-label="Clear search" onclick={clear}>
				<Icon name="close" size={18} />
			</button>
		{/if}
	</form>

	<nav class="scopes" aria-label="Search scope" bind:this={scopesEl} onfocusin={keepScopeVisible}>
		{#each scopes as scope (scope.value)}
			<a
				href={urlFor(value, scope.value)}
				aria-current={data.type === scope.value ? 'page' : undefined}
				onclick={(event) => scopeClick(event, scope.value)}
			>
				{scope.label}
			</a>
		{/each}
	</nav>
</div>

<div
	class="results"
	class:busy
	bind:this={resultsRegion}
	style={`--search-sticky-offset:${stickyOffset}px`}
	tabindex="-1"
	role="region"
	aria-label="Search results"
	aria-busy={busy}
>
	{#if busy}
		<div class="search-progress" aria-hidden="true"><span></span></div>
	{/if}

	{#if !data.q}
		<div class="intro">
			<StatePanel
				icon="search"
				title="Search your library"
				message="Find songs, albums, artists and genres by name."
			/>
			{#if visibleRecent.length > 0}
				<div class="recent">
					<div class="recent-head">
						<h2>Recent searches</h2>
						<button type="button" onclick={clearRecent}>Clear</button>
					</div>
					<ul>
						{#each visibleRecent as item (item)}
							<li>
								<button class="chip" type="button" onclick={() => choose(item)}>
									<Icon name="search" size={16} />
									{item}
								</button>
							</li>
						{/each}
					</ul>
				</div>
			{/if}
		</div>
	{:else if scoped}
		{#if active?.state === 'unauthorized'}
			<SignInPanel />
		{:else if active?.state === 'error'}
			<ErrorState message={active.message} onRetry={() => void invalidateAll()} />
		{:else if active?.state === 'ok'}
			<p class="status" class:sr-only={total === 0 && !busy} aria-live="polite">
				{busy
					? 'Searching…'
					: total === 0
						? `Nothing matches “${data.q}”.`
						: `${formatCount(total, 'result')} for “${data.q}”`}
			</p>

			{#if active.offline}
				<p class="notice">Offline · showing saved results.</p>
			{/if}

			{#if scopedSongs?.state === 'ok'}
				{#if scopedSongs.value.items.length > 0}
					<section aria-labelledby="search-songs">
						<header>
							<h2 id="search-songs">Songs</h2>
						</header>
						<TrackList>
							{#each scopedSongs.value.items as track (track.id)}
								<TrackRow {track} source="search" onplay={playTrack} />
							{/each}
						</TrackList>
					</section>
				{/if}
			{:else if scopedAlbums?.state === 'ok'}
				{#if scopedAlbums.value.items.length > 0}
					<section aria-labelledby="search-albums">
						<header>
							<h2 id="search-albums">Albums</h2>
						</header>
						<CardGrid kind="album">
							{#each scopedAlbums.value.items as album (album.id)}
								<li><AlbumCard {album} /></li>
							{/each}
						</CardGrid>
					</section>
				{/if}
			{:else if scopedArtists?.state === 'ok'}
				{#if scopedArtists.value.items.length > 0}
					<section aria-labelledby="search-artists">
						<header>
							<h2 id="search-artists">Artists</h2>
						</header>
						<CardGrid kind="artist">
							{#each scopedArtists.value.items as artist (artist.id)}
								<li><ArtistCard {artist} /></li>
							{/each}
						</CardGrid>
					</section>
				{/if}
			{:else if scopedGenres?.state === 'ok'}
				{#if scopedGenres.value.items.length > 0}
					<section aria-labelledby="search-genres">
						<header>
							<h2 id="search-genres">Genres</h2>
						</header>
						<CardGrid kind="genre">
							{#each scopedGenres.value.items as genre (genre.id)}
								<li><GenreCard {genre} /></li>
							{/each}
						</CardGrid>
					</section>
				{/if}
			{/if}

			{#if active.value.items.length === 0 && total > 0}
				<StatePanel
					title="No results on this page"
					message="The library changed. Start from the first page."
					actionLabel="First page"
					actionHref={urlFor(data.q, currentType())}
				/>
			{:else if active.value.items.length > 0 && (currentPage > 1 || hasMore)}
				<Pager
					label="Search result pages"
					page={currentPage}
					{totalPages}
					{total}
					{firstItem}
					{lastItem}
					{hasMore}
					href={pageHref}
				/>
			{:else if total === 0}
				<StatePanel
					icon="search"
					title="No results"
					message={`Nothing matches “${data.q}”.`}
					actionLabel="Clear search"
					onAction={clear}
				/>
			{/if}
		{/if}
	{:else if search?.state === 'unauthorized'}
		<SignInPanel />
	{:else if search?.state === 'error'}
		<ErrorState message={search.message} onRetry={() => void invalidateAll()} />
	{:else if result}
		<p class="status" class:sr-only={total === 0 && !busy} aria-live="polite">
			{busy
				? 'Searching…'
				: total === 0
					? `Nothing matches “${data.q}”.`
					: `${formatCount(total, 'result')} for “${data.q}”`}
		</p>

		{#if result.partial}
			<p class="notice">Offline search covers saved items.</p>
		{/if}

		{#if topResult}
			{@const top = topResult}
			{@const href = hrefFor(top.type, top.id)}
			{#if top.type === 'track' && topTrack}
				<button
					class="top-result top-action"
					type="button"
					onclick={() => {
						if (topTrack) playTop(topTrack);
					}}
				>
					<span class="top-art"><Artwork id={top.id} src={top.artUrl} /></span>
					<span class="top-copy">
						<span class="top-type">Top result · Play</span>
						<span class="top-title">{top.title}</span>
						<span class="top-subtitle">{top.subtitle}</span>
					</span>
				</button>
			{:else if href && top.type === 'album'}
				<!-- Open the album from the card, or play it straight from the badge. -->
				<div class="top-wrap">
					<a class="top-result" {href}>
						<span class="top-art"><Artwork id={top.id} src={top.artUrl} /></span>
						<span class="top-copy">
							<span class="top-type">Top result</span>
							<span class="top-title">{top.title}</span>
							<span class="top-subtitle">{top.subtitle}</span>
						</span>
					</a>
					<button
						class="top-play"
						type="button"
						aria-label={`Play ${top.title}`}
						onclick={() => void playAlbumById(top.id)}
					>
						<span class="badge" aria-hidden="true"><Icon name="play" size={16} filled /></span>
					</button>
				</div>
			{:else if href}
				<!-- Open the artist or genre from the card, or play it straight from the badge. -->
				<div class="top-wrap">
					<a class="top-result" {href}>
						<span class="top-art"><Artwork id={top.id} src={top.artUrl} /></span>
						<span class="top-copy">
							<span class="top-type">Top result</span>
							<span class="top-title">{top.title}</span>
							<span class="top-subtitle">{top.subtitle}</span>
						</span>
					</a>
					<button
						class="top-play"
						type="button"
						aria-label={`Play ${top.title}`}
						aria-busy={topCollectionBusy}
						disabled={player.lockedByParty}
						onclick={() => void playTopCollection()}
					>
						<span class="badge" aria-hidden="true"><Icon name="play" size={16} filled /></span>
					</button>
				</div>
			{:else}
				<div class="top-result">
					<span class="top-art"><Artwork id={top.id} src={top.artUrl} /></span>
					<span class="top-copy">
						<span class="top-type">Top result</span>
						<span class="top-title">{top.title}</span>
						<span class="top-subtitle">{top.subtitle}</span>
					</span>
				</div>
			{/if}
		{/if}

		{#if visibleSongs.length > 0}
			<section aria-labelledby="search-songs">
				<header>
					<h2 id="search-songs">Songs</h2>
					{#if data.type === 'all'}
						<a href={urlFor(data.q, 'songs')}>See all</a>
					{/if}
				</header>
				<TrackList>
					{#each visibleSongs as track (track.id)}
						<TrackRow {track} source="search" onplay={playTrack} />
					{/each}
				</TrackList>
			</section>
		{/if}

		{#if visibleAlbums.length > 0}
			<section aria-labelledby="search-albums">
				<header>
					<h2 id="search-albums">Albums</h2>
					{#if data.type === 'all'}
						<a href={urlFor(data.q, 'albums')}>See all</a>
					{/if}
				</header>
				<CardGrid kind="album">
					{#each visibleAlbums as album (album.id)}
						<li><AlbumCard {album} /></li>
					{/each}
				</CardGrid>
			</section>
		{/if}

		{#if visibleArtists.length > 0}
			<section aria-labelledby="search-artists">
				<header>
					<h2 id="search-artists">Artists</h2>
					{#if data.type === 'all'}
						<a href={urlFor(data.q, 'artists')}>See all</a>
					{/if}
				</header>
				<CardGrid kind="artist">
					{#each visibleArtists as artist (artist.id)}
						<li><ArtistCard {artist} /></li>
					{/each}
				</CardGrid>
			</section>
		{/if}

		{#if visibleGenres.length > 0}
			<section aria-labelledby="search-genres">
				<header>
					<h2 id="search-genres">Genres</h2>
					{#if data.type === 'all'}
						<a href={urlFor(data.q, 'genres')}>See all</a>
					{/if}
				</header>
				<CardGrid kind="genre">
					{#each visibleGenres as genre (genre.id)}
						<li><GenreCard {genre} /></li>
					{/each}
				</CardGrid>
			</section>
		{/if}

		{#if total === 0 && !topResult}
			<StatePanel
				icon="search"
				title="No results"
				message={`Nothing matches “${data.q}”.`}
				actionLabel="Clear search"
				onAction={clear}
			/>
		{/if}
	{/if}
</div>

<style>
	/* The field and scopes stay under the safe-area edge while results scroll. */
	.search-top {
		position: sticky;
		z-index: var(--layer-nav);
		top: var(--safe-top);
		display: grid;
		grid-template-columns: minmax(0, 1fr);
		gap: var(--space-2);
		margin-inline: calc(max(var(--page-gutter), var(--safe-left)) * -1)
			calc(max(var(--page-gutter), var(--safe-right)) * -1);
		padding: var(--space-2) max(var(--page-gutter), var(--safe-right)) var(--space-3)
			max(var(--page-gutter), var(--safe-left));
		background: var(--bg);
	}

	.search-form {
		display: flex;
		align-items: center;
		gap: var(--space-2);
		min-width: 0;
		min-height: 48px;
		padding: 0 var(--space-2) 0 var(--space-4);
		border: 2px solid var(--line);
		border-radius: var(--radius-pill);
		background: var(--surface);
	}

	.search-icon {
		flex: none;
		color: var(--muted);
	}

	input[type='search'] {
		flex: 1;
		min-width: 0;
		min-height: var(--control);
		border: 0;
		outline: none;
		background: transparent;
		color: var(--ink);
		font-size: max(16px, 1rem);
	}

	input[type='search']::-webkit-search-cancel-button {
		display: none;
	}

	input::placeholder {
		color: var(--faint);
	}

	.clear {
		display: grid;
		place-items: center;
		width: var(--control);
		height: var(--control);
		border-radius: 50%;
		color: var(--muted);
	}

	@media (hover: hover) and (pointer: fine) {
		.clear:hover {
			background: var(--surface-hover);
			color: var(--ink);
		}
	}

	.clear:active {
		background: var(--surface-hover);
		color: var(--ink);
	}

	.scopes {
		/* offsetLeft of the scopes is measured from this box, not from the sticky wrapper. */
		position: relative;
		display: flex;
		gap: var(--space-1);
		min-width: 0;
		overflow-x: auto;
		overscroll-behavior-x: contain;
		padding-inline-end: var(--space-5);
		scroll-padding-inline: var(--space-2) var(--space-6);
		scrollbar-width: none;
		-webkit-mask-image: linear-gradient(to right, #000 calc(100% - var(--space-5)), transparent);
		mask-image: linear-gradient(to right, #000 calc(100% - var(--space-5)), transparent);
	}

	.scopes::-webkit-scrollbar {
		display: none;
	}

	.scopes a {
		display: inline-flex;
		align-items: center;
		justify-content: center;
		flex: none;
		min-width: var(--control);
		height: var(--control);
		padding: 0 var(--space-3);
		border-radius: var(--radius-pill);
		color: var(--muted);
		font-size: var(--text-meta);
		font-weight: 600;
		text-decoration: none;
		white-space: nowrap;
	}

	.scopes a:focus-visible {
		outline-offset: -2px;
	}

	@media (hover: hover) and (pointer: fine) {
		.scopes a:hover {
			background: var(--surface);
			color: var(--ink);
		}
	}

	.scopes a:active {
		color: var(--ink);
	}

	/* Current scope: the same tint and accent text as the Library tabs. */
	.scopes a[aria-current='page'] {
		background: color-mix(in oklab, var(--accent) 10%, transparent);
		color: var(--accent);
	}

	.results {
		position: relative;
		display: grid;
		gap: var(--section-gap);
		padding-top: var(--space-3);
		scroll-margin-top: var(--search-sticky-offset, 8.5rem);
	}

	.results:focus {
		outline: none;
	}

	.results :global(a),
	.results :global(button),
	.results :global(summary) {
		scroll-margin-top: var(--search-sticky-offset, 8.5rem);
	}

	.search-progress {
		position: absolute;
		top: 0;
		left: 0;
		right: 0;
		height: 2px;
		overflow: hidden;
		background: var(--line);
	}

	.search-progress span {
		display: block;
		width: 38%;
		height: 100%;
		background: var(--accent);
	}

	@media (prefers-reduced-motion: no-preference) {
		.search-progress span {
			animation: search-slide 1.1s var(--ease-soft) infinite;
		}
	}

	@keyframes search-slide {
		from {
			transform: translateX(-100%);
		}
		to {
			transform: translateX(360%);
		}
	}

	.intro {
		display: grid;
		gap: var(--section-gap);
	}

	.recent {
		display: grid;
		gap: var(--space-2);
	}

	.recent-head {
		display: flex;
		align-items: center;
		justify-content: space-between;
	}

	.recent h2 {
		font-size: var(--text-body);
	}

	.recent-head button {
		min-height: var(--control);
		margin-inline-end: calc(var(--space-3) * -1);
		padding-inline: var(--space-3);
		border-radius: var(--radius-sm);
		color: var(--muted);
		font-size: var(--text-meta);
		font-weight: 600;
	}

	/* Chips are 32 px tall with a 44 px hit area, so rows keep 12 px between
	   them and the areas never overlap. */
	.recent ul {
		display: flex;
		flex-wrap: wrap;
		gap: var(--space-3) var(--space-2);
		padding-block: var(--space-1);
	}

	.status {
		margin: 0;
		color: var(--muted);
		font-size: var(--text-meta);
	}

	.top-result {
		display: flex;
		align-items: center;
		gap: var(--space-4);
		padding: var(--space-3);
		border: 1px solid var(--line);
		border-radius: var(--radius);
		text-align: left;
		text-decoration: none;
	}

	.top-action {
		width: 100%;
	}

	.top-wrap {
		position: relative;
		max-width: 44rem;
	}

	.top-wrap .top-result {
		padding-inline-end: calc(var(--control) + var(--space-4));
	}

	.top-play {
		position: absolute;
		inset-block: 0;
		inset-inline-end: var(--space-3);
		display: grid;
		place-items: center;
		width: var(--control);
		margin-block: auto;
		height: var(--control);
	}

	.top-play .badge {
		display: grid;
		place-items: center;
		width: 32px;
		height: 32px;
		border-radius: 50%;
		background: var(--accent);
		color: var(--accent-ink);
		box-shadow: var(--shadow-1);
	}

	@media (hover: hover) and (pointer: fine) {
		.top-action:hover,
		.top-result:hover {
			background: var(--surface);
		}
	}

	.top-action:active,
	.top-result:active {
		background: var(--surface);
	}

	.top-art {
		flex: none;
		width: 64px;
		border-radius: var(--radius-sm);
		overflow: hidden;
	}

	.top-copy {
		display: grid;
		gap: var(--space-1);
		min-width: 0;
	}

	.top-type {
		color: var(--faint);
		font-size: var(--text-caption);
		font-weight: 650;
	}

	.top-title {
		overflow: hidden;
		font-size: var(--text-body);
		font-weight: 680;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.top-subtitle {
		overflow: hidden;
		color: var(--muted);
		font-size: var(--text-meta);
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	section {
		display: grid;
		gap: var(--space-4);
	}

	section header {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		justify-content: space-between;
		gap: var(--space-4);
	}

	section h2 {
		font-size: var(--text-h2);
		line-height: 1.2;
	}

	/* "See all" is a 44 px target; the negative margin keeps its text on the gutter. */
	section header a {
		display: inline-flex;
		align-items: center;
		min-height: var(--control);
		margin-inline-end: calc(var(--space-3) * -1);
		padding-inline: var(--space-3);
		border-radius: var(--radius-sm);
		color: var(--muted);
		font-size: var(--text-meta);
		font-weight: 600;
		text-decoration: none;
	}

	@media (hover: hover) and (pointer: fine) {
		section header a:hover {
			color: var(--ink);
			text-decoration: underline;
		}
	}

	@media (min-width: 600px) {
		.top-result {
			max-width: 44rem;
		}
	}

	@media (min-width: 1024px) {
		.top-art {
			width: 80px;
		}
	}
</style>
