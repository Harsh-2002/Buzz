<script lang="ts">
	import { onMount, tick } from 'svelte';
	import QrCode from '#lib/components/QrCode.svelte';
	import Switch from '#lib/components/Switch.svelte';
	import { partySession } from '#lib/state/party-session.svelte.ts';
	import {
		isPublicRoom,
		timeLeftLabel,
		type PartyCapabilities,
		type PartySnapshot
	} from '#lib/state/party.ts';
	import PartyGuestLifetime from './PartyGuestLifetime.svelte';

	/**
	 * The host's link for people without an account. It is the same room
	 * with a different sign-in (a name given once, remembered on the
	 * device), never a different party. The link itself is shown once,
	 * right after it is made; afterwards the host sees only its status,
	 * and "New link" is the way to share it again. The secret lives in the
	 * session store's memory only.
	 */
	interface Props {
		room: PartySnapshot;
		caps: PartyCapabilities | null;
		canShare: boolean;
		/** Another action is in flight. */
		busy: boolean;
		/** Inside the Invite sheet: drop the section's own top rule and padding. */
		embedded?: boolean;
	}

	let { room, caps, canShare, busy, embedded = false }: Props = $props();

	// Used only if the capabilities request failed after the room was created.
	const FALLBACK: PartyCapabilities = {
		guestRooms: true,
		guestAudio: { host: true, room: true, service: false },
		maxGuests: 6,
		maxEntries: 500,
		minGuestLinkMinutes: 15,
		guestLinkMinutes: 120,
		maxGuestLinkMinutes: 240
	};

	type Mode = 'rotate' | 'enable' | 'disable';

	let mode = $state<Mode | null>(null);
	let minutes = $state(120);
	let acknowledged = $state(false);
	let now = $state(Date.now());
	let copied = $state('');
	let showGuestQr = $state(false);
	let linkField = $state<HTMLInputElement>();
	let copiedTimer: ReturnType<typeof setTimeout> | undefined;

	let limits = $derived(caps ?? FALLBACK);
	let meta = $derived(room.guest ?? null);
	let link = $derived(partySession.guestLink);
	let isPublic = $derived(isPublicRoom(room));
	let expiresAt = $derived(meta?.expiresAt ? Date.parse(meta.expiresAt) : 0);
	let expired = $derived(isPublic && expiresAt > 0 && expiresAt <= now);
	let writable = $derived(partySession.canWrite && !busy);
	let guestsPresent = $derived(
		meta ? meta.joined : room.members.filter((member) => member.kind === 'guest').length
	);
	let guestsMax = $derived(meta?.max ?? limits.maxGuests);
	let guestsLabel = $derived(
		isPublic ? `${guestsPresent} of ${guestsMax} ${guestsMax === 1 ? 'guest' : 'guests'}` : ''
	);

	onMount(() => {
		minutes = limits.guestLinkMinutes || 120;
		const timer = setInterval(() => (now = Date.now()), 15_000);
		return () => {
			clearInterval(timer);
			clearTimeout(copiedTimer);
		};
	});

	$effect(() => {
		// A new link replaces any form that was open for the old one.
		if (link) {
			mode = null;
			showGuestQr = false;
		}
	});

	async function focusSelector(selector: string): Promise<void> {
		await tick();
		document.querySelector<HTMLElement>(selector)?.focus({ preventScroll: true });
	}

	function open(next: Mode): void {
		minutes = limits.guestLinkMinutes || 120;
		acknowledged = false;
		mode = next;
		void focusSelector(next === 'disable' ? '[data-focus="guest-disable-confirm"]' : '[data-focus="guest-make"]');
	}

	async function close(): Promise<void> {
		const returnTo = mode === 'enable' ? 'guest-enable' : mode === 'disable' ? 'guest-disable' : 'guest-rotate';
		mode = null;
		await focusSelector(`[data-focus="${returnTo}"]`);
	}

	async function make(): Promise<void> {
		const ok =
			mode === 'enable'
				? await partySession.makePublic(minutes)
				: await partySession.rotateGuestLink(minutes);
		if (!ok) return;
		mode = null;
		await focusSelector('[data-focus="guest-copy"]');
	}

	async function turnPrivate(): Promise<void> {
		const ok = await partySession.makePrivate();
		if (!ok) return;
		mode = null;
		await focusSelector('[data-focus="guest-enable"]');
	}

	function flash(message: string): void {
		copied = message;
		clearTimeout(copiedTimer);
		copiedTimer = setTimeout(() => (copied = ''), 3000);
	}

	async function copy(): Promise<void> {
		const url = link?.url;
		if (!url) return;
		try {
			await navigator.clipboard.writeText(url);
			flash('Link copied.');
		} catch {
			// Clipboard access can be refused; the field is selected instead.
			linkField?.focus();
			linkField?.select();
			flash('Select the link and copy it.');
		}
	}

	async function share(): Promise<void> {
		const url = link?.url;
		if (!url) return;
		try {
			await navigator.share({ title: `Listen along in ${room.name}`, url });
		} catch (cause) {
			if (cause instanceof DOMException && cause.name === 'AbortError') return;
			await copy();
		}
	}

	function dismiss(): void {
		partySession.dismissGuestLink();
		copied = '';
		void focusSelector('[data-focus="guest-rotate"]');
	}
</script>

<section class="guest-section" class:embedded aria-labelledby="guest-title" data-guest-panel>
	<header class="section-head">
		<h2 id="guest-title">Link for people without an account</h2>
		{#if isPublic}<span class="section-meta" data-guest-count>{guestsLabel}</span>{/if}
	</header>

	{#if isPublic && !expired}
		<p class="status" data-guest-status>
			Anyone with the link can join · {timeLeftLabel(expiresAt - now)} left.
		</p>
	{:else if expired}
		<p class="status warn" data-guest-status>
			This link has expired, so no one new can join. Make a new link to let more people in.
		</p>
	{:else}
		<p class="status" data-guest-status>
			Only the party link works right now. Create a link for people without an account to join the
			same party.
		</p>
	{/if}

	{#if isPublic}
		<div class="setting-row">
			<div>
				<p class="setting-name" id="guest-audio-label">Listen on their phones</p>
				<p class="hint" id="guest-audio-hint">
					Everyone hears the party on their own device. Turn this off only to play for everyone
					in person.
				</p>
			</div>
			<Switch
				checked={room.settings.guestAudio}
				labelledby="guest-audio-label"
				describedby="guest-audio-hint"
				disabled={!writable}
				onchange={(next) => void partySession.setGuestAudio(next)}
			/>
		</div>
	{/if}

	{#if link}
		<div class="link-card" data-guest-link-card>
			<label class="field">
				<span class:sr-only={embedded}>Link to share</span>
				<input
					type="text"
					readonly
					autocomplete="off"
					spellcheck="false"
					value={link.url}
					bind:this={linkField}
					onfocus={(event) => event.currentTarget.select()}
				/>
			</label>
			{#if link.note}
				<p class="hint note" role="note" data-guest-link-note>{link.note}</p>
			{/if}
			<p class="hint">Shown once. Anyone with it can join this party until it expires.</p>
			<div class="actions">
				{#if canShare}
					<button class="button button--primary" type="button" data-focus="guest-copy" onclick={share}>
						Share
					</button>
					<button class="button button--secondary" type="button" onclick={copy}>Copy link</button>
				{:else}
					<button class="button button--primary" type="button" data-focus="guest-copy" onclick={copy}>
						Copy link
					</button>
				{/if}
				<button class="button button--quiet" type="button" onclick={dismiss}>Done</button>
				<button
					class="button button--quiet button--flush"
					type="button"
					aria-expanded={showGuestQr}
					aria-controls="party-guest-qr"
					onclick={() => (showGuestQr = !showGuestQr)}
				>
					{showGuestQr ? 'Hide QR code' : 'Show QR code'}
				</button>
				<p class="copied" role="status">{copied}</p>
			</div>
			{#if showGuestQr}
				<div id="party-guest-qr" class="qr-panel">
					<QrCode value={link.url} label="QR code to join this party" />
				</div>
			{/if}
		</div>
	{/if}

	{#if isPublic && !expired && !link}
		<p class="hint">The link is shown once. Create a new link to share it again.</p>
	{/if}

	{#if mode === 'rotate' || mode === 'enable'}
		<div class="confirm form" role="group" aria-label={mode === 'enable' ? 'Create a link for people without an account' : 'Make a new link'}>
			<p>
				{#if mode === 'rotate'}
					The current link stops working. People already in the party stay.
				{:else}
					Anyone with the link joins this same party, without a Jellyfin account.
				{/if}
			</p>
			<PartyGuestLifetime bind:value={minutes} caps={limits} name="guest-panel-minutes" />
			{#if mode === 'enable'}
				<label class="ack">
					<input type="checkbox" bind:checked={acknowledged} />
					<span>
						This is a private gathering of people I know. I won’t post this link publicly. I’m
						responsible for the music I share.
					</span>
				</label>
			{/if}
			<div class="actions">
				<button
					class="button button--primary"
					type="button"
					data-focus="guest-make"
					disabled={!writable || (mode === 'enable' && !acknowledged)}
					onclick={make}
				>
					{mode === 'enable' ? 'Create link' : 'Make new link'}
				</button>
				<button class="button button--quiet" type="button" onclick={close}>Cancel</button>
			</div>
		</div>
	{:else if mode === 'disable'}
		<div class="confirm" role="group" aria-label="Confirm turning off this link">
			<span>Turn off this link? People without an account will be removed now.</span>
			<button
				class="text-action danger"
				type="button"
				data-focus="guest-disable-confirm"
				disabled={!writable}
				onclick={turnPrivate}
			>
				Turn off link
			</button>
			<button class="text-action" type="button" onclick={close}>Cancel</button>
		</div>
	{:else}
		<div class="actions">
			{#if isPublic}
				<button
					class="button button--quiet"
					type="button"
					data-focus="guest-rotate"
					disabled={!writable}
					onclick={() => open('rotate')}
				>
					New link
				</button>
				<button
					class="button button--quiet"
					type="button"
					data-focus="guest-disable"
					disabled={!writable}
					onclick={() => open('disable')}
				>
					Turn off link
				</button>
			{:else}
				<button
					class="button button--secondary"
					type="button"
					data-focus="guest-enable"
					disabled={!writable}
					onclick={() => open('enable')}
				>
					Create link
				</button>
			{/if}
		</div>
	{/if}
</section>

<style>
	.guest-section {
		display: grid;
		gap: var(--space-3);
		min-width: 0;
		padding-top: var(--space-5);
		border-top: 1px solid var(--line);
	}

	.guest-section.embedded {
		padding-top: 0;
		border-top: 0;
	}

	/* Inside the Invite sheet the section reads like its sibling 'Party link':
	   the same subhead scale, no rule under it. */
	.guest-section.embedded .section-head {
		padding-bottom: 0;
		border-bottom: 0;
	}

	.guest-section.embedded .section-head h2 {
		font-size: var(--text-body);
		font-weight: 650;
		line-height: 1.3;
	}

	.section-head {
		display: flex;
		flex-wrap: wrap;
		align-items: baseline;
		justify-content: space-between;
		gap: var(--space-1) var(--space-3);
		padding-bottom: var(--space-3);
		border-bottom: 1px solid var(--line);
	}

	h2 {
		font-size: var(--text-h2);
		letter-spacing: -0.02em;
		line-height: 1.2;
	}

	.section-meta {
		flex: none;
		color: var(--faint);
		font-size: var(--text-meta);
		font-variant-numeric: tabular-nums;
	}

	.hint {
		color: var(--faint);
		font-size: var(--text-meta);
		line-height: 1.45;
	}

	.status {
		color: var(--muted);
		font-size: var(--text-body);
		line-height: 1.45;
		overflow-wrap: anywhere;
	}

	.hint.note {
		color: var(--ink);
	}

	.status.warn {
		color: var(--ink);
	}

	.actions {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: var(--control-gap);
	}

	.qr-panel {
		display: grid;
		min-width: 0;
	}

	/* Label and hint on the left, the switch on the right, always one row. */
	.setting-row {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: var(--space-4);
	}

	.setting-row > div {
		flex: 1;
		min-width: 0;
	}

	.setting-name {
		font-size: var(--text-body);
		font-weight: 620;
		line-height: 1.35;
	}

	/* The link is the one thing on this panel worth a frame. */
	.link-card {
		display: grid;
		gap: var(--space-3);
		padding: var(--space-4);
		border: 1px solid var(--line);
		border-radius: var(--radius-lg);
		background: transparent;
	}

	/* The sheet is already the card: no second frame inside it. */
	.guest-section.embedded .link-card {
		padding: 0;
		border: 0;
	}

	.link-card input {
		text-overflow: ellipsis;
	}

	/* Beside the buttons, so an empty status never leaves a blank row. */
	.copied {
		margin-inline-start: auto;
		min-height: 0;
		color: var(--muted);
		font-size: var(--text-meta);
		line-height: 1.2;
	}

	.confirm {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: var(--space-1) var(--space-4);
		padding: var(--space-2) var(--space-4);
		border: 1px solid var(--line);
		border-radius: var(--radius-md);
		background: color-mix(in oklab, var(--surface) 72%, transparent);
		color: var(--muted);
		font-size: var(--text-body);
		line-height: 1.45;
	}

	.confirm.form {
		display: grid;
		gap: var(--space-3);
		padding: var(--space-4);
	}

	.confirm > span {
		min-width: 0;
		overflow-wrap: anywhere;
	}

	.confirm > .text-action:first-of-type {
		margin-inline-start: auto;
	}

	.ack {
		display: grid;
		grid-template-columns: auto minmax(0, 1fr);
		align-items: start;
		gap: var(--space-3);
		min-height: var(--control);
		color: var(--muted);
		font-size: var(--text-meta);
		line-height: 1.5;
		cursor: pointer;
	}

	.ack input {
		width: 1.25rem;
		height: 1.25rem;
		margin: 0.1rem 0 0;
		accent-color: var(--accent);
	}

	.ack input:focus-visible {
		outline: 2px solid var(--accent);
		outline-offset: 2px;
	}

	.text-action {
		min-height: var(--control);
		padding: 0 var(--space-2);
		color: var(--muted);
		font-size: 0.92rem;
		font-weight: 620;
		text-align: start;
	}

	@media (hover: hover) and (pointer: fine) {
		.text-action:hover:not(:disabled) {
			color: var(--ink);
			text-decoration: underline;
			text-underline-offset: 0.2em;
		}
	}

	.text-action:active:not(:disabled) {
		color: var(--ink);
	}

	.text-action.danger {
		color: var(--danger);
	}

	.text-action:disabled {
		opacity: 0.55;
	}
</style>
