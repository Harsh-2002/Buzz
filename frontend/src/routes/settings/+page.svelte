<script lang="ts">
	import { goto } from '$app/navigation';
	import { onMount } from 'svelte';
	import Icon from '#lib/components/Icon.svelte';
	import Switch from '#lib/components/Switch.svelte';
	import OidcLinkSetting from '#lib/auth/OidcLinkSetting.svelte';
	import OidcSettings from '#lib/auth/OidcSettings.svelte';
	import RadioAccessSetting from '#lib/radio/RadioAccessSetting.svelte';
	import { likedDownload } from '#lib/state/liked-download.svelte.ts';
	import { purgeArt } from '#lib/art/cache.ts';
	import { purgeCatalog } from '#lib/cache/catalog.ts';
	import { downloads } from '#lib/downloads/manager.svelte.ts';
	import { broadcast } from '#lib/state/broadcast.ts';
	import {
		libraryRefresh,
		MAX_REFRESH_MINUTES,
		MIN_REFRESH_MINUTES,
		validRefreshMinutes
	} from '#lib/state/library-refresh.svelte.ts';
	import { network } from '#lib/state/network.svelte.ts';
	import { devices } from '#lib/devices/store.svelte.ts';
	import DeviceRow from '#lib/components/DeviceRow.svelte';
	import type { DeviceRow as DeviceRowData } from '#lib/devices/api.ts';
	import { player } from '#lib/state/player.svelte.ts';
	import { profile } from '#lib/state/profile.svelte.ts';
	import { MAX_PROFILE_NAME } from '#lib/state/profile-name.ts';
	import { pwa } from '#lib/state/pwa.svelte.ts';
	import { session } from '#lib/state/session.svelte.ts';
	import { THEME_OPTIONS, theme } from '#lib/state/theme.svelte.ts';
	import { PALETTES, PALETTE_NAMES } from '#lib/state/theme-palettes.ts';
	import { ICON_VERSION, ICON_VERSION_STORAGE_KEY } from '#lib/state/app-icon-spec.ts';

	const paletteSlots = ['day', 'night'] as const;

	type Feedback = { text: string; tone: 'info' | 'success' | 'error' };

	let busy = $state(false);
	let storage = $state<{ usage: number; quota: number } | null>(null);
	let persisted = $state<boolean | null>(null);
	// One-time-per-ICON_VERSION banner (iOS standalone only): an installed
	// launch image is captured at Add-to-Home-Screen time and cannot update
	// in place, so a new composition asks for a remove-and-re-add once.
	// Detected synchronously at init so the first settings paint already
	// includes it and nothing shifts when it appears or is dismissed.
	let iconBanner = $state((() => {
		try {
			const standalone =
				window.matchMedia('(display-mode: standalone)').matches ||
				(navigator as Navigator & { standalone?: boolean }).standalone === true;
			const ios =
				/iPad|iPhone|iPod/.test(navigator.userAgent) ||
				(navigator.platform === 'MacIntel' && navigator.maxTouchPoints > 1);
			return (
				standalone &&
				ios &&
				localStorage.getItem(ICON_VERSION_STORAGE_KEY) !== String(ICON_VERSION)
			);
		} catch {
			return false;
		}
	})());

	function dismissIconBanner(): void {
		try {
			localStorage.setItem(ICON_VERSION_STORAGE_KEY, String(ICON_VERSION));
		} catch {
			// Storage can be unavailable; the banner simply returns next visit.
		}
		iconBanner = false;
	}
	let storageFeedback = $state<Feedback | null>(null);
	let downloadsFeedback = $state<Feedback | null>(null);
	let deviceForgetId = $state<string | null>(null);
	let deviceFeedback = $state<Feedback | null>(null);

	async function forgetDevice(device: DeviceRowData): Promise<void> {
		const ok = await devices.forget(device.id);
		deviceForgetId = null;
		deviceFeedback = ok
			? { text: 'Device removed.', tone: 'success' }
			: { text: "Couldn't remove that device.", tone: 'error' };
	}


	// The profile name field. `draft` follows the saved name unless the person is
	// typing or a name was refused (their text stays so they can fix it).
	let draft = $state('');
	let editing = $state(false);
	let keepDraft = $state(false);

	$effect(() => {
		const saved = profile.displayName ?? '';
		if (!editing && !keepDraft) draft = saved;
	});

	let profileStatus = $derived.by((): Feedback | null => {
		if (profile.error) return { text: profile.error, tone: 'error' };
		if (!session.canMutate) return { text: 'Connect to change your profile name.', tone: 'info' };
		if (profile.status === 'saving') return { text: 'Saving…', tone: 'info' };
		if (profile.status === 'saved') return { text: 'Saved', tone: 'success' };
		return null;
	});

	async function commitProfileName(): Promise<void> {
		if (!session.canMutate) return;
		keepDraft = false;
		const saved = await profile.save(draft);
		// A refused name stays in the field with its message so it can be fixed.
		// A saved one shows in its stored (trimmed, normalised) form, and a save
		// that failed or conflicted rolls the field back to the saved name.
		keepDraft = !saved && profile.refused;
		// The field stays focused after Enter, so set it directly rather than
		// waiting for the effect that follows the saved name.
		if (saved || !profile.refused) draft = profile.displayName ?? '';
	}

	function submitProfileName(event: SubmitEvent): void {
		event.preventDefault();
		void commitProfileName();
	}

	function profileKeydown(event: KeyboardEvent): void {
		if (event.key !== 'Escape') return;
		event.preventDefault();
		keepDraft = false;
		profile.clearError();
		draft = profile.displayName ?? '';
	}

	async function clearProfileName(): Promise<void> {
		keepDraft = false;
		profile.clearError();
		draft = '';
		await profile.save('');
	}

	// Library refresh interval. `refreshDraft` follows the saved value unless
	// the person is typing or the value was refused (their text stays).
	let refreshDraft = $state(String(libraryRefresh.refreshMinutes));
	let refreshEditing = $state(false);
	let refreshKeep = $state(false);
	let cooling = $state(false);
	let coolTimer: ReturnType<typeof setTimeout> | null = null;

	$effect(() => {
		const saved = String(libraryRefresh.refreshMinutes);
		if (!refreshEditing && !refreshKeep) refreshDraft = saved;
	});

	$effect(() => {
		const until = libraryRefresh.cooldownUntil;
		if (coolTimer) clearTimeout(coolTimer);
		coolTimer = null;
		const wait = until - Date.now();
		cooling = wait > 0;
		if (cooling) {
			coolTimer = setTimeout(() => {
				coolTimer = null;
				cooling = false;
			}, wait);
		}
		return () => {
			if (coolTimer) clearTimeout(coolTimer);
		};
	});

	// Read the saved interval and refresh times once the account is known. The
	// layout binds the store to the account in a microtask; this one queues after it.
	$effect(() => {
		if (!session.canMutate || !session.accountKey) return;
		queueMicrotask(() => void libraryRefresh.refresh());
	});

	let refreshStatus = $derived.by((): Feedback | null => {
		if (libraryRefresh.error) return { text: libraryRefresh.error, tone: 'error' };
		if (!session.canMutate) return { text: 'Connect to change this setting.', tone: 'info' };
		if (libraryRefresh.status === 'saving') return { text: 'Saving…', tone: 'info' };
		if (libraryRefresh.status === 'saved') return { text: 'Saved', tone: 'success' };
		return null;
	});

	function parseMinutes(text: string): number {
		return /^\s*\d{1,5}\s*$/.test(text) ? Number(text) : Number.NaN;
	}

	async function commitRefreshMinutes(): Promise<void> {
		if (!session.canMutate) return;
		refreshKeep = false;
		const minutes = parseMinutes(refreshDraft);
		if (!validRefreshMinutes(minutes)) {
			libraryRefresh.error = `Use a whole number from ${MIN_REFRESH_MINUTES} to ${MAX_REFRESH_MINUTES}.`;
			refreshKeep = true;
			return;
		}
		const saved = await libraryRefresh.save(minutes);
		// Show the saved value: the stored form on success, the old one after a failed or conflicting save.
		refreshDraft = String(libraryRefresh.refreshMinutes);
	}

	function stepRefresh(delta: number): void {
		const current = parseMinutes(refreshDraft);
		const base = validRefreshMinutes(current) ? current : libraryRefresh.refreshMinutes;
		const next = Math.min(MAX_REFRESH_MINUTES, Math.max(MIN_REFRESH_MINUTES, base + delta));
		refreshDraft = String(next);
		refreshKeep = false;
		libraryRefresh.clearError();
		void libraryRefresh.save(next);
	}

	function submitRefresh(event: SubmitEvent): void {
		event.preventDefault();
		void commitRefreshMinutes();
	}

	function refreshKeydown(event: KeyboardEvent): void {
		if (event.key !== 'Escape') return;
		event.preventDefault();
		refreshKeep = false;
		libraryRefresh.clearError();
		refreshDraft = String(libraryRefresh.refreshMinutes);
	}

	const clock = new Intl.DateTimeFormat(undefined, { hour: 'numeric', minute: '2-digit' });
	const dayClock = new Intl.DateTimeFormat(undefined, {
		month: 'short',
		day: 'numeric',
		hour: 'numeric',
		minute: '2-digit'
	});

	/** "10:42" today, "Dec 9, 10:42" otherwise. */
	function whenText(iso: string | null): string {
		if (!iso) return '—';
		const date = new Date(iso);
		const today = new Date();
		return date.toDateString() === today.toDateString() ? clock.format(date) : dayClock.format(date);
	}

	onMount(() => {
		void loadStorage();
	});

	async function loadStorage(): Promise<void> {
		try {
			if (navigator.storage?.estimate) {
				const estimate = await navigator.storage.estimate();
				storage = { usage: estimate.usage ?? 0, quota: estimate.quota ?? 0 };
			}
			if (navigator.storage?.persisted) persisted = await navigator.storage.persisted();
		} catch {
			storage = null;
		}
	}

	async function requestPersistence(): Promise<void> {
		storageFeedback = null;
		try {
			if (!navigator.storage?.persist) {
				storageFeedback = {
					text: "Storage persistence isn't available in this browser.",
					tone: 'error'
				};
				return;
			}
			persisted = await navigator.storage.persist();
			await loadStorage();
			storageFeedback = {
				text: persisted ? 'Kept on this device.' : 'Best effort storage.',
				tone: persisted ? 'success' : 'info'
			};
		} catch {
			storageFeedback = { text: "Couldn't update storage settings.", tone: 'error' };
		}
	}

	async function clearCaches(): Promise<void> {
		storageFeedback = null;
		const accountKey = session.accountKey;
		try {
			await purgeCatalog(accountKey ?? '');
			await purgeArt(accountKey ?? undefined);
			await loadStorage();
			storageFeedback = { text: 'Saved library and artwork cleared.', tone: 'success' };
		} catch {
			storageFeedback = { text: "Couldn't clear saved library.", tone: 'error' };
		}
	}

	async function removeDownloads(): Promise<void> {
		const accountKey = session.accountKey;
		if (!accountKey) return;
		if (!window.confirm('Remove all downloaded audio and artwork for this account?')) return;
		downloadsFeedback = null;
		try {
			await downloads.purgeAccount(accountKey);
			broadcast({ type: 'downloads', accountKey });
			await loadStorage();
			downloadsFeedback = { text: 'Downloads removed.', tone: 'success' };
		} catch {
			downloadsFeedback = { text: "Couldn't remove downloads.", tone: 'error' };
		}
	}

	async function signOut(): Promise<void> {
		if (busy) return;
		busy = true;
		const accountKey = session.accountKey;
		try {
			await devices.releaseClaim();
			await player.stopAndClear();
			await session.logout();
			// Signed-out appearance is System+Mono, applied at once rather
			// than after the route change paints.
			theme.useSignedOut();
			if (accountKey) {
				await purgeCatalog(accountKey);
				await purgeArt(accountKey);
			}
			broadcast({ type: 'logout', accountKey });
			await goto('/setup');
		} finally {
			busy = false;
		}
	}

	function formatBytes(bytes: number): string {
		if (!bytes) return '0 MB';
		if (bytes < 1024 * 1024) return `${Math.round(bytes / 1024)} KB`;
		if (bytes < 1024 * 1024 * 1024) return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
		return `${(bytes / (1024 * 1024 * 1024)).toFixed(2)} GB`;
	}
</script>

<svelte:head>
	<title>Settings · Buzz</title>
</svelte:head>

<header class="page-header">
	<h1 class="page-header__title">Settings</h1>
</header>

<div class="sections">
	<section class="section" id="account" aria-labelledby="account-title">
		<h2 id="account-title">Account</h2>
		{#if session.signedIn}
			<div class="row">
				<div class="row-copy">
					<p class="strong one-line" title={profile.shownName}>{session.user ? profile.shownName : 'Signed in'}</p>
					{#if profile.displayName && session.user?.name}
						<p class="muted one-line" title={session.user.name}>Signed in as {session.user.name}</p>
					{/if}
					<p class="muted">
						{session.auth?.server?.name ?? 'Jellyfin'}
						{#if session.library?.name}· {session.library.name}{/if}
						{#if session.offline}· offline{/if}
					</p>
				</div>
				<button class="button button--secondary" type="button" disabled={busy} onclick={signOut}>
					{busy ? 'Signing out…' : 'Sign out'}
				</button>
			</div>

			<form class="profile" onsubmit={submitProfileName} novalidate>
				<div class="profile-control">
					<label class="field">
						<span>Profile name</span>
						<input
							name="profile-name"
							type="text"
							bind:value={draft}
							maxlength={MAX_PROFILE_NAME}
							placeholder={session.user?.name ?? ''}
							autocomplete="off"
							autocapitalize="words"
							spellcheck="false"
							enterkeyhint="done"
							disabled={!session.canMutate}
							aria-describedby="profile-help profile-status"
							aria-invalid={profile.error ? 'true' : undefined}
							onfocus={() => (editing = true)}
							onblur={() => {
								editing = false;
								void commitProfileName();
							}}
							oninput={() => {
								keepDraft = false;
								profile.clearError();
							}}
							onkeydown={profileKeydown}
						/>
					</label>
					<button
						class="button button--secondary"
						type="button"
						disabled={!session.canMutate || (!profile.displayName && draft.trim() === '')}
						onclick={() => void clearProfileName()}
					>
						Use sign-in name
					</button>
				</div>
				<p class="muted profile-help" id="profile-help">Shown in Buzz instead of your sign-in name.</p>
				<p
					class="feedback"
					id="profile-status"
					class:success={profileStatus?.tone === 'success'}
					class:error={profileStatus?.tone === 'error'}
					role={profileStatus?.tone === 'error' ? 'alert' : 'status'}
				>
					{profileStatus?.text ?? ''}
				</p>
			</form>
			<OidcLinkSetting />
		{:else if session.status === 'unavailable'}
			<div class="row">
				<div class="row-copy">
					<p class="strong">Can't reach your server</p>
					<p class="muted">{session.error ?? 'Check the connection and try again.'}</p>
				</div>
				<button
					class="button button--secondary"
					type="button"
					onclick={() => void session.refresh(true)}
				>
					Retry
				</button>
			</div>
		{:else}
			<div class="row">
				<div class="row-copy">
					<p class="strong">Not signed in</p>
					<p class="muted">Sign in to browse your library.</p>
				</div>
				<a class="button button--primary" href="/setup">Sign in</a>
			</div>
		{/if}
	</section>

	<OidcSettings />

	<section class="section" aria-labelledby="appearance-title">
		<h2 id="appearance-title">Appearance</h2>
		<p class="muted" id="appearance-copy">
			System follows this device’s light or dark setting.
		</p>
		<fieldset class="theme-choice" aria-describedby="appearance-copy">
			<legend class="sr-only">Theme</legend>
			{#each THEME_OPTIONS as option (option.value)}
				<label class:selected={theme.mode === option.value}>
					<input
						type="radio"
						name="theme"
						value={option.value}
						checked={theme.mode === option.value}
						onchange={() => void theme.setMode(option.value)}
					/>
					<span>{option.label}</span>
				</label>
			{/each}
		</fieldset>
		<div class="palette-pair" aria-busy={theme.savingPalette}>
			{#each paletteSlots as slot (slot)}
				<fieldset class="palette-picker" disabled={!session.canMutate}>
					<legend>{slot === 'day' ? 'Day palette' : 'Night palette'}</legend>
					<div class="palette-options">
						{#each PALETTE_NAMES as name (name)}
							{@const [canvas, ink, muted, , surface, , , accent, , accentInk] = PALETTES[name][slot]}
							<label class:selected={theme.palettes[slot] === name}>
								<input
									type="radio"
									name={`${slot}-palette`}
									value={name}
									checked={theme.palettes[slot] === name}
									onclick={(event) => { if (theme.savingPalette) event.preventDefault(); }}
									onchange={() => void theme.setPalette(slot, name)}
								/>
								<span
									class="palette-preview"
									aria-hidden="true"
									style:--palette-canvas={canvas}
									style:--palette-ink={ink}
									style:--palette-muted={muted}
									style:--palette-surface={surface}
									style:--palette-accent={accent}
									style:--palette-accent-ink={accentInk}
								>
									<span class="preview-track">
										<span class="preview-art"><Icon name="album" size={19} /></span>
										<span class="preview-meta"></span>
									</span>
									<span class="preview-player">
										<span class="preview-play"><Icon name="play" size={14} /></span>
										<span class="preview-progress"></span>
									</span>
								</span>
								{#if theme.palettes[slot] === name}
									<span class="palette-check" aria-hidden="true">
										<Icon name="check" size={16} />
									</span>
								{/if}
								<span class="palette-caption">{PALETTES[name].name}</span>
							</label>
						{/each}
					</div>
				</fieldset>
			{/each}
		</div>
		<p class="muted">The Home Screen icon uses the colours you pick when you add the app; on iPhone it is a dark tile with a light mark, so it stays legible in Dark, Tinted and Clear modes.</p>
		{#if iconBanner}
			<div class="icon-banner">
				<p>Remove and re-add the app to your Home Screen to drop its old launch screen.</p>
				<button class="button button--quiet" type="button" onclick={dismissIconBanner}>
					Dismiss
				</button>
			</div>
		{/if}
		<p class="muted palette-status" role="status">
			{theme.modeError ??
				theme.paletteError ??
				(theme.savingPalette
					? 'Saving palettes…'
					: theme.savingMode
						? 'Saving theme…'
						: !session.canMutate
							? 'Connect to change your palettes.'
							: 'Palettes sync across your devices.')}
		</p>
	</section>

	<section class="section" aria-labelledby="playback-title">
		<h2 id="playback-title">Playback</h2>
		<div class="switch-row">
			<label class="switch-label" for="autoplay-switch" id="autoplay-label">
				Keep playing similar tracks when the queue ends
			</label>
			<Switch
				id="autoplay-switch"
				labelledby="autoplay-label"
				checked={devices.remoteLive
					? (devices.playback?.autoplayContinuation ?? player.autoplayContinuation)
					: player.autoplayContinuation}
				onchange={(next) => player.setAutoplayContinuation(next)}
			/>
		</div>
		<p class="muted">
			Playback streams direct-play audio. When native playback isn't available, Jellyfin can
			serve a compatible MP3 stream; tracks Jellyfin can't convert show an error.
		</p>
		<RadioAccessSetting />
	</section>

	<section class="section" id="devices" aria-labelledby="devices-title">
		<h2 id="devices-title">Devices</h2>
		{#if devices.identityState === 'unsupported' || devices.identityState === 'unknown'}
			<p class="muted">Play on another device isn't available here.</p>
		{:else}
			{#if devices.devices.length > 1}
				<p class="muted">
					Opening Buzz on another device never takes over. Playing something else there does.
				</p>
			{/if}
			<ul class="device-rows">
				{#each devices.devices as device (device.id)}
					<li class="device-settings-item">
						<DeviceRow
							{device}
							playback={devices.playback}
							localState={device.thisDevice && device.isActivePlayer
								? { playing: player.playing, blocked: player.deviceIsBlocked }
								: null}
						>
							{#snippet actions()}
								{#if !device.thisDevice && device.id !== devices.deviceId}
									{#if deviceForgetId === device.id}
										<span class="forget-confirm">
											<span>Forget {device.name}?</span>
											<button
												class="button button--secondary"
												type="button"
												disabled={!session.canMutate}
												onclick={() => void forgetDevice(device)}
											>
												Forget
										</button>
										<button
												class="button button--quiet"
												type="button"
												onclick={() => (deviceForgetId = null)}
											>
												Cancel
										</button>
									</span>
									{:else}
										<button
											class="button button--quiet"
										type="button"
										disabled={!session.canMutate}
										onclick={() => (deviceForgetId = device.id)}
									>
										Forget
									</button>
									{/if}
								{/if}
							{/snippet}
						</DeviceRow>
					</li>
				{/each}
				{#if devices.selfRow}
					<li class="device-settings-item">
						<DeviceRow device={devices.selfRow} playback={devices.playback} />
					</li>
				{/if}
			</ul>
			{#if devices.identityState === 'retrying'}
				<p class="muted">This device is reconnecting — it will rejoin on its own.</p>
			{/if}
			<p
				class="feedback"
				class:success={deviceFeedback?.tone === 'success'}
				class:error={deviceFeedback?.tone === 'error'}
				role={deviceFeedback?.tone === 'error' ? 'alert' : 'status'}
			>
				{deviceFeedback?.text ?? devices.notice ?? ''}
			</p>
		{/if}
	</section>

	<section class="section" id="library" aria-labelledby="library-title">
		<h2 id="library-title">Library</h2>
		<form class="refresh" onsubmit={submitRefresh} novalidate>
			<div class="refresh-control">
				<label class="refresh-label" for="refresh-minutes" id="refresh-label">
					Refresh library from Jellyfin every
				</label>
				<div class="stepper">
					<button
						class="stepper__button"
						type="button"
						aria-label="One minute less"
						disabled={!session.canMutate || libraryRefresh.refreshMinutes <= MIN_REFRESH_MINUTES}
						onclick={() => stepRefresh(-1)}
					>
						<span aria-hidden="true">−</span>
					</button>
					<input
						id="refresh-minutes"
						name="refresh-minutes"
						type="text"
						inputmode="numeric"
						pattern="[0-9]*"
						maxlength="4"
						autocomplete="off"
						bind:value={refreshDraft}
						disabled={!session.canMutate}
						aria-describedby="refresh-unit refresh-help refresh-status"
						aria-invalid={libraryRefresh.error ? 'true' : undefined}
						onfocus={() => (refreshEditing = true)}
						onblur={() => {
							refreshEditing = false;
							void commitRefreshMinutes();
						}}
						oninput={() => {
							refreshKeep = false;
							libraryRefresh.clearError();
						}}
						onkeydown={refreshKeydown}
					/>
					<button
						class="stepper__button"
						type="button"
						aria-label="One minute more"
						disabled={!session.canMutate || libraryRefresh.refreshMinutes >= MAX_REFRESH_MINUTES}
						onclick={() => stepRefresh(1)}
					>
						<span aria-hidden="true">+</span>
					</button>
					<span class="refresh-unit" id="refresh-unit">
						{libraryRefresh.refreshMinutes === 1 ? 'minute' : 'minutes'}
					</span>
				</div>
			</div>
			<p class="muted refresh-help" id="refresh-help">
				Buzz reads from its own saved copy and asks Jellyfin no more often than this.
			</p>
			<p
				class="feedback"
				id="refresh-status"
				class:success={refreshStatus?.tone === 'success'}
				class:error={refreshStatus?.tone === 'error'}
				role={refreshStatus?.tone === 'error' ? 'alert' : 'status'}
			>
				{refreshStatus?.text ?? ''}
			</p>
		</form>
		<dl class="refresh-times" aria-busy={libraryRefresh.refreshing}>
			<div>
				<dt>Last refreshed</dt>
				<dd data-testid="last-refreshed">
					{#if libraryRefresh.lastRefreshedAt}
						<time datetime={libraryRefresh.lastRefreshedAt}>{whenText(libraryRefresh.lastRefreshedAt)}</time>
					{:else}
						—
					{/if}
				</dd>
			</div>
			<div>
				<dt>Next refresh</dt>
				<dd data-testid="next-refresh">
					{#if libraryRefresh.refreshing}
						Refreshing…
					{:else if libraryRefresh.nextRefreshAt}
						After <time datetime={libraryRefresh.nextRefreshAt}>{whenText(libraryRefresh.nextRefreshAt)}</time>
					{:else}
						—
					{/if}
				</dd>
			</div>
		</dl>
		<div class="action-group">
			<div class="actions">
				<button
					class="button button--secondary"
					type="button"
					disabled={!session.canMutate || libraryRefresh.refreshing || cooling}
					onclick={() => void libraryRefresh.refreshNow()}
				>
					<Icon name="refresh" size={18} />
					{libraryRefresh.refreshing ? 'Refreshing…' : 'Refresh now'}
				</button>
			</div>
			<p class="feedback" role="status">{libraryRefresh.refreshNotice ?? ''}</p>
		</div>
	</section>

	<!-- Only actionable controls live here: the install prompt when the browser
	     offers one, and the update reload. No explanatory copy when there is
	     nothing to press. -->
	{#if pwa.canInstall || pwa.updateReady}
		<section class="section" aria-labelledby="install-title">
			<h2 id="install-title">App</h2>
			<div class="actions">
				{#if pwa.canInstall && !pwa.installed}
					<button class="button button--secondary" type="button" onclick={() => void pwa.install()}>
						Install Buzz
					</button>
				{/if}
				{#if pwa.updateReady}
					<button class="button button--secondary" type="button" onclick={() => pwa.applyUpdate()}>
						Reload for update
					</button>
				{/if}
			</div>
		</section>
	{/if}

	<section class="section" aria-labelledby="offline-title">
		<h2 id="offline-title">Offline</h2>
		{#if storage}
			<p class="muted">
				{formatBytes(storage.usage)} used{storage.quota ? ` of ${formatBytes(storage.quota)}` : ''}.
				{#if persisted === true}Kept on this device.{:else if persisted === false}Best effort storage.{/if}
			</p>
		{/if}
		<div class="action-group">
			<div class="actions">
				<button class="button button--secondary" type="button" onclick={requestPersistence}>
					Request storage
				</button>
				<button class="button button--secondary" type="button" onclick={clearCaches}>
					Clear saved library
				</button>
			</div>
			<p
				class="feedback"
				class:success={storageFeedback?.tone === 'success'}
				class:error={storageFeedback?.tone === 'error'}
				role={storageFeedback?.tone === 'error' ? 'alert' : 'status'}
			>
				{storageFeedback?.text ?? ''}
			</p>
		</div>
		{#if !network.online || session.offline}
			<p class="muted">Connect to refresh. Likes you make now are sent when you're back online.</p>
		{/if}
	</section>

	<section class="section" aria-labelledby="downloads-title">
		<h2 id="downloads-title">Downloads</h2>
		{#if likedDownload.available}
			<div class="switch-row">
				<label class="switch-label" for="liked-download-switch" id="liked-download-label">
					Download Liked Songs automatically
				</label>
				<Switch
					id="liked-download-switch"
					labelledby="liked-download-label"
					checked={likedDownload.enabled}
					onchange={(next) => likedDownload.setEnabled(next)}
				/>
			</div>
			<p class="muted">Removing a like keeps the download.</p>
		{/if}
		<div class="action-group">
			<div class="actions">
				<a class="button button--secondary" href="/library/downloads">Open Downloads</a>
				{#if session.signedIn}
					<button class="button button--quiet" type="button" onclick={removeDownloads}>
						Remove downloads
					</button>
				{/if}
			</div>
			<p
				class="feedback"
				class:success={downloadsFeedback?.tone === 'success'}
				class:error={downloadsFeedback?.tone === 'error'}
				role={downloadsFeedback?.tone === 'error' ? 'alert' : 'status'}
			>
				{downloadsFeedback?.text ?? ''}
			</p>
		</div>
	</section>

	<section class="section" aria-labelledby="about-title">
		<h2 id="about-title">About</h2>
		<p class="muted">A personal player for your Jellyfin library.</p>
		<dl class="about-list">
			<div>
				<dt>Version</dt>
				<dd>{__APP_VERSION__}</dd>
			</div>
			{#if session.auth?.server}
				<div>
					<dt>Server</dt>
					<dd><bdi>{session.auth.server.name}</bdi> · Jellyfin {session.auth.server.version}</dd>
				</div>
			{/if}
		</dl>
		<p class="fine">
			<a href="https://jellyfin.org" rel="noreferrer">About Jellyfin</a>
		</p>
	</section>
</div>

<style>
	h1:focus {
		outline: none;
	}

	/* Phones and tablets: one column, as before. */
	.sections {
		display: grid;
		gap: max(var(--section-gap), var(--space-6));
		max-width: 48rem;
	}

	/* Spacing between sections comes from the grid gap, not `.section + .section`. */
	.sections > .section {
		margin-top: 0;
		/* A single track that may shrink: a long one-line name or large text can
		   never widen the section past the page. */
		grid-template-columns: minmax(0, 1fr);
		scroll-margin-top: calc(var(--safe-top) + var(--space-4));
	}

	/* A desktop window: the sections become quiet outlined cards in two
	   columns (three from 1760 px) that use the page's full width, so the right
	   gutter matches the left one. Columns, not grid rows, so a short card never
	   leaves a hole beside a tall one; each card is kept whole, and the DOM order
	   is the reading order down each column. The page frame (1920 px) caps the
	   width and centres it beyond that. */
	@media (min-width: 1024px) {
		.sections {
			display: block;
			column-count: 2;
			column-gap: var(--section-gap);
			max-width: none;
		}

		.sections > .section {
			break-inside: avoid;
			margin-bottom: var(--section-gap);
			padding: var(--card-pad);
			border: 1px solid var(--line);
			border-radius: var(--radius-lg);
		}

		/* Inside a card the rows drop their own frame so outlines do not nest. */
		.sections > .section > .row,
		.sections > .section > .switch-row {
			padding: 0;
			border: 0;
			border-radius: 0;
			background: transparent;
		}

		.sections > .section > .switch-row {
			min-height: var(--control);
		}
	}

	@media (min-width: 1760px) {
		.sections {
			column-count: 3;
		}
	}

	h2 {
		font-size: var(--text-h2);
		letter-spacing: -0.02em;
		line-height: 1.2;
	}

	.row {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		justify-content: space-between;
		gap: var(--space-3) var(--space-4);
		padding: var(--card-pad);
		border: 1px solid var(--line);
		border-radius: var(--radius-lg);
		background: var(--surface);
	}

	.row-copy {
		display: grid;
		flex: 1 1 12rem;
		gap: var(--space-1);
		min-width: 0;
	}

	/* A sign-in name can be a whole email address: one line with an ellipsis,
	   the full text in the title. */
	.one-line {
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.profile {
		display: grid;
		gap: var(--space-2);
		margin-top: var(--space-4);
	}

	.profile-control {
		display: flex;
		flex-wrap: wrap;
		align-items: flex-end;
		gap: var(--space-3);
	}

	.profile-control .field {
		flex: 1 1 14rem;
		min-width: 0;
	}

	/* 16 px keeps iOS from zooming into the field on focus. */
	.profile-control input {
		font-size: max(16px, 1rem);
	}

	.profile-control input:disabled {
		color: var(--muted);
		cursor: not-allowed;
	}

	.profile-help {
		font-size: var(--text-meta);
		line-height: 1.4;
	}

	/* ---- Library refresh interval ---- */
	.refresh {
		display: grid;
		gap: var(--space-2);
	}

	.refresh-control {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		justify-content: space-between;
		gap: var(--space-3) var(--space-4);
	}

	.refresh-label {
		flex: 1 1 14rem;
		min-width: 0;
		font-size: var(--text-body);
		line-height: 1.4;
	}

	.stepper {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: var(--space-2);
		max-width: 100%;
	}

	.stepper input {
		width: 4.5rem;
		min-width: 0;
		min-height: var(--control);
		padding: 0 var(--space-3);
		border: 1px solid var(--line);
		border-radius: var(--radius-sm);
		background: var(--surface);
		color: var(--ink);
		font-size: max(16px, 1rem);
		font-variant-numeric: tabular-nums;
		text-align: center;
	}

	@media (hover: hover) and (pointer: fine) {
		.stepper input:hover:enabled {
			border-color: var(--line-strong);
		}
	}

	.stepper input:disabled {
		color: var(--muted);
		cursor: not-allowed;
	}

	.stepper__button {
		display: grid;
		place-items: center;
		width: var(--control);
		height: var(--control);
		border: 1px solid var(--line);
		border-radius: var(--radius-sm);
		background: transparent;
		color: var(--ink);
		font-size: 1.25rem;
		line-height: 1;
		cursor: pointer;
	}

	@media (hover: hover) and (pointer: fine) {
		.stepper__button:hover:enabled {
			background: var(--surface-hover);
		}
	}

	.stepper__button:active:enabled {
		background: var(--surface-hover);
	}

	.stepper__button:disabled {
		color: var(--faint);
		cursor: not-allowed;
	}

	.refresh-unit {
		min-width: 0;
		color: var(--muted);
		font-size: var(--text-body);
	}

	.refresh-help {
		font-size: var(--text-meta);
		line-height: 1.4;
	}

	/* Two fixed lines: the times fill in without moving the page. */
	.refresh-times {
		display: grid;
		gap: var(--space-1);
		margin: 0;
		font-size: var(--text-body);
	}

	.refresh-times > div {
		display: flex;
		flex-wrap: wrap;
		gap: var(--space-1) var(--space-3);
		min-height: 1.55em;
	}

	.refresh-times dt {
		min-width: 7.5rem;
		color: var(--muted);
	}

	.refresh-times dd {
		margin: 0;
		font-variant-numeric: tabular-nums;
	}

	.refresh-times time {
		font-weight: 600;
	}

	.strong {
		font-size: var(--text-body);
		font-weight: 650;
		overflow-wrap: anywhere;
	}

	.muted {
		max-width: 36rem;
		color: var(--muted);
		font-size: var(--text-body);
		line-height: 1.55;
	}

	.switch-row {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: var(--space-4);
		min-height: var(--row-compact);
		padding: var(--row-pad-y) var(--card-pad);
		border: 1px solid var(--line);
		border-radius: var(--radius-lg);
		background: var(--surface);
	}

	.switch-label {
		font-size: var(--text-body);
		line-height: 1.4;
		cursor: pointer;
	}

	.theme-choice {
		display: grid;
		grid-template-columns: repeat(3, minmax(0, 1fr));
		gap: var(--space-1);
		width: 100%;
		margin: 0;
		padding: var(--space-1);
		border: 0;
		border-radius: var(--radius-lg);
		background: var(--surface);
	}

	.palette-pair {
		display: grid;
		grid-template-columns: repeat(auto-fit, minmax(min(100%, 18rem), 1fr));
		gap: var(--space-5);
		margin-top: var(--space-2);
	}

	.palette-picker {
		min-width: 0;
		border: 0;
		margin: 0;
		padding: 0;
	}

	.palette-picker legend {
		margin-bottom: var(--space-3);
		font-size: var(--text-body);
		font-weight: 650;
	}

	.palette-options {
		display: grid;
		grid-template-columns: repeat(2, minmax(0, 1fr));
		gap: var(--space-4) var(--space-3);
	}

	.palette-options label {
		position: relative;
		display: grid;
		align-content: start;
		gap: var(--space-2);
		min-width: 0;
		color: var(--muted);
		font-size: var(--text-meta);
		overflow-wrap: anywhere;
		cursor: pointer;
	}

	.palette-options label.selected {
		color: var(--ink);
		font-weight: 700;
	}

	@media (hover: hover) and (pointer: fine) {
		.palette-options label:hover:has(input:enabled) {
			color: var(--ink);
		}
	}

	.palette-options label:active:has(input:enabled) {
		color: var(--ink);
	}

	.palette-options input {
		position: absolute;
		inset: 0;
		width: 100%;
		height: 100%;
		margin: 0;
		opacity: 0;
		cursor: inherit;
	}

	.palette-preview {
		display: grid;
		overflow: hidden;
		border: 1px solid color-mix(in srgb, var(--palette-canvas) 85%, var(--palette-ink));
		border-radius: var(--radius-md);
		background: var(--palette-canvas);
	}

	/* A clear selected state: an accent ring around the preview plus a 24 px
	   check badge in its corner, not a small glyph beside the name. */
	.palette-options label.selected .palette-preview {
		outline: 2px solid var(--accent);
		outline-offset: 2px;
	}

	.palette-check {
		position: absolute;
		top: var(--space-2);
		right: var(--space-2);
		display: grid;
		place-items: center;
		width: 24px;
		height: 24px;
		border-radius: 50%;
		background: var(--accent);
		color: var(--accent-ink);
	}

	.preview-track,
	.preview-player {
		display: flex;
		align-items: center;
		gap: var(--space-2);
		padding: var(--space-3);
	}

	.preview-art,
	.preview-play {
		display: grid;
		flex: none;
		place-items: center;
	}

	.preview-art {
		width: 36px;
		height: 36px;
		border-radius: var(--radius-sm);
		background: color-mix(in srgb, var(--palette-surface) 78%, var(--palette-accent));
		color: var(--palette-ink);
	}

	.preview-meta {
		width: min(50%, 64px);
	}

	.preview-meta::before,
	.preview-meta::after {
		display: block;
		height: 4px;
		border-radius: 2px;
		content: '';
	}

	.preview-meta::before {
		background: var(--palette-ink);
	}

	.preview-meta::after {
		width: 62%;
		margin-top: var(--space-1);
		background: var(--palette-muted);
	}

	.preview-player {
		padding-block: var(--space-2);
		background: var(--palette-surface);
	}

	.preview-play {
		width: 20px;
		height: 20px;
		border-radius: 50%;
		background: var(--palette-accent);
		color: var(--palette-accent-ink);
	}

	.preview-progress {
		flex: 1;
		height: 3px;
		border-radius: 2px;
		background: color-mix(in srgb, var(--palette-surface) 76%, var(--palette-muted));
	}

	.preview-progress::before {
		display: block;
		width: 38%;
		height: 100%;
		border-radius: inherit;
		background: var(--palette-accent);
		content: '';
	}

	.palette-caption {
		padding-inline: var(--space-1);
	}

	.palette-picker:disabled label {
		cursor: default;
	}

	.palette-status {
		margin-top: var(--space-1);
	}

	.icon-banner {
		display: flex;
		align-items: center;
		gap: var(--space-3);
		padding: var(--space-3) var(--space-4);
		border: 1px solid var(--line);
		border-radius: var(--radius-md);
		background: var(--surface);
	}

	.icon-banner p {
		flex: 1;
		min-width: 0;
		margin: 0;
		color: var(--muted);
		font-size: var(--text-body);
		line-height: 1.45;
	}

	.theme-choice label {
		position: relative;
		display: flex;
		align-items: center;
		justify-content: center;
		min-width: 0;
		min-height: var(--control);
		padding: var(--space-1);
		border-radius: var(--radius-md);
		color: var(--muted);
		font-size: 0.92rem;
		font-weight: 620;
		text-align: center;
		overflow-wrap: anywhere;
		cursor: pointer;
	}

	@media (hover: hover) and (pointer: fine) {
		.theme-choice label:hover {
			color: var(--ink);
		}
	}

	.theme-choice label:active {
		color: var(--ink);
	}

	.theme-choice label.selected {
		background: var(--surface-raised);
		color: var(--ink);
		box-shadow: var(--shadow-1);
	}

	.theme-choice input {
		position: absolute;
		width: 1px;
		height: 1px;
		opacity: 0;
		pointer-events: none;
	}

	.theme-choice label:has(input:focus-visible) > span,
	.palette-options label:has(input:focus-visible) .palette-caption {
		text-decoration: underline;
		text-underline-offset: 0.18em;
	}

	@media (forced-colors: active) {
		.palette-preview {
			forced-color-adjust: none;
		}

		.theme-choice label.selected {
			background: Highlight;
			color: HighlightText;
		}
	}

	.device-rows {
		display: grid;
		gap: var(--space-1);
		margin: 0;
		padding: 0;
		list-style: none;
	}

	.device-settings-item {
		padding-block: var(--space-1);
		border-bottom: 1px solid var(--line);
	}

	.device-settings-item:last-child {
		border-bottom: 0;
	}

	.forget-confirm {
		display: inline-flex;
		flex-wrap: wrap;
		align-items: center;
		gap: var(--space-2);
		font-size: var(--text-meta);
	}

	.feedback {
		min-height: 1.35em;
		margin: 0;
		color: var(--muted);
		font-size: var(--text-meta);
		line-height: 1.35;
	}

	.feedback.success {
		color: var(--accent);
	}

	.feedback.error {
		color: var(--danger);
	}

	.actions {
		display: flex;
		flex-wrap: wrap;
		gap: var(--control-gap);
	}

	/* The feedback line keeps its height (no shift when a result arrives) and
	   sits close to the buttons it reports on. */
	.action-group {
		display: grid;
		gap: var(--space-2);
	}

	.about-list {
		display: grid;
		gap: var(--space-2);
		margin: 0;
	}

	.about-list > div {
		display: grid;
		grid-template-columns: minmax(5rem, auto) minmax(0, 1fr);
		gap: var(--space-4);
		font-size: var(--text-meta);
	}

	.about-list dt {
		color: var(--faint);
	}

	.about-list dd {
		margin: 0;
		color: var(--muted);
		overflow-wrap: anywhere;
	}

	.fine {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: var(--space-2);
		color: var(--faint);
		font-size: var(--text-meta);
	}

	.fine a {
		display: inline-flex;
		align-items: center;
		min-height: var(--control);
		color: var(--muted);
	}

	@media (hover: hover) and (pointer: fine) {
		.fine a:hover {
			color: var(--ink);
		}
	}

	.fine a:active {
		color: var(--ink);
	}

	@media (prefers-reduced-motion: no-preference) {
		.theme-choice label {
			transition:
				background-color var(--motion-feedback) var(--ease-soft),
				color var(--motion-feedback) var(--ease-soft);
		}
	}
</style>
