<script lang="ts">
	import { untrack } from 'svelte';
	import { ApiError, request } from '#lib/api/client.ts';
	import type {
		OidcSettings as OidcSettingsData,
		OidcSettingsUpdate
	} from '#lib/api/types.ts';
	import { formatOidcList, parseOidcList } from '#lib/auth/oidc.ts';
	import Switch from '#lib/components/Switch.svelte';
	import { session } from '#lib/state/session.svelte.ts';

	type LoadState = 'hidden' | 'loading' | 'ready' | 'error';

	let loadState = $state<LoadState>('hidden');
	let loadError = $state('');
	let saving = $state(false);
	let saveStatus = $state<{ tone: 'success' | 'error'; text: string } | null>(null);
	let copied = $state('');

	let enabled = $state(false);
	let providerName = $state('');
	let issuerUrl = $state('');
	let clientId = $state('');
	let clientSecret = $state('');
	let clearSecret = $state(false);
	let clientSecretSet = $state(false);
	let scopes = $state('');
	let allowedEmailsText = $state('');
	let allowedGroupsText = $state('');
	let redirectUrl = $state('');
	let quickConnectEnabled = $state(true);
	let redirectInput = $state<HTMLInputElement | undefined>();

	let active: AbortController | null = null;

	const allowedEmails = $derived(parseOidcList(allowedEmailsText));
	const allowedGroups = $derived(parseOidcList(allowedGroupsText));
	const scopeTokens = $derived(scopes.split(/\s+/).filter(Boolean));

	const validationError = $derived.by(() => {
		if (!enabled) return '';
		if (!issuerUrl.trim()) return 'Enter the issuer URL.';
		if (!isHttpUrl(issuerUrl.trim())) return 'Enter a valid issuer URL.';
		if (!clientId.trim()) return 'Enter the client ID.';
		if (!scopeTokens.includes('openid')) return 'Scopes must include openid.';
		if (allowedEmails.length === 0 && allowedGroups.length === 0) {
			return 'Add at least one allowed email or group.';
		}
		return '';
	});

	const activeAccountKey = $derived(
		session.signedIn && session.accountKey ? session.accountKey : null
	);

	const canSave = $derived(
		validationError === '' && !saving && session.canMutate
	);

	function isHttpUrl(value: string): boolean {
		try {
			const url = new URL(value);
			return url.protocol === 'https:' || url.protocol === 'http:';
		} catch {
			return false;
		}
	}

	function isSettingsResponse(value: unknown): value is OidcSettingsData {
		if (!value || typeof value !== 'object') return false;
		const candidate = value as Record<string, unknown>;
		return typeof candidate.enabled === 'boolean' && typeof candidate.redirectUrl === 'string';
	}

	function applySettings(data: OidcSettingsData): void {
		enabled = data.enabled === true;
		providerName = typeof data.providerName === 'string' ? data.providerName : '';
		issuerUrl = typeof data.issuerUrl === 'string' ? data.issuerUrl : '';
		clientId = typeof data.clientId === 'string' ? data.clientId : '';
		clientSecretSet = data.clientSecretSet === true;
		scopes = typeof data.scopes === 'string' ? data.scopes : '';
		allowedEmailsText = formatOidcList(data.allowedEmails);
		allowedGroupsText = formatOidcList(data.allowedGroups);
		redirectUrl = typeof data.redirectUrl === 'string' ? data.redirectUrl : '';
		quickConnectEnabled = data.quickConnectEnabled !== false;
		clientSecret = '';
		clearSecret = false;
		copied = '';
	}

	async function loadSettings(): Promise<void> {
		if (!session.signedIn || !session.accountKey) {
			loadState = 'hidden';
			return;
		}
		const accountKey = session.accountKey;
		active?.abort();
		const controller = new AbortController();
		active = controller;
		loadState = 'loading';
		loadError = '';
		try {
			const data = await request<OidcSettingsData>('/auth/oidc/settings', {
				signal: controller.signal
			});
			if (controller.signal.aborted || session.accountKey !== accountKey) return;
			applySettings(data);
			saveStatus = null;
			loadState = 'ready';
		} catch (cause) {
			if (controller.signal.aborted || session.accountKey !== accountKey) return;
			if (cause instanceof ApiError && [401, 403, 404].includes(cause.status)) {
				loadState = 'hidden';
				return;
			}
			loadState = 'error';
			loadError =
				cause instanceof ApiError ? cause.message : "Couldn't load sign-in settings.";
		}
	}

	$effect(() => {
		const accountKey = activeAccountKey;
		if (!accountKey) {
			active?.abort();
			active = null;
			untrack(() => {
				loadState = 'hidden';
				loadError = '';
				saveStatus = null;
			});
			return;
		}
		untrack(() => {
			saveStatus = null;
			void loadSettings();
		});
		return () => {
			active?.abort();
			active = null;
		};
	});

	async function saveSettings(event: SubmitEvent): Promise<void> {
		event.preventDefault();
		if (saving || validationError || !session.canMutate) return;
		const emails = allowedEmails;
		const groups = allowedGroups;
		const secret = clientSecret;
		const shouldClear = clearSecret && secret === '';
		const payload: OidcSettingsUpdate = {
			enabled,
			providerName: providerName.trim(),
			issuerUrl: issuerUrl.trim(),
			clientId: clientId.trim(),
			scopes: scopes.trim(),
			allowedEmails: emails,
			allowedGroups: groups,
			clearClientSecret: shouldClear
		};
		if (secret !== '') payload.clientSecret = secret;
		saving = true;
		saveStatus = null;
		try {
			const response = await request<OidcSettingsData | undefined>('/auth/oidc/settings', {
				method: 'PUT',
				body: payload,
				csrf: session.csrf
			});
			const secretSet = secret !== '' ? true : shouldClear ? false : clientSecretSet;
			if (isSettingsResponse(response)) {
				applySettings(response);
			} else {
				providerName = payload.providerName;
				issuerUrl = payload.issuerUrl;
				clientId = payload.clientId;
				scopes = payload.scopes;
				allowedEmailsText = emails.join('\n');
				allowedGroupsText = groups.join('\n');
				clientSecret = '';
				clearSecret = false;
			}
			clientSecretSet = secretSet;
			// Keep the shared account state in sync so the Account section's
			// single sign-on link controls appear immediately after enabling.
			session.setOidc({ enabled, providerName: payload.providerName || 'SSO' });
			saveStatus = { tone: 'success', text: 'Sign-in settings saved.' };
		} catch (cause) {
			saveStatus = {
				tone: 'error',
				text: cause instanceof ApiError ? cause.message : "Couldn't save sign-in settings."
			};
		} finally {
			saving = false;
		}
	}

	function secretInput(): void {
		if (clientSecret !== '') clearSecret = false;
	}

	function clearChanged(): void {
		if (clearSecret) clientSecret = '';
	}

	async function copyRedirectUrl(): Promise<void> {
		copied = '';
		let ok = false;
		try {
			if (navigator.clipboard?.writeText) {
				await navigator.clipboard.writeText(redirectUrl);
				ok = true;
			}
		} catch {
			ok = false;
		}
		if (!ok) {
			try {
				redirectInput?.focus();
				redirectInput?.select();
				ok = typeof document.execCommand === 'function' && document.execCommand('copy');
			} catch {
				ok = false;
			}
		}
		copied = ok ? 'Copied.' : "Couldn't copy.";
	}
</script>

{#if loadState === 'ready' || loadState === 'error'}
	<section class="section oidc-settings" id="sign-in" aria-labelledby="sign-in-title">
		<h2 id="sign-in-title">Sign-in</h2>
		{#if loadState === 'error'}
			<p class="feedback error" role="alert">{loadError}</p>
			<div class="actions">
				<button
					class="button button--secondary"
					type="button"
					onclick={() => {
						saveStatus = null;
						void loadSettings();
					}}
				>
					Retry
				</button>
			</div>
		{:else}
			<form class="oidc-form" onsubmit={saveSettings} novalidate>
				<div class="switch-row">
					<label class="switch-label" for="oidc-enabled-switch" id="oidc-enabled-label">
						Enable single sign-on
					</label>
					<Switch
						id="oidc-enabled-switch"
						labelledby="oidc-enabled-label"
						describedby="oidc-enabled-help"
						checked={enabled}
						disabled={saving}
						onchange={(next) => (enabled = next)}
					/>
				</div>
				<p class="muted helper" id="oidc-enabled-help">
					Disabling turns off single sign-on sign-in without deleting existing account links.
				</p>

				{#if !quickConnectEnabled}
					<p class="warning">
						Jellyfin Quick Connect is off. Sign-in and account linking need Quick Connect enabled in
						Jellyfin.
					</p>
				{/if}

				<label class="field">
					<span>Provider name</span>
					<input
						name="providerName"
						type="text"
						bind:value={providerName}
						placeholder="SSO"
						autocomplete="off"
						disabled={saving}
						aria-describedby="oidc-provider-name-help"
					/>
				</label>
				<p class="muted helper" id="oidc-provider-name-help">
					Shown on the sign-in button, for example “Pocket ID”.
				</p>

				<label class="field">
					<span>Issuer URL</span>
					<input
						name="issuerUrl"
						type="url"
						bind:value={issuerUrl}
						placeholder="https://auth.example.com"
						autocomplete="off"
						spellcheck="false"
						disabled={saving}
					/>
				</label>

				<label class="field">
					<span>Client ID</span>
					<input
						name="clientId"
						type="text"
						bind:value={clientId}
						autocomplete="off"
						autocapitalize="none"
						spellcheck="false"
						disabled={saving}
					/>
				</label>

				<div class="field">
					<label for="oidc-client-secret">
						<span>Client secret</span>
					</label>
					<p class="secret-state" class:set={clientSecretSet && !clearSecret}>
						{clientSecretSet && !clearSecret ? 'Secret set' : clearSecret ? 'Secret will be cleared' : 'No secret stored'}
					</p>
					<input
						id="oidc-client-secret"
						name="clientSecret"
						type="password"
						bind:value={clientSecret}
						placeholder={clientSecretSet
							? 'Leave blank to keep the stored secret'
							: 'Enter the client secret'}
						autocomplete="new-password"
						autocapitalize="none"
						spellcheck="false"
						disabled={saving}
						aria-describedby="oidc-client-secret-help"
						oninput={secretInput}
					/>
					<p class="muted helper" id="oidc-client-secret-help">
						{#if clientSecret !== ''}
							New secret will replace the stored value when you save.
						{:else if clearSecret}
							The stored secret will be cleared when you save.
						{:else if clientSecretSet}
							Leave blank to keep the stored secret.
						{:else}
							No client secret is stored. Enter one if your provider requires it.
						{/if}
					</p>
					{#if clientSecretSet}
						<label class="check">
							<input
								type="checkbox"
								name="clearClientSecret"
								bind:checked={clearSecret}
								disabled={saving || clientSecret !== ''}
								onchange={clearChanged}
							/>
							<span>Clear stored secret</span>
						</label>
					{/if}
				</div>

				<label class="field">
					<span>Scopes</span>
					<input
						name="scopes"
						type="text"
						bind:value={scopes}
						placeholder="openid profile email groups"
						autocomplete="off"
						autocapitalize="none"
						spellcheck="false"
						disabled={saving}
						aria-describedby="oidc-scopes-help"
					/>
				</label>
				<p class="muted helper" id="oidc-scopes-help">
					Space-separated OIDC scopes. Include openid; add groups when allowing groups.
				</p>

				<label class="field">
					<span>Allowed emails</span>
					<textarea
						name="allowedEmails"
						rows="3"
						bind:value={allowedEmailsText}
						placeholder="owner@example.com"
						autocomplete="off"
						autocapitalize="none"
						spellcheck="false"
						disabled={saving}
					></textarea>
				</label>
				<p class="muted helper">One per line or comma-separated.</p>

				<label class="field">
					<span>Allowed groups</span>
					<textarea
						name="allowedGroups"
						rows="3"
						bind:value={allowedGroupsText}
						placeholder="administrators"
						autocomplete="off"
						autocapitalize="none"
						spellcheck="false"
						disabled={saving}
					></textarea>
				</label>
				<p class="muted helper">One per line or comma-separated.</p>

				<div class="field">
					<label for="oidc-redirect-url">
						<span>Callback URL</span>
					</label>
					<div class="copy-row">
						<input
							id="oidc-redirect-url"
							name="redirectUrl"
							type="text"
							readonly
							value={redirectUrl}
							bind:this={redirectInput}
							onfocus={(event) => event.currentTarget.select()}
						/>
						<button
							class="button button--secondary"
							type="button"
							onclick={() => void copyRedirectUrl()}
						>
							Copy
						</button>
					</div>
					<p class="muted helper" aria-live="polite">
						{copied || 'Register this exact callback URL with your provider.'}
					</p>
				</div>

				{#if validationError}
					<p class="validation" id="oidc-validation">{validationError}</p>
				{/if}

				<div class="actions">
					<button class="button button--primary" type="submit" disabled={!canSave}>
						{saving ? 'Saving…' : 'Save'}
					</button>
				</div>
				<p
					class="feedback"
					class:success={saveStatus?.tone === 'success'}
					class:error={saveStatus?.tone === 'error'}
					role={saveStatus?.tone === 'error' ? 'alert' : 'status'}
				>
					{saveStatus?.text ?? ''}
				</p>
			</form>
		{/if}
	</section>
{/if}

<style>
	.oidc-settings.oidc-settings {
		display: grid;
		gap: var(--space-4);
		grid-template-columns: minmax(0, 1fr);
		margin-top: 0;
		scroll-margin-top: calc(var(--safe-top) + var(--space-4));
	}

	@media (min-width: 1024px) {
		.oidc-settings.oidc-settings {
			break-inside: avoid;
			margin-bottom: var(--section-gap);
			padding: var(--card-pad);
			border: 1px solid var(--line);
			border-radius: var(--radius-lg);
		}
	}

	h2 {
		font-size: var(--text-h2);
		letter-spacing: -0.02em;
		line-height: 1.2;
	}

	.oidc-form {
		display: grid;
		gap: var(--space-4);
		min-width: 0;
	}

	.switch-row {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: var(--space-4);
		min-height: var(--control);
	}

	.switch-label {
		min-width: 0;
		font-size: var(--text-body);
		font-weight: 650;
		line-height: 1.35;
		cursor: pointer;
	}

	.muted {
		max-width: 36rem;
		margin: 0;
		color: var(--muted);
		font-size: var(--text-meta);
		line-height: 1.45;
	}

	.helper {
		margin-top: calc(var(--space-1) * -1);
	}

	.warning {
		margin: 0;
		padding: var(--space-3);
		border: 1px solid var(--line);
		border-radius: var(--radius-md);
		color: var(--muted);
		font-size: var(--text-meta);
		line-height: 1.45;
	}

	.field {
		min-width: 0;
	}

	.field > label,
	.field > span {
		color: var(--muted);
		font-size: 0.82rem;
		font-weight: 600;
	}

	.field input,
	.field textarea {
		font-size: max(16px, 1rem);
	}

	.field textarea {
		width: 100%;
		min-height: 5.5rem;
		padding: var(--space-3);
		border: 1px solid var(--line);
		border-radius: var(--radius-sm);
		background: var(--surface);
		color: var(--ink);
		line-height: 1.45;
		resize: vertical;
	}

	.field textarea::placeholder {
		color: var(--faint);
	}

	@media (hover: hover) and (pointer: fine) {
		.field textarea:hover {
			border-color: var(--line-strong);
		}
	}

	.field input:disabled,
	.field textarea:disabled {
		color: var(--muted);
		cursor: not-allowed;
	}

	.secret-state {
		justify-self: start;
		margin: 0;
		padding: 2px var(--space-2);
		border: 1px solid var(--line);
		border-radius: var(--radius-pill);
		color: var(--muted);
		font-size: var(--text-meta);
		line-height: 1.35;
	}

	.secret-state.set {
		border-color: var(--accent);
		color: var(--accent);
	}

	.check {
		display: flex;
		align-items: center;
		gap: var(--space-2);
		min-height: var(--control);
		color: var(--ink);
		font-size: var(--text-meta);
		line-height: 1.35;
		cursor: pointer;
	}

	.check input {
		width: 1.25rem;
		height: 1.25rem;
		accent-color: var(--accent);
	}

	.check:has(input:disabled) {
		color: var(--muted);
		cursor: default;
	}

	.copy-row {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: var(--space-2);
	}

	.copy-row input {
		flex: 1 1 12rem;
		min-width: 0;
	}

	.validation {
		margin: 0;
		color: var(--danger);
		font-size: var(--text-meta);
		line-height: 1.4;
	}

	.actions {
		display: flex;
		flex-wrap: wrap;
		gap: var(--control-gap);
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
</style>
