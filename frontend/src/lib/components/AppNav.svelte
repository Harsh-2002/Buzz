<script lang="ts">
	import { page } from '$app/state';
	import AppLogo from './AppLogo.svelte';
	import Icon from './Icon.svelte';
	import SidebarAccount from './SidebarAccount.svelte';
	import SidebarPlaylists from './SidebarPlaylists.svelte';
	import type { IconName } from './icons';
	import type { ListResponse, Track } from '#lib/api/types.ts';
	import { loadCached } from '#lib/cache/catalog.ts';
	import { formatCount } from '#lib/format.ts';
	import { favorites } from '#lib/state/favorites.svelte.ts';
	import { player } from '#lib/state/player.svelte.ts';
	import { playlistDialogs } from '#lib/state/playlists.svelte.ts';
	import { playLiked } from '#lib/state/quick-play.ts';
	import { session } from '#lib/state/session.svelte.ts';
	import { compactSidebarQuery, sidebar } from '#lib/state/sidebar.svelte.ts';
	import { stationAvailability } from '#lib/state/station-availability.svelte.ts';

	const mobilePaths: Partial<Record<IconName, string>> = {
		home: 'm3 10 9-7 9 7v10H3Z',
		library: 'M5 4v16m5-16v16m5-15 4 15'
	};

	const items: ReadonlyArray<{ href: string; label: string; icon: IconName }> = [
		{ href: '/', label: 'Home', icon: 'home' },
		{ href: '/search', label: 'Search', icon: 'search' },
		{ href: '/library/albums', label: 'Library', icon: 'library' },
		{ href: '/radio', label: 'Radio', icon: 'radio' },
		{ href: '/settings', label: 'Settings', icon: 'settings' }
	];

	// Desktop (>=1024) has one Settings entry, the account row below; the
	// upper menu item is not rendered there. Phones/tablets keep it.
	let desktop = $state(
		typeof window !== 'undefined' && window.matchMedia('(min-width: 1024px)').matches
	);
	$effect(() => {
		const query = window.matchMedia('(min-width: 1024px)');
		const compact = window.matchMedia(compactSidebarQuery);
		const update = () => {
			desktop = query.matches;
			sidebar.compactViewport = compact.matches;
		};
		update();
		query.addEventListener('change', update);
		compact.addEventListener('change', update);
		return () => {
			query.removeEventListener('change', update);
			compact.removeEventListener('change', update);
		};
	});

	let collapsed = $derived(sidebar.collapsed);
	let likedActive = $derived(page.url.pathname === '/library/liked');
	let writable = $derived(session.canMutate);
	let likedTotal = $state<number | null>(null);

	// The Liked Songs count, like a playlist's. It is the same one-item read the
	// Library playlists page makes, so the catalog cache serves it twice, and it
	// is read again whenever the liked set changes.
	$effect(() => {
		const account = session.accountKey;
		void favorites.likedRevision;
		if (!account) {
			likedTotal = null;
			return;
		}
		let live = true;
		void loadCached<ListResponse<Track>>(
			fetch,
			'/tracks?favorite=true&sort=title&order=asc&limit=1&offset=0'
		).then((result) => {
			if (live && result.state === 'ok') likedTotal = result.value.total;
		});
		return () => {
			live = false;
		};
	});

	function active(href: string): boolean {
		const path = page.url.pathname;
		if (href === '/') return path === '/';
		if (href === '/library/albums') {
			return (
				path === '/library' ||
				path.startsWith('/library/') ||
				path.startsWith('/album/') ||
				path.startsWith('/artist/') ||
				path.startsWith('/genre/') ||
				path.startsWith('/playlist/')
			);
		}
		return path === href || path.startsWith(`${href}/`);
	}

	function createPlaylist(): void {
		playlistDialogs.openCreate();
	}

	let likedBusy = $state(false);

	/** Play Liked Songs from the sidebar row without opening the page. */
	async function playLikedSongs(): Promise<void> {
		if (likedBusy || player.lockedByParty) return;
		likedBusy = true;
		try {
			await playLiked();
		} finally {
			likedBusy = false;
		}
	}
</script>

<nav class="app-nav" class:collapsed aria-label="Main">
	<div class="desktop-head">
		<a class="brand" href="/" aria-label="Buzz, Home">
			<AppLogo size={28} />
			<span class="brand-word wordmark" aria-hidden={collapsed ? 'true' : undefined}>Buzz</span>
		</a>
		<button
			class="collapse"
			type="button"
			aria-label={collapsed ? 'Expand sidebar' : 'Collapse sidebar'}
			aria-expanded={!collapsed}
			aria-controls="sidebar-body"
			onclick={() => sidebar.toggle()}
		>
			<Icon name={collapsed ? 'chevron-right' : 'chevron-left'} size={18} />
		</button>
	</div>

	<div class="nav-list" id="sidebar-body">
		{#each items as item (item.href)}
			{#if item.href === '/radio' ? stationAvailability.enabled : item.href !== '/settings' || !desktop}
			<a
				class="nav-link"
				class:radio-link={item.href === '/radio'}
				href={item.href}
				aria-current={active(item.href) ? 'page' : undefined}
				aria-label={item.label}
			>
				<span class="icon-wrap">
					{#if mobilePaths[item.icon]}
						<svg
							class="mobile-icon"
							width="20"
							height="20"
							viewBox="0 0 24 24"
							fill="none"
							stroke="currentColor"
							stroke-width="2"
							stroke-linecap="round"
							stroke-linejoin="round"
							aria-hidden="true"
							focusable="false"
							data-icon={item.label}
						>
							<path d={mobilePaths[item.icon]} />
						</svg>
						<Icon name={item.icon} size={20} class="desktop-icon" />
					{:else}
						<Icon name={item.icon} size={20} />
					{/if}
				</span>
				<span class="label">{item.label}</span>
			</a>
			{/if}
		{/each}
	</div>

	<div class="sidebar-scroll-wrap">
		<div class="sidebar-scroll">
			<div class="sidebar-pins">
				<div class="divider" aria-hidden="true"></div>

				<button
					class="new-playlist"
					type="button"
					disabled={!writable}
					aria-label={collapsed ? 'New playlist' : undefined}
					title={writable ? 'New playlist' : 'Connect to create'}
					onclick={createPlaylist}
				>
					<Icon name="plus" size={18} />
					<span class="new-label">New playlist</span>
				</button>

				<span class="liked-wrap">
					<a
						class="liked"
						href="/library/liked"
						aria-current={likedActive ? 'page' : undefined}
						aria-label={collapsed ? 'Liked Songs' : undefined}
						title="Liked Songs"
					>
						<Icon name="heart" size={18} />
						<span class="liked-copy">
							<span class="liked-title">Liked Songs</span>
							<span class="liked-sub">{likedTotal === null ? '' : formatCount(likedTotal, 'song')}</span>
						</span>
					</a>
					{#if likedTotal !== null && likedTotal > 0}
						<button
							class="liked-play"
							type="button"
							aria-label="Play Liked Songs"
							aria-busy={likedBusy}
							disabled={player.lockedByParty}
							onclick={() => void playLikedSongs()}
						>
							<Icon name="play" size={18} />
						</button>
					{/if}
				</span>
			</div>

			<SidebarPlaylists {collapsed} />
		</div>
		<span class="sidebar-fade" aria-hidden="true"></span>
	</div>

	<div class="sidebar-foot">
		<SidebarAccount />
	</div>
</nav>

<style>
	@media (width < 600px) {
		.nav-link.radio-link {
			display: none;
		}
	}
	.app-nav {
		position: fixed;
		z-index: var(--layer-nav);
		left: 0;
		right: 0;
		bottom: 0;
		display: grid;
		grid-template-columns: repeat(4, minmax(0, 1fr));
		height: calc(var(--tabs) + var(--safe-bottom));
		padding: 0 max(var(--space-1), var(--safe-right)) var(--safe-bottom)
			max(var(--space-1), var(--safe-left));
		border-top: 1px solid var(--line);
		background: var(--bg);
	}

	.desktop-head,
	.sidebar-scroll-wrap,
	.sidebar-foot {
		display: none;
	}

	.nav-list {
		display: grid;
		grid-template-columns: repeat(4, minmax(0, 1fr));
		grid-column: 1 / -1;
	}

	.nav-link {
		position: relative;
		display: grid;
		place-items: center;
		align-content: center;
		gap: var(--space-1);
		min-width: 0;
		min-height: var(--control);
		/* 4 px above and below in the 56 px tabs, 0 in the short-landscape 48 px. */
		margin: calc((var(--tabs) - 48px) / 2) var(--space-1);
		border-radius: var(--radius-md);
		color: var(--muted);
		text-decoration: none;
	}

	.icon-wrap {
		display: grid;
		place-items: center;
	}

	.mobile-icon {
		display: none;
	}

	.label {
		max-width: 100%;
		overflow: hidden;
		font-size: 0.68rem;
		font-weight: 600;
		line-height: 1;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	@media (hover: hover) and (pointer: fine) {
		.nav-link:hover {
			color: var(--ink);
		}
	}

	.nav-link:active {
		color: var(--ink);
	}

	.nav-link[aria-current='page'] {
		background: color-mix(in oklab, var(--accent) 9%, transparent);
		color: var(--accent);
	}

	@media (hover: hover) and (pointer: fine) {
		.nav-link[aria-current='page']:hover {
			background: color-mix(in oklab, var(--accent) 13%, transparent);
			color: var(--accent);
		}
	}

	.nav-link[aria-current='page'] .label {
		font-weight: 700;
	}

	@media (prefers-reduced-motion: no-preference) {
		.nav-link {
			transition:
				background-color var(--motion-feedback) var(--ease-soft),
				color var(--motion-feedback) var(--ease-soft),
				scale 120ms var(--ease-out);
		}

		.nav-link:active {
			scale: 0.97;
			transition: scale 90ms var(--ease-out);
		}
	}

	@media (width < 600px) {
		/* Phone tab bar, one design for iOS and Android: four equal icon-only
		   tabs (the accessible name carries the label; Queue stays one tap away
		   in Now Playing and the player). The current tab sits in a rounded box
		   centred behind its icon, with room on every side, instead of filling
		   the whole cell. */
		.label,
		.icon-wrap :global(.desktop-icon) {
			display: none;
		}

		.mobile-icon {
			display: block;
		}

		/* The four tabs sit in one centred group, 80 px apart (the 64 px pill plus
		   a 16 px gap), the way the system tab bars do, instead of stretching to
		   the screen edges: 97 px apart on a 390 px phone read as scattered. At
		   320 px the group simply fills the width. */
		.nav-list {
			width: min(100%, 320px);
			justify-self: center;
		}

		/* The bar's 1 px top border is part of its --tabs height. */
		.nav-link {
			min-height: calc(var(--tabs) - 1px);
			margin: 0;
			border-radius: 0;
		}

		/* A 64 × 40 pill behind the current icon, in the same tint as the
		   Library tabs and the desktop rail's current item, never closer than
		   8 px to the cell edge at 320 px. */
		.icon-wrap {
			width: min(64px, calc(100% - var(--space-4)));
			height: 40px;
			border-radius: var(--radius-pill);
		}

		.icon-wrap :global(svg) {
			width: 24px;
			height: 24px;
		}

		.nav-link[aria-current='page'] {
			background: transparent;
		}

		@media (hover: hover) and (pointer: fine) {
			.nav-link[aria-current='page']:hover {
				background: transparent;
			}
		}

		.nav-link[aria-current='page'] .icon-wrap {
			background: color-mix(in oklab, var(--accent) 12%, transparent);
		}

		/* Outline icons at rest; the current one is heavier (and the house solid),
		   the way the system tab bars mark it. */
		.nav-link[aria-current='page'] .icon-wrap :global(svg) {
			stroke-width: 2.5;
		}

		.nav-link[aria-current='page'] .mobile-icon[data-icon='Home'] {
			fill: currentColor;
		}

		/* With the mini player above, the two strips read as one surface and
		   the bar carries no rule of its own; alone, a hairline marks its edge. */
		:global(html:not(.player-idle)) .app-nav {
			border-top-color: transparent;
		}
	}

	@media (width < 600px) and (prefers-reduced-motion: no-preference) {
		.icon-wrap {
			transition: background-color var(--motion-feedback) var(--ease-soft);
		}
	}

	@media (min-width: 600px) {
		.app-nav {
			top: 0;
			left: var(--safe-left);
			right: auto;
			bottom: var(--player-height);
			display: block;
			width: var(--rail);
			height: auto;
			padding: calc(var(--safe-top) + var(--space-5)) var(--space-3) var(--space-3);
			border-top: 0;
			border-right: 1px solid var(--line);
			overflow-y: auto;
			overscroll-behavior: contain;
			scrollbar-width: none;
		}

		.app-nav::-webkit-scrollbar {
			display: none;
		}

		.nav-list {
			display: grid;
			grid-template-columns: 1fr;
			grid-template-rows: repeat(4, minmax(var(--control), auto));
			gap: var(--space-1);
		}

		.nav-link {
			gap: var(--space-1);
			margin: 0;
			border-radius: var(--radius-sm);
		}

		.nav-link:active:not([aria-current='page']) {
			background: var(--wash);
		}

		.label {
			font-size: var(--text-caption);
			line-height: 1.1;
		}
	}

	/* The 72 px rail has no room for readable labels. It is icon-only like the
	   phone tabs and the collapsed desktop rail; aria-label carries the name. */
	@media (min-width: 600px) and (width < 1024px) {
		.label {
			display: none;
		}
	}

	@media (min-width: 600px) and (hover: hover) and (pointer: fine) {
		.nav-link:hover:not([aria-current='page']) {
			background: var(--wash);
		}
	}

	@media (min-width: 1024px) {
		.app-nav {
			display: flex;
			flex-direction: column;
			width: var(--sidebar);
			height: auto;
			padding: 0 var(--space-3);
			gap: 0;
			border-right: 1px solid var(--line);
			overflow: hidden;
		}

		@media (prefers-reduced-motion: no-preference) {
			:global(html.sidebar-animating) .app-nav {
				transition: width var(--motion-route) var(--ease-soft);
			}
		}

		.desktop-head {
			display: flex;
			align-items: center;
			justify-content: space-between;
			gap: var(--space-2);
			min-height: var(--control);
			padding-top: calc(var(--safe-top) + var(--chrome-top));
		}

		/* Logo + wordmark, Home link. The mark's left edge sits in the same
		   column as the nav icons (sidebar padding plus this padding); it
		   keeps that x collapsed, where the wordmark folds away. */
		.brand {
			display: flex;
			align-items: center;
			gap: var(--space-2);
			min-height: var(--control);
			padding: 0 var(--space-1) 0 var(--space-3);
			border-radius: var(--radius-md);
			color: var(--ink);
			text-decoration: none;
		}

		.brand:focus-visible {
			outline-offset: -2px;
		}

		.wordmark {
			min-width: 0;
			overflow: hidden;
			font-size: 1.05rem;
			font-weight: 700;
			letter-spacing: -0.01em;
			line-height: 1.2;
			text-overflow: ellipsis;
			white-space: nowrap;
		}

		.brand-word {
			max-width: 6em;
			transition:
				max-width var(--motion-route) var(--ease-soft),
				opacity var(--motion-route) var(--ease-soft);
		}

		@media (prefers-reduced-motion: reduce) {
			.brand-word {
				transition: none;
			}
		}

		.collapse {
			display: grid;
			place-items: center;
			flex: none;
			width: var(--control);
			height: var(--control);
			border-radius: var(--radius-md);
			color: var(--muted);
		}

		@media (hover: hover) and (pointer: fine) {
			.collapse:hover {
				background: var(--wash);
				color: var(--ink);
			}
		}

		.collapse:active {
			background: var(--wash);
			color: var(--ink);
		}

		.collapse:focus-visible {
			outline-offset: 0;
		}

		.nav-list {
			display: grid;
			grid-template-columns: 1fr;
			grid-template-rows: none;
			gap: var(--space-1);
			margin-top: var(--space-1);
		}

		/* Expanded: a little air between the logo row and the menu. The rail keeps
		   its tight stack, where the expand control sits between logo and Home. */
		.app-nav:not(.collapsed) .nav-list {
			margin-top: var(--space-3);
		}

		.nav-link {
			display: flex;
			align-items: center;
			justify-content: flex-start;
			gap: var(--space-3);
			min-height: var(--control);
			margin: 0;
			padding: 0 var(--space-3);
			border-radius: var(--radius-md);
		}

		.label {
			font-size: 0.88rem;
			font-weight: 600;
			line-height: 1.2;
		}

		.nav-link[aria-current='page'] .label {
			font-weight: 700;
		}

		.sidebar-scroll-wrap {
			position: relative;
			display: flex;
			flex: 1;
			min-height: 0;
		}

		.sidebar-scroll {
			display: block;
			flex: 1;
			min-height: 0;
			margin-inline: calc(var(--space-2) * -1);
			padding-inline: var(--space-2);
			padding-bottom: var(--space-5);
			scroll-padding-bottom: var(--space-5);
			overflow-y: auto;
			overscroll-behavior: contain;
			scrollbar-width: none;
		}

		.sidebar-scroll::-webkit-scrollbar {
			display: none;
		}

		/* A quiet 24 px fade signals that the list continues under the footer;
		   the scroller's bottom padding lets the last row clear it. */
		.sidebar-fade {
			position: absolute;
			left: 0;
			right: 0;
			bottom: 0;
			height: var(--space-5);
			background: linear-gradient(to bottom, transparent, var(--bg));
			pointer-events: none;
		}

		/* New playlist and Liked Songs stay visible while the playlist list
		   scrolls beneath them. At 600 px height this leaves one playlist row
		   visible, which is the honest amount of room. */
		.sidebar-pins {
			position: sticky;
			z-index: 1;
			top: 0;
			display: grid;
			gap: var(--space-2);
			padding-block: var(--space-2) var(--space-2);
			background: var(--bg);
		}

		/* The pins grid gap (--space-2) is the only space on either side of the
		   divider, so New playlist sits as far below it as Liked Songs does
		   below New playlist. */
		.divider {
			height: 1px;
			background: var(--line);
		}

		.new-playlist {
			display: flex;
			align-items: center;
			justify-content: flex-start;
			gap: var(--space-3);
			width: 100%;
			min-height: var(--control);
			padding: 0 var(--space-3);
			border: 1px solid var(--line);
			border-radius: var(--radius-md);
			background: transparent;
			color: var(--ink);
			font-size: 0.88rem;
			font-weight: 600;
			line-height: 1.2;
		}

		@media (hover: hover) and (pointer: fine) {
			.new-playlist:hover:not(:disabled) {
				background: var(--wash);
				border-color: var(--line-strong);
			}
		}

		.new-playlist:active:not(:disabled) {
			background: var(--wash);
		}

		.new-playlist:disabled {
			color: var(--faint);
		}

		.new-playlist :global(svg) {
			flex: none;
		}

		.new-label {
			overflow: hidden;
			text-overflow: ellipsis;
			white-space: nowrap;
		}

		.liked {
			position: relative;
			display: flex;
			align-items: center;
			gap: var(--space-3);
			min-height: 52px;
			padding: 0 var(--space-3);
			border-radius: var(--radius-md);
			color: var(--ink);
			text-decoration: none;
		}

		.liked > :global(svg) {
			flex: none;
			color: var(--muted);
		}

		.liked-copy {
			display: grid;
			gap: var(--space-1);
			min-width: 0;
		}

		.liked-title {
			overflow: hidden;
			font-size: 0.84rem;
			font-weight: 600;
			line-height: 1.25;
			text-overflow: ellipsis;
			white-space: nowrap;
		}

		/* The line is always reserved, so the count arriving never moves the title. */
		.liked-sub {
			overflow: hidden;
			min-height: 1.25em;
			color: var(--muted);
			font-size: var(--text-caption);
			font-weight: 500;
			line-height: 1.25;
			text-overflow: ellipsis;
			white-space: nowrap;
		}

		@media (hover: hover) and (pointer: fine) {
			.liked:hover {
				background: var(--wash);
			}
		}

		.liked:active {
			background: var(--wash);
		}

		.liked[aria-current='page'] {
			background: color-mix(in oklab, var(--accent) 9%, transparent);
			color: var(--accent);
		}

		.liked[aria-current='page'] > :global(svg) {
			color: var(--accent);
		}

		.liked[aria-current='page'] .liked-sub {
			color: color-mix(in oklab, var(--accent) 68%, var(--muted));
		}

		.liked:focus-visible {
			outline-offset: -2px;
		}

		/* Tap to play without opening Liked Songs: a 44 px target at the row
		   end, revealed on hover (fine pointers) or keyboard focus; it
		   overlays the row end so the row geometry never moves. */
		.liked-wrap {
			position: relative;
			display: block;
		}

		.liked-play {
			position: absolute;
			top: 50%;
			right: 0;
			translate: 0 -50%;
			display: grid;
			place-items: center;
			width: var(--control);
			height: var(--control);
			border-radius: var(--radius-md);
			color: var(--ink);
			opacity: 0;
		}

		.liked-wrap:focus-within .liked-play,
		.liked-play:focus-visible {
			opacity: 1;
		}

		.liked-play:active {
			background: var(--wash);
		}

		@media (hover: hover) and (pointer: fine) {
			.liked-wrap:hover .liked-play {
				opacity: 1;
			}

			.liked-play:hover:not(:disabled) {
				background: var(--wash);
			}
		}

		/* No hover to reveal it on touch-only screens (a tablet at desktop
		   width included): show the play target quietly in the muted colour.
		   Fine pointers keep the hover/focus reveal above. */
		@media (hover: none), (pointer: coarse) {
			.liked-play {
				opacity: 1;
				color: var(--muted);
			}
		}

		.sidebar-foot {
			display: flex;
			align-items: center;
			flex: none;
			min-height: 64px;
			padding-block: var(--space-2);
			border-top: 1px solid var(--line);
		}

		/* Collapsed: 72 px of icons, labels remain in the accessible tree. */
		.app-nav.collapsed {
			width: var(--rail);
			padding-inline: var(--space-3);
		}

		.app-nav.collapsed .desktop-head {
			flex-direction: column;
			justify-content: center;
			gap: var(--space-1);
			padding-top: calc(var(--safe-top) + var(--space-4));
		}

		/* The mark stays anchored at the same x (align-self start, same left
		   padding), so it never jumps as the width animates; only the
		   wordmark folds away. The 44 px brand target stays in the rail. */
		.app-nav.collapsed .brand {
			align-self: flex-start;
			width: 44px;
			padding-inline: var(--space-3) var(--space-1);
		}

		.app-nav.collapsed .brand-word {
			max-width: 0;
			opacity: 0;
		}

		.app-nav.collapsed .label,
		.app-nav.collapsed .new-label,
		.app-nav.collapsed .liked-copy {
			position: absolute;
			width: 1px;
			height: 1px;
			padding: 0;
			margin: -1px;
			overflow: hidden;
			clip: rect(0 0 0 0);
			clip-path: inset(50%);
			white-space: nowrap;
			border: 0;
		}

		.app-nav.collapsed .nav-link {
			justify-content: center;
			padding: 0;
		}

		.app-nav.collapsed .new-playlist {
			justify-content: center;
			width: 44px;
			margin-inline: auto;
			padding: 0;
		}

		.app-nav.collapsed .liked {
			justify-content: center;
			width: 44px;
			margin-inline: auto;
			padding: 0;
		}

		/* The rail row is a single 44 px icon; there is no room to play from it. */
		.app-nav.collapsed .liked-play {
			display: none;
		}

		.app-nav.collapsed .sidebar-foot {
			justify-content: center;
		}

		.app-nav.collapsed .sidebar-foot :global(.account) {
			justify-content: center;
			width: 44px;
			padding: 0;
		}

		.app-nav.collapsed .sidebar-foot :global(.name),
		.app-nav.collapsed .sidebar-foot :global(.gear) {
			display: none;
		}
	}
</style>
