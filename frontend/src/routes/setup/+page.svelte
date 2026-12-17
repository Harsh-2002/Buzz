<script lang="ts">
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { onDestroy, onMount, tick } from 'svelte';
	import { ApiError } from '#lib/api/client.ts';
	import { oidcLoginErrorMessage, oidcProviderLabel, oidcStartUrl } from '#lib/auth/oidc.ts';
	import AppLogo from '#lib/components/AppLogo.svelte';
	import Icon from '#lib/components/Icon.svelte';
	import type { QuickConnectStart, QuickConnectStatus } from '#lib/api/types.ts';
	import { broadcast } from '#lib/state/broadcast.ts';
	import { takePartyInvite } from '#lib/state/pending-party-invite.ts';
	import { session } from '#lib/state/session.svelte.ts';

	type Mode = 'password' | 'quick';

	let mode = $state<Mode>('password');
	let username = $state('');
	let password = $state('');
	let showPassword = $state(false);
	let busy = $state(false);
	let ready = $state(false);
	let error = $state<string | null>(null);
	let flow = $state<QuickConnectStart | null>(null);
	let quickState = $state<QuickConnectStatus['state'] | 'starting' | null>(null);
	let finishing = $state(false);
	let signedInHere = $state<string | null>(null);
	let redirecting = false;
	let pollTimer: ReturnType<typeof setInterval> | undefined;
	let setupFocusTimer: ReturnType<typeof setTimeout> | undefined;
	let setupFocusCleanup: (() => void) | undefined;
	let signedIn = $derived(session.signedIn);
	let setupEl = $state<HTMLElement | undefined>();
	let h1El = $state<HTMLHeadingElement | undefined>();
	let usernameEl = $state<HTMLInputElement | undefined>();
	let passwordEl = $state<HTMLInputElement | undefined>();
	let alertEl = $state<HTMLElement | undefined>();
	let qcHeadingEl = $state<HTMLHeadingElement | undefined>();
	// On a short phone the form is taller than the screen and the browser has
	// scrolled it to the focused field. "Preparing" is much shorter, so the
	// document would clamp its scroll and the mark would jump. Hold the form's
	// height through the swap so nothing under the viewport moves.
	let heldHeight = $state<number | null>(null);
	let jellyfinWebUrl = $derived(session.auth?.jellyfinWebUrl);
	let quickEnabled = $derived(session.auth?.quickConnectEnabled !== false);
	let oidc = $derived(session.oidc);
	let oidcEnabled = $derived(oidc?.enabled === true);
	let oidcProvider = $derived(oidcProviderLabel(oidc?.providerName));
	let destination = $derived(page.url.searchParams.get('from') === 'radio' ? '/radio' : '/');
	// Quick Connect needs a second, already signed-in Jellyfin client, so it is
	// a quiet secondary action. When the server has it off, the secondary is
	// only kept for the Jellyfin Web (Pocket ID / SSO) bootstrap path.
	let showQuickSecondary = $derived(quickEnabled || Boolean(jellyfinWebUrl));

	onMount(() => {
		ready = true;
		const code = page.url.searchParams.get('oidc_error');
		if (code) {
			error = oidcLoginErrorMessage(code);
			void focusAlert();
			// The shell focuses the page heading after a route settles; keep the
			// callback error as the initial focus target once that has happened.
			const reclaimAlertFocus = () => {
				const active = document.activeElement;
				if (
					!signedIn &&
					!busy &&
					mode === 'password' &&
					error &&
					alertEl &&
					(!active ||
						active === document.body ||
						active.tagName === 'H1' ||
						active.id === 'main-content')
				) {
					alertEl.setAttribute('tabindex', '-1');
					alertEl.focus({ preventScroll: true });
				}
			};
			const onShellFocus = (event: FocusEvent) => {
				const target = event.target as HTMLElement | null;
				if (target === alertEl) return;
				if (
					target &&
					(target.tagName === 'H1' ||
						target.id === 'main-content' ||
						target === document.body)
				) {
					reclaimAlertFocus();
				}
			};
			document.addEventListener('focusin', onShellFocus);
			setupFocusCleanup = () => document.removeEventListener('focusin', onShellFocus);
			requestAnimationFrame(() => requestAnimationFrame(reclaimAlertFocus));
			setupFocusTimer = setTimeout(() => {
				setupFocusTimer = undefined;
				reclaimAlertFocus();
				setupFocusCleanup?.();
				setupFocusCleanup = undefined;
			}, 150);
		}
	});

	// Before the DOM swaps the form for "Preparing", while it still has the
	// form's height.
	$effect.pre(() => {
		if (signedIn && heldHeight === null && setupEl) heldHeight = setupEl.offsetHeight;
	});

	onDestroy(() => {
		stopPolling();
		if (setupFocusTimer) clearTimeout(setupFocusTimer);
		setupFocusCleanup?.();
	});

	$effect(() => {
		// Let the local sign-in finish before choosing where to land. A session
		// observed from another tab must not pick up the pending invite.
		if (!signedIn || busy || finishing || redirecting) return;
		const invite = takePartyInvite();
		const signedInWithThisAccount = signedInHere !== null && signedInHere === session.accountKey;
		const destination = page.url.searchParams.get('from') === 'radio' ? '/radio' : '/';
		redirecting = true;
		void goto((signedInWithThisAccount ? invite : null) ?? destination, { replace: true });
	});

	function stopPolling(): void {
		if (pollTimer) clearInterval(pollTimer);
		pollTimer = undefined;
	}

	async function focusAlert(): Promise<void> {
		await tick();
		if (!alertEl) return;
		alertEl.setAttribute('tabindex', '-1');
		alertEl.focus({ preventScroll: true });
	}

	function startOidc(): void {
		window.location.assign(oidcStartUrl(destination));
	}

	async function submitPassword(event: SubmitEvent): Promise<void> {
		event.preventDefault();
		if (busy) return;
		// Custom inline validation (the form is novalidate): no native bubble,
		// and focus moves to the field that needs attention.
		if (!username.trim()) {
			error = 'Enter your username.';
			await tick();
			usernameEl?.focus();
			return;
		}
		if (!password) {
			error = 'Enter your password.';
			await tick();
			passwordEl?.focus();
			return;
		}
		busy = true;
		error = null;
		try {
			await session.login(username.trim(), password);
			password = '';
			finishSignIn();
		} catch (cause) {
			error = loginMessage(cause);
		} finally {
			busy = false;
		}
		// The disabled submit button dropped focus while busy; land on the
		// alert slot instead of <body> so the failure is found and announced.
		if (error) await focusAlert();
	}

	async function startQuickConnect(): Promise<void> {
		if (busy) return;
		busy = true;
		error = null;
		stopPolling();
		quickState = 'starting';
		try {
			flow = await session.startQuickConnect();
			quickState = 'pending';
			pollTimer = setInterval(() => void pollQuick(), 2000);
			await pollQuick();
		} catch (cause) {
			flow = null;
			quickState = null;
			error = loginMessage(cause);
		} finally {
			busy = false;
		}
		if (error && mode === 'quick') await focusAlert();
	}

	async function pollQuick(): Promise<void> {
		if (!flow || finishing) return;
		try {
			const status = await session.quickConnectStatus(flow.flowId);
			quickState = status.state;
			if (status.state === 'authorized') {
				stopPolling();
				await completeQuickConnect(flow);
			} else if (status.state === 'expired' || status.state === 'disabled') {
				stopPolling();
				// Expiry is carried by the card status plus the restart button;
				// a second alert line would only repeat it.
				error = status.state === 'expired' ? null : 'Quick Connect is off on this server.';
			}
		} catch (cause) {
			if (cause instanceof ApiError && cause.status === 404) {
				stopPolling();
				quickState = 'expired';
				error = null;
			}
		}
	}

	async function completeQuickConnect(current: QuickConnectStart): Promise<void> {
		if (finishing) return;
		finishing = true;
		error = null;
		try {
			try {
				await session.completeQuickConnect(current.flowId);
			} catch (cause) {
				const transport =
					!(cause instanceof ApiError) ||
					cause.status === 0 ||
					cause.status === 502 ||
					cause.status === 503 ||
					cause.status === 504;
				if (!transport) throw cause;
				await session.refresh(true);
				if (session.signedIn) return finishSignIn();
				await session.completeQuickConnect(current.flowId);
			}
			await session.refresh(true);
			if (session.signedIn) {
				finishSignIn();
				return;
			}
			await session.completeQuickConnect(current.flowId);
			await session.refresh(true);
			if (session.signedIn) finishSignIn();
			else error = 'Sign-in did not complete. Start a new code.';
		} catch (cause) {
			error = loginMessage(cause);
			if (cause instanceof ApiError && [403, 404, 409, 410].includes(cause.status)) {
				flow = null;
				quickState = null;
			}
		} finally {
			finishing = false;
		}
		if (error && mode === 'quick') await focusAlert();
	}

	function finishSignIn(): void {
		signedInHere = session.accountKey;
		broadcast({ type: 'login', accountKey: session.accountKey ?? '' });
	}

	function cancelQuick(): void {
		stopPolling();
		flow = null;
		quickState = null;
		error = null;
	}

	async function openQuick(): Promise<void> {
		mode = 'quick';
		error = null;
		await tick();
		if (qcHeadingEl) {
			qcHeadingEl.setAttribute('tabindex', '-1');
			qcHeadingEl.focus({ preventScroll: true });
		}
		void startQuickConnect();
	}

	async function backToPassword(): Promise<void> {
		cancelQuick();
		mode = 'password';
		await tick();
		if (h1El) {
			h1El.setAttribute('tabindex', '-1');
			h1El.focus({ preventScroll: true });
		}
	}

	function restartQuick(): void {
		flow = null;
		quickState = null;
		error = null;
		void startQuickConnect();
	}

	function loginMessage(cause: unknown): string {
		if (cause instanceof ApiError) {
			if (cause.status === 401) return 'Check your username and password.';
			if (cause.status === 429) return 'Too many attempts. Wait a moment and try again.';
			if (cause.status === 409 && cause.code === 'quick_connect_disabled') {
				return 'Quick Connect is off on this server.';
			}
			if (cause.status === 0 || cause.status >= 500) return "Can't reach your server.";
			return cause.message;
		}
		return "Can't reach your server.";
	}
</script>

<svelte:head>
	<title>Sign in · Buzz</title>
</svelte:head>

<div
	class="setup"
	bind:this={setupEl}
	style:min-height={heldHeight === null ? undefined : `${heldHeight}px`}
>
	<div class="intro">
		<span class="music-mark" data-signin-mark aria-hidden="true"><AppLogo size={56} /></span>
		<h1 bind:this={h1El}>{signedIn ? 'Preparing your music…' : 'Sign in with Jellyfin'}</h1>
		{#if !signedIn && mode === 'password'}
			<p>Use the account you use in Jellyfin.</p>
		{/if}
	</div>

	{#if !signedIn}
		{#if mode === 'password'}
			{#if oidcEnabled}
				<div class="oidc">
					<button
						class="button button--primary submit"
						type="button"
						disabled={!ready}
						onclick={startOidc}
					>
						Sign in with {oidcProvider}
					</button>
					<div class="divider" aria-hidden="true"><span>or</span></div>
				</div>
			{/if}
			<form class="form" novalidate onsubmit={submitPassword}>
				<label class="field">
					<span>Username</span>
					<input
						bind:this={usernameEl}
						bind:value={username}
						name="username"
						autocomplete="username"
						autocapitalize="none"
						spellcheck="false"
						required
						disabled={busy || !ready}
					/>
				</label>
				<div class="field">
					<label for="setup-password"><span>Password</span></label>
					<span class="password-wrap">
						<input
							id="setup-password"
							bind:this={passwordEl}
							bind:value={password}
							name="password"
							type={showPassword ? 'text' : 'password'}
							autocomplete="current-password"
							autocapitalize="none"
							spellcheck="false"
							required
							disabled={busy || !ready}
						/>
						<button
							type="button"
							class="password-toggle"
							aria-pressed={showPassword}
							aria-label={showPassword ? 'Hide' : 'Show'}
							disabled={busy || !ready}
							onclick={() => (showPassword = !showPassword)}
						>
							<Icon name={showPassword ? 'eye-off' : 'eye'} size={20} />
						</button>
					</span>
				</div>

				<button class="button button--primary submit" type="submit" disabled={busy || !ready}>
					{busy ? 'Signing in…' : 'Sign in'}
				</button>
				<div class="alert-slot" bind:this={alertEl} aria-live="polite">
					{#if error}<p class="error" role="alert">{error}</p>{/if}
				</div>
			</form>

			{#if showQuickSecondary}
				<div class="secondary">
					<div class="divider" aria-hidden="true"><span>or</span></div>
					{#if quickEnabled}
						<button
							class="button button--secondary submit"
							type="button"
							disabled={!ready}
							onclick={() => void openQuick()}
						>
							Use Quick Connect
						</button>
					{:else}
						<a
							class="button button--secondary submit"
							href={jellyfinWebUrl}
							target="_blank"
							rel="noopener noreferrer">Open Jellyfin Web</a
						>
					{/if}
				</div>
			{/if}
		{:else}
			<div class="quick">
				<button
					class="button button--quiet back"
					type="button"
					onclick={() => void backToPassword()}
				>
					<Icon name="chevron-left" size={18} />Back
				</button>
				<h2 bind:this={qcHeadingEl}>Sign in with Quick Connect</h2>
				<p class="muted">
					Approve this code in a Jellyfin app you’re already signed in to.
				</p>
				{#if !flow}
					<button
						class="button button--primary submit"
						type="button"
						disabled={busy || !quickEnabled}
						onclick={startQuickConnect}
					>
						{busy ? 'Starting…' : error ? 'Try again' : 'Get a code'}
					</button>
				{:else}
					<div class="code-card" aria-live="polite">
						<span class="code-label">Enter this code in Jellyfin</span>
						<span class="code">{flow.code}</span>
						<span class="status">
							{quickState === 'authorized'
								? 'Approved. Signing in…'
								: quickState === 'expired'
									? 'Code expired.'
									: 'Waiting for approval…'}
						</span>
					</div>
					<p class="muted expiry">Codes expire after 10 minutes.</p>
					{#if jellyfinWebUrl}
						<a
							class="button button--secondary submit"
							href={jellyfinWebUrl}
							target="_blank"
							rel="noopener noreferrer">Open Jellyfin Web</a
						>
					{/if}
					{#if quickState === 'expired'}
						<button class="button button--primary submit" type="button" onclick={restartQuick}>
							Get a new code
						</button>
					{/if}
				{/if}
				<div class="alert-slot" bind:this={alertEl} aria-live="polite">
					{#if error}<p class="error" role="alert">{error}</p>{/if}
				</div>
			</div>
		{/if}
	{/if}
</div>

<style>
	.setup {
		display: grid;
		align-content: start;
		gap: var(--space-5);
		width: min(100%, 26rem);
		margin-inline: auto;
		padding-block: var(--space-5);
	}

	/* On tall screens the mark starts nearer the installed-PWA splash tile
	   (centred at 44% of height), so the boot handoff glides a short distance
	   instead of crossing the screen. Short screens keep the compact top
	   anchor so the form stays reachable. */
	@media (min-height: 720px) {
		.setup {
			margin-top: calc(16svh - var(--space-5));
		}
	}

	.setup > * {
		min-width: 0;
	}

	/* One left-aligned header block on mobile and desktop alike: the mark,
	   the title and the subtitle share the column's left edge with the
	   field labels, while fields and buttons stay full width. Logical
	   properties keep the shared edge correct in RTL too. */
	.intro {
		display: grid;
		justify-items: start;
		gap: var(--space-3);
		text-align: start;
	}

	.quick h2,
	.quick > .muted {
		text-align: start;
	}

	.music-mark {
		display: grid;
		justify-self: start;
		margin-inline-start: 0;
		place-items: center;
		width: 56px;
		height: 56px;
		margin-bottom: var(--space-2);
	}

	h1 {
		font-size: var(--text-h1);
		line-height: 1.08;
		text-wrap: balance;
	}

	h1:focus,
	h2:focus {
		outline: none;
	}

	h2 {
		font-size: var(--text-h2);
		line-height: 1.2;
	}

	.intro p,
	.muted {
		color: var(--muted);
		font-size: var(--text-body);
		line-height: 1.55;
	}

	.form,
	.quick,
	.secondary,
	.oidc {
		display: grid;
		gap: var(--space-4);
	}

	.secondary {
		gap: var(--space-3);
	}

	.oidc .button {
		min-width: 0;
		overflow-wrap: anywhere;
	}

	.divider {
		display: flex;
		align-items: center;
		gap: var(--space-3);
		color: var(--faint);
		font-size: var(--text-meta);
		line-height: 1.2;
	}

	.divider::before,
	.divider::after {
		content: '';
		flex: 1;
		height: 1px;
		background: var(--line);
	}

	.back {
		justify-self: start;
		margin-inline-start: calc(var(--space-2) * -1);
	}

	.password-wrap {
		position: relative;
		display: block;
	}

	.password-toggle {
		position: absolute;
		inset-inline-end: 0;
		top: 50%;
		display: grid;
		place-items: center;
		min-width: var(--control);
		min-height: var(--control);
		border-radius: var(--radius-sm);
		color: var(--muted);
		transform: translateY(-50%);
	}

	.password-toggle:active:not(:disabled) {
		color: var(--ink);
	}

	.password-toggle:disabled {
		color: var(--faint);
	}

	/* Inputs stay at 16 px or more so a phone never zooms the page on focus,
	   and keep room around them when the keyboard scrolls them into view. */
	/* The password label is a sibling (for/id) so the toggle button is not
	   part of the input's label; it carries the same styles as .field > span. */
	.form :global(.field > label) {
		font-size: 0.82rem;
		font-weight: 600;
		color: var(--muted);
	}

	.form :global(.field input) {
		min-height: calc(var(--control) + var(--space-1));
		font-size: max(16px, 1rem);
		scroll-margin-block: var(--space-6);
	}

	.form :global(.password-wrap input) {
		padding-inline-end: calc(var(--control) + var(--space-2));
	}

	/* Autofill must not repaint the field WebKit-pale against --surface. */
	.form :global(.field input:-webkit-autofill) {
		-webkit-text-fill-color: var(--ink);
		caret-color: var(--ink);
		box-shadow: 0 0 0 1000px var(--surface) inset;
	}

	.submit {
		width: 100%;
		margin-top: var(--space-1);
	}

	/* Keep the error below Sign in, with room for two lines before Quick Connect. */
	.alert-slot {
		min-height: calc(0.875rem * 1.45 * 2);
		margin-top: calc(var(--space-2) - var(--space-4));
		margin-bottom: calc(var(--space-2) - var(--space-4));
	}

	.alert-slot:focus {
		outline: none;
	}

	.error {
		color: var(--danger);
		font-size: 0.875rem;
		line-height: 1.45;
	}

	.code-card {
		display: grid;
		gap: var(--space-2);
		padding: var(--card-pad);
		border: 1px solid var(--line);
		border-radius: var(--radius-lg);
		background: var(--surface);
		text-align: center;
	}

	.code-label {
		color: var(--muted);
		font-size: var(--text-meta);
	}

	.code {
		font-size: 2rem;
		font-weight: 740;
		letter-spacing: 0.16em;
		font-variant-numeric: tabular-nums;
	}

	.status {
		color: var(--faint);
		font-size: var(--text-meta);
	}

	.expiry {
		font-size: var(--text-meta);
		line-height: 1.4;
		text-align: center;
	}

	/* Short (keyboard-open) viewports: tighten the gaps so the focused field
	   and the Sign in button stay on screen together. Last in the sheet so
	   it wins over the base .form/.setup gaps above. */
	@media (max-height: 620px) {
		.setup {
			gap: var(--space-4);
			padding-block: var(--space-4);
		}

		.form,
		.quick,
		.oidc {
			gap: var(--space-3);
		}

		.alert-slot {
			margin-top: calc(var(--space-2) - var(--space-3));
			margin-bottom: calc(var(--space-2) - var(--space-3));
		}
	}
</style>
