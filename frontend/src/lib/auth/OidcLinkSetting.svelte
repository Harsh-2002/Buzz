<script lang="ts">
	import { onMount, tick, untrack } from 'svelte';
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { ApiError, request } from '#lib/api/client.ts';
	import type { OidcLinkStatus } from '#lib/api/types.ts';
	import {
		oidcLinkErrorMessage,
		oidcLinkStartErrorMessage,
		oidcProviderLabel
	} from '#lib/auth/oidc.ts';
	import { session } from '#lib/state/session.svelte.ts';

	let link = $state<OidcLinkStatus | null>(null);
	let loading = $state(false);
	let loadError = $state('');
	let hidden = $state(false);
	let busy = $state<'link' | 'unlink' | null>(null);
	let confirming = $state(false);
	let notice = $state<{ tone: 'success' | 'error'; text: string } | null>(null);
	let confirmButton = $state<HTMLButtonElement | undefined>();

	const enabled = $derived(session.signedIn && session.oidc?.enabled === true);
	const activeAccountKey = $derived(
		session.signedIn && session.accountKey ? session.accountKey : null
	);
	const provider = $derived(
		oidcProviderLabel((link?.providerName || session.oidc?.providerName) ?? '')
	);

	let active: AbortController | null = null;

	onMount(() => {
		const url = new URL(window.location.href);
		const linked = url.searchParams.get('oidc');
		const code = url.searchParams.get('oidc_error');
		if (linked === 'linked') {
			notice = {
				tone: 'success',
				text: `${oidcProviderLabel(session.oidc?.providerName)} linked.`
			};
		} else if (code) {
			notice = { tone: 'error', text: oidcLinkErrorMessage(code) };
		}
		if (linked !== null || code !== null) {
			url.searchParams.delete('oidc');
			url.searchParams.delete('oidc_error');
			const cleaned = `${url.pathname}${url.search}${url.hash}`;
			void goto(cleaned, {
				state: page.state,
				shallow: true,
				replace: true,
				reset: false
			});
		}
	});

	async function loadStatus(): Promise<void> {
		if (!enabled) return;
		const accountKey = session.accountKey;
		active?.abort();
		const controller = new AbortController();
		active = controller;
		loading = true;
		loadError = '';
		hidden = false;
		try {
			const result = await request<OidcLinkStatus>('/auth/oidc/link', {
				signal: controller.signal
			});
			if (controller.signal.aborted || session.accountKey !== accountKey) return;
			if (!result || result.enabled === false) {
				hidden = true;
				link = null;
				return;
			}
			link = result;
		} catch (cause) {
			if (controller.signal.aborted || session.accountKey !== accountKey) return;
			if (cause instanceof ApiError && [401, 403, 404].includes(cause.status)) {
				hidden = true;
				link = null;
				return;
			}
			loadError =
				cause instanceof ApiError ? cause.message : "Couldn't load single sign-on status.";
		} finally {
			if (!controller.signal.aborted) loading = false;
		}
	}

	$effect(() => {
		const isEnabled = enabled;
		const accountKey = activeAccountKey;
		if (!isEnabled || !accountKey) {
			untrack(() => {
				hidden = true;
				link = null;
				loading = false;
				loadError = '';
				confirming = false;
				busy = null;
			});
			return;
		}
		untrack(() => {
			confirming = false;
			busy = null;
			void loadStatus();
		});
		return () => {
			active?.abort();
		};
	});

	async function startLink(): Promise<void> {
		if (busy) return;
		if (!session.csrf) {
			notice = { tone: 'error', text: 'Connect to link single sign-on.' };
			return;
		}
		busy = 'link';
		notice = null;
		try {
			const result = await request<{ url?: string }>('/auth/oidc/link/start', {
				method: 'POST',
				csrf: session.csrf
			});
			let target: URL | null = null;
			try {
				target = new URL(result?.url ?? '');
			} catch {
				target = null;
			}
			if (!target || (target.protocol !== 'https:' && target.protocol !== 'http:')) {
				notice = { tone: 'error', text: "The server didn't return a valid sign-in URL." };
				busy = null;
				return;
			}
			window.location.assign(result.url!);
		} catch (cause) {
			notice = { tone: 'error', text: oidcLinkStartErrorMessage(cause) };
			busy = null;
		}
	}

	async function askUnlink(): Promise<void> {
		if (busy) return;
		confirming = true;
		await tick();
		confirmButton?.focus();
	}

	async function unlink(): Promise<void> {
		if (busy) return;
		if (!session.csrf) {
			notice = { tone: 'error', text: 'Connect to change single sign-on linking.' };
			return;
		}
		busy = 'unlink';
		notice = null;
		try {
			await request<void>('/auth/oidc/link', {
				method: 'DELETE',
				csrf: session.csrf
			});
			if (link) link = { ...link, linked: false, email: '', linkedAt: null };
			confirming = false;
			notice = { tone: 'success', text: 'Single sign-on unlinked.' };
		} catch (cause) {
			notice = {
				tone: 'error',
				text: cause instanceof ApiError ? cause.message : "Couldn't unlink single sign-on."
			};
		} finally {
			busy = null;
		}
	}
</script>

{#if enabled && !hidden}
	<div class="oidc-link" id="account-sign-in">
		<h3>Single sign-on</h3>
		{#if loading && !link && !loadError}
			<p class="muted" aria-busy="true">Checking single sign-on…</p>
		{/if}
		{#if loadError}
			<p class="feedback error" role="alert">{loadError}</p>
			<div class="actions">
				<button
					class="button button--secondary"
					type="button"
					disabled={loading}
					onclick={() => void loadStatus()}
				>
					{loading ? 'Retrying…' : 'Retry'}
				</button>
			</div>
		{/if}
		{#if link}
			{#if link.linked}
				<p class="strong">Linked to {provider}</p>
				{#if link.email}<p class="muted">{link.email}</p>{/if}
			{:else}
				<p class="strong">Not linked</p>
			{/if}
			<p class="muted helper">
				Links this signed-in Jellyfin account to {provider}. Jellyfin Quick Connect must be enabled.
			</p>
		{/if}
		{#if notice}
			<p
				class="feedback"
				class:success={notice.tone === 'success'}
				class:error={notice.tone === 'error'}
				role={notice.tone === 'error' ? 'alert' : 'status'}
			>
				{notice.text}
			</p>
		{/if}
		{#if link}
			{#if confirming}
				<div
					class="confirm"
					role="group"
					aria-label={`Confirm unlinking ${provider}`}
				>
					<span>Unlink {provider} from this account?</span>
					<button
						bind:this={confirmButton}
						class="button button--danger"
						type="button"
						disabled={busy !== null}
						onclick={() => void unlink()}
					>
						{busy === 'unlink' ? 'Unlinking…' : 'Unlink'}
					</button>
					<button
						class="button button--quiet"
						type="button"
						disabled={busy !== null}
						onclick={() => (confirming = false)}
					>
						Cancel
					</button>
				</div>
			{:else}
				<div class="actions">
					<button
						class="button button--secondary"
						type="button"
						disabled={busy !== null}
						onclick={() => void startLink()}
					>
						{busy === 'link' ? 'Redirecting…' : link.linked ? 'Reconnect' : `Link ${provider}`}
					</button>
					{#if link.linked}
						<button
							class="button button--quiet"
							type="button"
							disabled={busy !== null}
							onclick={() => void askUnlink()}
						>
							Unlink
						</button>
					{/if}
				</div>
			{/if}
		{/if}
	</div>
{/if}

<style>
	.oidc-link {
		display: grid;
		gap: var(--space-3);
		min-width: 0;
		margin-top: var(--space-4);
		padding-top: var(--space-4);
		border-top: 1px solid var(--line);
	}

	h3 {
		font-size: var(--text-body);
		font-weight: 650;
		line-height: 1.3;
	}

	.muted {
		max-width: 36rem;
		color: var(--muted);
		font-size: var(--text-meta);
		line-height: 1.45;
		margin: 0;
	}

	.strong {
		color: var(--ink);
		font-size: var(--text-body);
		font-weight: 650;
		line-height: 1.35;
		margin: 0;
		overflow-wrap: anywhere;
	}

	.helper {
		font-size: var(--text-meta);
		line-height: 1.45;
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

	.confirm {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: var(--space-2);
		font-size: var(--text-meta);
	}
</style>
