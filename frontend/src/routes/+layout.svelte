<script lang="ts">
	import '#lib/styles/global.css';
	import { afterNavigate, goto, invalidateAll, onNavigate } from '$app/navigation';
	import { navigating, page } from '$app/state';
	import { onDestroy, onMount, tick, untrack } from 'svelte';
	import AppNav from '#lib/components/AppNav.svelte';
	import PartyChip from '#lib/components/PartyChip.svelte';
	import PlayerBar from '#lib/components/PlayerBar.svelte';
	import PlaybackAlert from '#lib/components/PlaybackAlert.svelte';
	import PlaylistDialogHost from '#lib/components/PlaylistDialogHost.svelte';
	import PlaylistPicker from '#lib/components/PlaylistPicker.svelte';
	import PlaylistToast from '#lib/components/PlaylistToast.svelte';
	import RouteSkeleton from '#lib/components/RouteSkeleton.svelte';
	import { routeSkeletonKind, type RouteSkeletonKind } from '#lib/components/skeleton.ts';
	import { purgeArt } from '#lib/art/cache.ts';
	import {
		cancelCatalogRetries,
		purgeCatalog,
		resetCatalogNavigationCache
	} from '#lib/cache/catalog.ts';
	import { downloads } from '#lib/downloads/manager.svelte.ts';
	import { listenBroadcast } from '#lib/state/broadcast.ts';
	import { favorites } from '#lib/state/favorites.svelte.ts';
	import { network } from '#lib/state/network.svelte.ts';
	import { isGuestLinkUrl, partyDestination, partyLink } from '#lib/state/party.ts';
	import { clearPartyInvite, rememberPartyInvite } from '#lib/state/pending-party-invite.ts';
	import { player } from '#lib/state/player.svelte.ts';
	import { devices } from '#lib/devices/store.svelte.ts';
	import DevicePicker from '#lib/components/DevicePicker.svelte';
	import {
		playlistDialogs,
		playlistPicker,
		playlists,
		refreshPlaylistsOnReconnect
	} from '#lib/state/playlists.svelte.ts';
	import { partyGuest } from '#lib/state/party-guest.svelte.ts';
	import { partySession } from '#lib/state/party-session.svelte.ts';
	import { projectionStatus } from '#lib/state/projection.svelte.ts';
	import { pwa } from '#lib/state/pwa.svelte.ts';
	import { session } from '#lib/state/session.svelte.ts';
	import { loadStationAvailability, stationAvailability } from '#lib/state/station-availability.svelte.ts';
	import { configureRadioAudio, hasStationOutput, radio, restartRadioSession } from '#lib/radio/index.ts';
	import { bindStationDeviceOutput } from '#lib/radio/device-output.svelte.ts';
	import { syncStationMetadata } from '#lib/radio/player/media-session.ts';
	import { sidebar } from '#lib/state/sidebar.svelte.ts';
	import Icon from '#lib/components/Icon.svelte';
	import { likedDownload } from '#lib/state/liked-download.svelte.ts';
	import { startTabTitle } from '#lib/state/tab-title.svelte.ts';
	import { libraryRefresh } from '#lib/state/library-refresh.svelte.ts';
	import { profile } from '#lib/state/profile.svelte.ts';
	import { theme } from '#lib/state/theme.svelte.ts';
	import { formatSyncedAt } from '#lib/format.ts';
	import type { LayoutProps } from './$types';

	theme.ensure();

	let { children }: LayoutProps = $props();
	let audio = $state<HTMLAudioElement>();
	let routeEnter = $state(false);
	let routeTimer: ReturnType<typeof setTimeout> | null = null;
	// A public link is its own page for a guest: no navigation and no member
	// player (the guest page may still create its own <audio> after a tap).
	// A signed-in member who opens it is handed to the member app in
	// this tab (partyGuest.asMember, set by the guest page's auth probe); the
	// held invite crosses over in memory only. A change of the URL's guest
	// flag otherwise reloads the document, so member and guest state cannot
	// mix in either direction.
	let urlGuest = $derived(isGuestLinkUrl(page.url));
	let guestMode = $derived(urlGuest && !partyGuest.asMember);
	const startedAsGuest = untrack(() => urlGuest);
	let isNowPlaying = $derived(page.url.pathname === '/now-playing');
	let isRadio = $derived(page.url.pathname === '/radio' || page.url.pathname === '/radio/');
	let isSetup = $derived(page.url.pathname === '/setup');
	let showPlayer = $derived(session.signedIn && !isSetup);
	let lastAccount = $state<string | null>(null);

	$effect(() => {
		if (radio.player.audioElement) {
			syncStationMetadata(radio.listeningSlot?.track ?? null, radio.player.playing);
		}
	});

	$effect(() => {
		const selected = devices.station;
		const status = radio.player.status;
		if (!selected || !devices.isStationHere || !hasStationOutput()) return;
		if (status === 'playing' && !selected.playing) void devices.reportStationPlaying(true);
		else if (status === 'paused' && selected.playing) void devices.reportStationPlaying(false);
	});
	let projectionPreparing = $derived(
		navigating !== null && projectionStatus.preparing && page.url.pathname !== '/setup'
	);
	let slowRouteKind = $state<RouteSkeletonKind | null>(null);
	let slowRouteTimer: ReturnType<typeof setTimeout> | undefined;

	// Fast navigations keep the previous page until the new one is ready. If a
	// navigation stretches past a short beat (weak network or a large list),
	// swap in the destination's skeleton so the app never looks frozen.
	$effect(() => {
		const nav = navigating;
		const preparing = projectionPreparing;
		const guest = guestMode;
		const currentPath = page.url.pathname;
		if (slowRouteTimer) {
			clearTimeout(slowRouteTimer);
			slowRouteTimer = undefined;
		}
		if (!nav?.to || guest || preparing || isSetup) {
			slowRouteKind = null;
			return;
		}
		const target = nav.to.url;
		if (target.pathname === currentPath) {
			slowRouteKind = null;
			return;
		}
		const kind = routeSkeletonKind(target.pathname);
		slowRouteKind = null;
		slowRouteTimer = setTimeout(() => {
			slowRouteTimer = undefined;
			slowRouteKind = kind;
		}, 180);
		return () => {
			if (slowRouteTimer) {
				clearTimeout(slowRouteTimer);
				slowRouteTimer = undefined;
			}
		};
	});

	let offlineText = $derived(
		network.usingCache
			? 'Offline · showing saved library'
			: session.offline
				? "Can't reach your server."
				: !network.online
					? 'Offline. Connect to play.'
					: ''
	);

	// The offline line can be closed for the rest of the offline spell; it
	// returns the next time the app goes offline.
	let offlineDismissed = $state(false);
	let offlineShown = $derived(offlineText !== '' && !offlineDismissed);
	let offlineTitle = $derived(
		network.usingCache && network.lastSyncedAt
			? `${offlineText} · updated ${formatSyncedAt(network.lastSyncedAt)}`
			: offlineText
	);
	$effect(() => {
		if (offlineText === '') offlineDismissed = false;
	});

	$effect(() => {
		if (urlGuest !== startedAsGuest && !partyGuest.asMember) window.location.reload();
	});

	// The installed-PWA boot splash (app.html) holds until the sign-in screen
	// itself is the ready screen; a browser tab ignores this signal.
	$effect(() => {
		if (session.status === 'signed_out' || session.status === 'unavailable') {
			window.dispatchEvent(new CustomEvent('music:boot-ready'));
		}
	});

	$effect(() => {
		document.documentElement.classList.toggle('now-playing', isNowPlaying);
		return () => document.documentElement.classList.remove('now-playing');
	});

	$effect(() => {
		document.documentElement.classList.toggle('sidebar-collapsed', !guestMode && sidebar.collapsed);
	});

	$effect(() => {
		// The member handover ended (sign-out): a public link in this tab is a
		// guest link again, not a trip to the sign-in screen.
		if (partyGuest.asMember && session.status === 'signed_out') {
			partyGuest.resetAsMember();
			if (urlGuest) return;
		}
		if (!guestMode && !isSetup && !isRadio && (session.status === 'signed_out' || session.status === 'unavailable')) {
			const url = new URL(window.location.href);
			if (url.pathname === '/party' && !untrack(() => lastAccount)) rememberPartyInvite(url);
			void goto('/setup', { replace: true });
		}
	});

	$effect(() => {
		if (guestMode) return;
		const accountKey = session.accountKey;
		const previous = lastAccount;
		if (previous !== accountKey) untrack(restartRadioSession);
		if (previous && previous !== accountKey) {
			clearPartyInvite();
			if (accountKey) {
				const destination = partyDestination(new URL(window.location.href));
				if (destination?.invite) {
					void goto(partyLink(window.location.origin, destination.id), { replace: true });
				}
			}
			favorites.reset();
			playlists.reset();
			playlistPicker.close(false);
			playlistDialogs.close(false);
			void player.purgeAccount(previous);
			void purgeArt(previous);
			void purgeCatalog(previous);
			downloads.deactivate();
		}
		if (accountKey && accountKey !== previous) {
			favorites.reset();
			void player.restore(accountKey);
			void partySession.restoreForAccount(accountKey);
		} else if (accountKey) {
			void downloads.activate(accountKey);
		}
		lastAccount = accountKey;
	});

	// Likes made offline are shown at once and sent when a write is possible;
	// Liked Songs is kept on the device when that setting is on (installed app).
	$effect(() => {
		if (guestMode) return;
		const accountKey = session.accountKey;
		favorites.adopt(accountKey);
		likedDownload.adopt(accountKey);
	});

	$effect(() => {
		if (guestMode || !session.canMutate) return;
		void favorites.flush();
	});

	$effect(() => {
		if (guestMode) return;
		void favorites.likedRevision;
		void session.canMutate;
		void downloads.supported;
		void pwa.installed;
		likedDownload.schedule();
	});

	// A guest page is signed-out state for appearance: System mode with the
	// Mono pair, whatever account this browser last signed in to.
	$effect(() => {
		if (guestMode) theme.useSignedOut();
	});

	$effect(() => {
		if (guestMode) return;
		const key = session.accountKey;
		const canSync = session.canMutate;
		const signedOut = session.status === 'signed_out';
		queueMicrotask(() => {
			if (key !== session.accountKey) return;
			// Signed out (the sign-in page, Quick Connect, an expired
			// session) always shows System+Mono, ignoring the last
			// account's cached mode/palettes. While auth is still loading
			// with no key yet, leave the first-paint cached appearance
			// alone so a returning account does not flash Mono.
			if (signedOut) theme.useSignedOut();
			else if (key) theme.useAccount(key);
			profile.useAccount(key);
			libraryRefresh.useAccount(key);
			if (canSync) {
				void theme.refreshPalettes();
				void profile.refresh();
			}
		});
	});

	// Devices ("Play on") lives for one signed-in account at a time. A guest
	// page never starts it, and sign-out clears it with the account.
	$effect(() => {
		if (guestMode) return;
		const key = session.accountKey;
		if (key && session.signedIn) {
			void devices.start(key);
		} else if (!key) {
			devices.stop();
		}
	});

	$effect(() => {
		if (guestMode) return;
		player.prepareUpcoming(
			player.queue[player.index + 1] ?? null,
			session.accountKey,
			player.playing && !player.buffering && !player.userPaused
		);
	});

	let memberCleanup: (() => void) | undefined;
	let memberStarted = false;

	// Member machinery starts for an ordinary member load, and also when a
	// signed-in member arrived through a public link (asMember). A guest page
	// never starts it: no session ask, no offline shell, no player to attach.
	function startMember(): void {
		if (memberStarted) return;
		memberStarted = true;
		const stopTabTitle = startTabTitle();
		pwa.init();
		if (audio) player.attach(audio);
		configureRadioAudio(audio ?? null, (mode) => player.acquireAudioLease(mode)?.release ?? false);
		bindStationDeviceOutput(audio);
		void session.ensure();
		void loadStationAvailability();

		const onVisibility = () => {
			if (document.visibilityState === 'visible') {
				void session.refresh(true).then(() => {
					void theme.refreshPalettes();
					void profile.refresh();
				});
				void player.flushHistory();
				void downloads.sync().then(() => downloads.resumeWaiting());
			} else {
				player.onPageHide();
				// A waiting update is applied now, while nobody is looking and
				// nothing is playing, downloading or in a Party room.
				pwa.applyUpdateWhenIdle({
					playing: player.playing || radio.player.playing,
					downloading: downloads.activeJobs.length > 0,
					inRoom: Boolean(partySession.room)
				});
			}
		};
		const onPageHide = () => player.onPageHide();
		const onFocus = () => {
			void theme.refreshPalettes();
			void profile.refresh();
		};
		const onOnline = () => {
			refresh();
			refreshPlaylistsOnReconnect();
			player.onResumeAudio();
			void player.flushHistory();
			void downloads.sync().then(() => downloads.resumeWaiting());
		};
		const stopListening = listenBroadcast((message) => {
			if (message.type === 'logout' || message.type === 'login') {
				clearPartyInvite();
				void session.refresh(true);
				return;
			}
			if (message.type === 'favorite-track') {
				if (message.accountKey === session.accountKey) {
					favorites.applyRemoteTrack(message.trackId, message.favorite);
				}
				return;
			}
			if (message.type === 'favorite-album') {
				if (message.accountKey === session.accountKey) {
					favorites.applyRemoteAlbum(message.albumId, message.favorite);
				}
				return;
			}
			if (message.type === 'queue') {
				// Another tab's queue is its own playback state; this tab's
				// player and Home hero already follow their own store. Home
				// re-reads its saved continue spot on the next visit, so a
				// queue write elsewhere must not refetch this page.
				return;
			}
			if (message.type === 'downloads') {
				void downloads.sync();
			}
			if (message.type === 'playlists') {
				if (message.accountKey === session.accountKey) {
					// The store refresh patches the sidebar in place. Only a
					// page that itself lists or shows playlists re-reads its
					// data in the background; no other view is disturbed.
					playlists.remoteChanged();
					const path = page.url.pathname;
					if (path === '/library/playlists' || path.startsWith('/playlist/')) {
						void invalidateAll();
					}
				}
				return;
			}
		});

		// Changes made on the account's other devices arrive live over the
		// devices stream and patch the matching store in place.
		devices.onAccountEvent = (event) => {
			if (event.kind === 'favorite-track') {
				if (event.trackId && typeof event.favorite === 'boolean') {
					favorites.applyRemoteTrack(event.trackId, event.favorite);
				}
			} else if (event.kind === 'favorite-album') {
				if (event.albumId && typeof event.favorite === 'boolean') {
					favorites.applyRemoteAlbum(event.albumId, event.favorite);
				}
			} else if (event.kind === 'playlists') {
				playlists.remoteChanged();
				const path = page.url.pathname;
				if (path === '/library/playlists' || path.startsWith('/playlist/')) {
					void invalidateAll();
				}
			} else if (event.kind === 'profile') {
				void profile.refresh();
			} else if (event.kind === 'appearance') {
				void theme.refreshPalettes();
			} else if (event.kind === 'library') {
				void libraryRefresh.refresh();
			} else if (event.kind === 'resync') {
				void profile.refresh();
				void theme.refreshPalettes();
				playlists.remoteChanged();
				void libraryRefresh.refresh();
			}
		};

		document.addEventListener('visibilitychange', onVisibility);
		window.addEventListener('pagehide', onPageHide);
		window.addEventListener('online', onOnline);
		window.addEventListener('focus', onFocus);
		// iOS Safari only applies :active to links and taps when a touch
		// listener exists; the listener is intentionally a no-op.
		const enablePressStates = () => {};
		document.addEventListener('touchstart', enablePressStates, { passive: true });
		memberCleanup = () => {
			memberStarted = false;
			stopTabTitle();
			devices.onAccountEvent = null;
			bindStationDeviceOutput(undefined);
			configureRadioAudio(null);
			player.detach();
			document.removeEventListener('visibilitychange', onVisibility);
			document.removeEventListener('touchstart', enablePressStates);
			window.removeEventListener('pagehide', onPageHide);
			window.removeEventListener('online', onOnline);
			window.removeEventListener('focus', onFocus);
			stopListening();
		};
	}

	onMount(() => {
		network.init();
		if (!startedAsGuest) startMember();
		return () => memberCleanup?.();
	});

	$effect(() => {
		if (partyGuest.asMember && !memberStarted) {
			// The <audio> element mounts with the member branch; let it bind.
			void tick().then(() => startMember());
		}
	});

	onDestroy(() => {
		if (routeTimer) clearTimeout(routeTimer);
	});

	// Opening or closing Now Playing is one short, soft transition: the page
	// fades and settles, and on a phone the mini-player cover grows into the big
	// cover (and back). It uses the browser's view transitions where they exist
	// and is skipped for reduced motion, data saver and low-power devices; the
	// navigation itself never waits on it.
	onNavigate((navigation) => {
		const start = (
			document as Document & {
				startViewTransition?: (update: () => Promise<void>) => { finished: Promise<void> };
			}
		).startViewTransition?.bind(document);
		if (!start || !navigation.from || !navigation.to) return;
		const opening = navigation.to.url.pathname === '/now-playing';
		const closing = navigation.from.url.pathname === '/now-playing';
		if (opening === closing) return;
		// Back or forward (a swipe gesture) brings its own animation, except for the close button.
		if (navigation.type === 'popstate' && !document.documentElement.dataset.npClose) return;
		const connection = (navigator as Navigator & { connection?: { saveData?: boolean } }).connection;
		const memory = (navigator as Navigator & { deviceMemory?: number }).deviceMemory;
		if (
			window.matchMedia('(prefers-reduced-motion: reduce)').matches ||
			connection?.saveData ||
			(memory !== undefined && memory <= 2) ||
			(navigator.hardwareConcurrency ?? 8) <= 2
		) {
			return;
		}
		const root = document.documentElement;
		root.dataset.vt = opening ? 'open' : 'close';
		return new Promise<void>((resolve) => {
			const transition = start(async () => {
				resolve();
				await navigation.complete;
			});
			void transition.finished.catch(() => undefined).finally(() => delete root.dataset.vt);
		});
	});

	afterNavigate(({ from, to }) => {
		cancelCatalogRetries();
		if (!from || !to) return;
		if (from.url.pathname === to.url.pathname) return;
		if (from.url.pathname === '/setup') clearPartyInvite();
		routeEnter = false;
		requestAnimationFrame(() => {
			routeEnter = true;
			if (routeTimer) clearTimeout(routeTimer);
			routeTimer = setTimeout(() => {
				routeEnter = false;
				routeTimer = null;
			}, 200);
			const heading = document.querySelector<HTMLElement>('#main-content h1');
			if (heading) {
				heading.setAttribute('tabindex', '-1');
				heading.focus({ preventScroll: true });
			} else {
				document.getElementById('main-content')?.focus({ preventScroll: true });
			}
		});
	});

	function refresh(): void {
		cancelCatalogRetries();
		resetCatalogNavigationCache();
		void session.refresh(true).then(() => invalidateAll());
	}

	function reserveStatus(node: HTMLElement) {
		if (typeof ResizeObserver === 'undefined') return;
		const root = document.documentElement;
		const observer = new ResizeObserver(([entry]) => {
			const height = entry ? Math.ceil(entry.contentRect.height) : 0;
			root.style.setProperty(
				'--transport-alert-reserve',
				height > 0 ? `${height + 8}px` : '0px'
			);
		});
		observer.observe(node);
		return {
			destroy() {
				observer.disconnect();
				root.style.removeProperty('--transport-alert-reserve');
			}
		};
	}
</script>

<svelte:head>
	<title>Buzz</title>
	<meta name="description" content="Your personal music library." />
	<meta name="apple-mobile-web-app-capable" content="yes" />
</svelte:head>

<a class="skip-link" href="#main-content">Skip to content</a>

{#if guestMode}
	<main id="main-content" class="guest-shell" tabindex="-1">
		<div class="page-frame">{@render children()}</div>
	</main>
{:else}
	{#if showPlayer}
	<AppNav />
	{/if}

	<!-- The auth shell (centered, full width) and the app shell (inset by the nav)
		are different layouts. Keying on `showPlayer` gives each its own <main>, so
		the sign-in → Home handoff swaps boxes instead of moving one, which a slow
		projection build would otherwise turn into a page-wide layout shift. -->
	{#key showPlayer || isRadio}
		<main
			id="main-content"
			class:auth-shell={!showPlayer && !isRadio}
			class:guest-shell={!showPlayer && isRadio}
			class:public-station={!showPlayer && isRadio && stationAvailability.public}
			tabindex="-1"
		>
			{#if projectionPreparing}
				<p class="preparing-status" role="status">Preparing your music…</p>
			{/if}
			<div class="page-frame" class:route-enter={routeEnter}>
				{#if slowRouteKind}
					<RouteSkeleton kind={slowRouteKind} label="Loading…" />
				{:else if isSetup || showPlayer || isRadio}
					{@render children()}
				{:else}
					<RouteSkeleton kind="auth" label="Connecting to Jellyfin…" />
				{/if}
			</div>
		</main>
	{/key}

	{#if showPlayer && (offlineShown || (!isNowPlaying && player.error))}
		<div class="status-dock" use:reserveStatus>
			{#if offlineShown}
				<div class="offline-line" role="status">
					<span class="offline-copy" title={offlineTitle}>{offlineText}</span>
					<button type="button" onclick={refresh}>Retry</button>
					<button
						class="offline-close"
						type="button"
						aria-label="Dismiss"
						onclick={() => (offlineDismissed = true)}
					>
						<Icon name="close" size={16} />
					</button>
				</div>
			{/if}
			{#if !isNowPlaying && player.error}
				<PlaybackAlert />
			{/if}
		</div>
	{/if}

	{#if showPlayer}<PlayerBar />{/if}
	{#if showPlayer}
		<PlaylistPicker />
		<PlaylistDialogHost />
		<PlaylistToast />
		<DevicePicker />
	{/if}
	<PartyChip />

	<audio bind:this={audio} preload="none" playsinline aria-hidden="true" class="sr-only"></audio>
{/if}

<style>
	main {
		min-height: 100svh;
		min-height: 100dvh;
		padding: calc(var(--safe-top) + var(--space-5))
			max(var(--page-gutter), var(--safe-right))
			calc(
				var(--mini-player) + var(--tabs) + var(--safe-bottom) + var(--space-5) +
					var(--transport-alert-reserve, 0px) + var(--party-chip-reserve, 0px)
			)
			max(var(--page-gutter), var(--safe-left));
	}

	main:focus {
		outline: none;
	}

	/* Anchored near the top instead of centered: the sign-in form, its error,
	   Quick Connect and the "Preparing your music…" state all have different
	   heights, and centering would move the mark each time they swap. */
	main.auth-shell {
		display: grid;
		align-content: start;
		justify-items: center;
		margin-left: 0;
		padding: max(10svh, var(--space-6), var(--safe-top)) max(var(--page-gutter), var(--safe-right))
			max(var(--space-5), calc(var(--safe-bottom) + var(--transport-alert-reserve, 0px)))
			max(var(--page-gutter), var(--safe-left));
	}

	/* A guest has no navigation or player to clear, so the page keeps only the
	   safe areas and a calm top margin, like the sign-in screen. */
	main.guest-shell {
		margin-left: 0;
		padding: max(6svh, var(--space-6), var(--safe-top)) max(var(--page-gutter), var(--safe-right))
			calc(var(--safe-bottom) + var(--space-7)) max(var(--page-gutter), var(--safe-left));
	}

	/* Keep the standalone station's palette within the public Radio shell. */
	main.public-station {
		color-scheme: dark;
		--bg: #151a18;
		--ink: #f4f3ee;
		--muted: #b2b4af;
		--faint: #989d98;
		--surface: #252b28;
		--surface-hover: #343c37;
		--accent: #bce5cf;
		--accent-hover: #d9f2e4;
		--accent-ink: #142c20;
		color: var(--ink);
		background: var(--bg);
	}

	/* Fixed and pointer-transparent: the calm preparing notice must never
	   shift the page or block the route underneath. */
	.preparing-status {
		position: fixed;
		z-index: var(--layer-alert);
		top: calc(var(--safe-top) + var(--space-3));
		left: 50%;
		margin: 0;
		padding: var(--space-2) var(--space-4);
		border: 1px solid var(--line);
		border-radius: var(--radius-pill);
		background: var(--surface);
		color: var(--muted);
		font-size: 0.82rem;
		line-height: 1.3;
		text-align: center;
		transform: translateX(-50%);
		box-shadow: var(--shadow-1);
		pointer-events: none;
	}

	.page-frame {
		width: 100%;
		max-width: var(--frame);
		margin-inline: auto;
	}

	/* Connectivity and playback errors share one fixed status dock above the
	   player (see .status-dock). Going offline or reconnecting never takes a
	   layout row, so the page cannot shift; the dock's measured height is the
	   shared --transport-alert-reserve that toasts, the chip and the main
	   padding already read. */
	.offline-line {
		display: flex;
		flex-wrap: nowrap;
		align-items: center;
		gap: var(--space-1);
		width: 100%;
		min-height: var(--control);
		padding: 0 var(--space-1) 0 var(--space-4);
		border: 1px solid var(--line-strong);
		border-radius: var(--radius-md);
		background: var(--surface-raised);
		color: var(--muted);
		font-size: var(--text-meta);
		line-height: 1.3;
		box-shadow: var(--shadow-toast);
		pointer-events: auto;
	}

	/* The message wraps instead of truncating, so large text never turns
	   "Offline. Connect to play." into "Offli…". */
	.offline-copy {
		flex: 1 1 auto;
		min-width: 0;
		padding-block: var(--space-2);
		overflow-wrap: anywhere;
	}

	.offline-line button {
		display: inline-flex;
		align-items: center;
		justify-content: center;
		flex: none;
		min-height: var(--control);
		padding: 0 var(--space-3);
		border-radius: var(--radius-pill);
		color: var(--accent);
		font-size: var(--text-meta);
		font-weight: 650;
	}

	@media (hover: hover) and (pointer: fine) {
		.offline-line button:hover {
			background: var(--surface-hover);
			color: var(--ink);
		}
	}

	.offline-line .offline-close {
		width: var(--control);
		padding: 0;
		border-radius: 50%;
		color: var(--muted);
	}

	.offline-line button:active {
		background: var(--surface-hover);
		color: var(--ink);
	}

	.status-dock {
		position: fixed;
		z-index: var(--layer-alert);
		left: max(var(--space-3), var(--safe-left));
		right: max(var(--space-3), var(--safe-right));
		bottom: calc(
			var(--mini-player) + var(--tabs) + var(--safe-bottom) + var(--space-3) +
				var(--party-chip-reserve, 0px)
		);
		display: grid;
		grid-template-columns: minmax(0, 1fr);
		gap: var(--space-2);
		width: min(
			26rem,
			calc(100vw - max(var(--space-3), var(--safe-left)) - max(var(--space-3), var(--safe-right)))
		);
		margin-inline: auto;
		pointer-events: none;
	}

	.status-dock :global(.playback-alert) {
		pointer-events: auto;
	}

	@media (prefers-reduced-motion: no-preference) {
		.page-frame.route-enter {
			animation: page-enter var(--motion-route) var(--ease-out) both;
		}
	}

	@keyframes page-enter {
		from {
			transform: translateY(4px);
		}
		to {
			transform: translateY(0);
		}
	}

	@media (min-width: 600px) {
		main {
			margin-left: calc(var(--rail) + var(--safe-left));
			padding: calc(var(--safe-top) + var(--space-6)) max(var(--page-gutter), var(--safe-right))
				calc(
					var(--player-height) + var(--space-5) + var(--transport-alert-reserve, 0px) +
						var(--party-chip-reserve, 0px)
				)
				var(--page-gutter);
		}

		.status-dock {
			left: calc(var(--rail) + var(--safe-left) + var(--page-gutter));
			right: auto;
			bottom: calc(var(--player-height) + var(--space-3) + var(--party-chip-reserve, 0px));
			width: min(
				26rem,
				calc(
					100vw - calc(var(--rail) + var(--safe-left)) - var(--page-gutter) -
						max(var(--space-3), var(--safe-right))
				)
			);
		}
	}

	@media (min-width: 1024px) {
		main {
			margin-left: calc(var(--sidebar) + var(--safe-left));
			padding-top: calc(var(--safe-top) + var(--space-6));
		}

		:global(html.sidebar-collapsed) main {
			margin-left: calc(var(--rail) + var(--safe-left));
		}

		@media (prefers-reduced-motion: no-preference) {
			:global(html.sidebar-animating) main {
				transition: margin-left var(--motion-route) var(--ease-soft);
			}
		}

		.status-dock {
			left: calc(var(--sidebar) + var(--safe-left) + var(--page-gutter));
			bottom: calc(var(--player-height) + var(--space-3) + var(--party-chip-reserve, 0px));
			width: min(
				26rem,
				calc(
					100vw - calc(var(--sidebar) + var(--safe-left)) - var(--page-gutter) -
						max(var(--space-3), var(--safe-right))
				)
			);
		}

		:global(html.sidebar-collapsed) .status-dock {
			left: calc(var(--rail) + var(--safe-left) + var(--page-gutter));
			width: min(
				26rem,
				calc(
					100vw - calc(var(--rail) + var(--safe-left)) - var(--page-gutter) -
						max(var(--space-3), var(--safe-right))
				)
			);
		}
	}
</style>
