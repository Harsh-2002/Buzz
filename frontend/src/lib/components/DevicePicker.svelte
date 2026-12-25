<script lang="ts">
	import { tick } from 'svelte';
	import { goto } from '$app/navigation';
	import Icon from './Icon.svelte';
	import DeviceRow from './DeviceRow.svelte';
	import { devices } from '#lib/devices/store.svelte.ts';
	import { player } from '#lib/state/player.svelte.ts';
	import { partySession } from '#lib/state/party-session.svelte.ts';
	import { startPartyFromCurrentPlayer } from '#lib/state/party-start.ts';
	import { partyLink } from '#lib/state/party.ts';

	/**
	 * The one Play on sheet (the PlaylistPicker dialog pattern): a bottom
	 * sheet on phones, an anchored card above the player bar on desktop.
	 * Top to bottom: the current-device card, the other devices, Party
	 * (start here, or the room card while in one). In a Party room the device
	 * list is replaced by the room card: Connect never takes over room audio.
	 */
	let dialog = $state<HTMLDialogElement>();
	let titleEl = $state<HTMLHeadingElement>();
	let pendingId = $state<string | null>(null);
	let announcement = $state('');

	let inParty = $derived(Boolean(partySession.room));
	let room = $derived(partySession.room);
	let listeningCount = $derived(room ? room.members.filter((m) => m.online).length : 0);
	let active = $derived(devices.activeDevice);
	let playback = $derived(devices.playback);
	let station = $derived(devices.station);
	let currentEntry = $derived.by(() => {
		const pb = playback;
		return pb && pb.currentIndex >= 0 ? pb.queue[pb.currentIndex] : undefined;
	});
	// The card at the top is whoever is playing, else this device, so the list
	// below only ever holds the OTHER devices. When the server list cannot
	// name this device yet, its degraded self row keeps the card present.
	let current = $derived(active ?? devices.me ?? devices.selfRow ?? null);
	// This device's own audible state wins for its card: the server record
	// can lag a local play/pause report, and the card must never contradict
	// the player bar. Controllers keep showing the server truth.
	let currentLocalState = $derived(
		current?.thisDevice && current.isActivePlayer
			? { playing: player.playing, blocked: player.deviceIsBlocked }
			: null
	);
	let trackTitle = $derived(
		station ? 'Live Radio' : current?.thisDevice
			? (player.current?.title ?? currentEntry?.title ?? null)
			: (currentEntry?.title ?? null)
	);
	let trackSubtitle = $derived(
		station ? (station.playing ? 'Playing live' : 'Paused') : current?.thisDevice
			? (player.current?.subtitle ?? currentEntry?.subtitle ?? null)
			: (currentEntry?.subtitle ?? null)
	);


	let listDevices = $derived(devices.devices.filter((d) => d.id !== current?.id));
	let hasOtherDevices = $derived(listDevices.length > 0);

	function isTarget(id: string, thisDevice: boolean): boolean {
		const device = devices.devices.find((d) => d.id === id);
		if (!device || !devices.isControllable(device) || device.isActivePlayer) return false;
		// Tapping this very device only matters when playback can move here.
		if (thisDevice && !devices.playback && !station) return false;
		return true;
	}

	async function choose(id: string): Promise<void> {
		const device = devices.devices.find((d) => d.id === id);
		if (!device || pendingId || !isTarget(id, device.thisDevice)) return;
		pendingId = device.id;
		const outcome = await devices.transferTo(device.id);
		pendingId = null;
		if (outcome.status === 'applied') {
			announcement = `Playing on ${device.name}`;
			devices.closePicker();
		} else if (outcome.status === 'blocked') {
			announcement = `Tap ${station ? 'to listen' : 'to play'} on ${device.name}.`;
		} else {
			announcement = devices.notice ?? `Couldn't play on ${device.name}`;
		}
	}

	async function startParty(): Promise<void> {
		devices.closePicker();
		const created = await startPartyFromCurrentPlayer();
		if (created) {
			await goto(partyLink(window.location.origin, created.id).href, { replace: true });
		} else {
			await goto('/party', { replace: true });
		}
	}

	async function roomInvite(): Promise<void> {
		const currentRoom = partySession.room;
		if (!currentRoom) return;
		if (partySession.invite) {
			const link = partyLink(window.location.origin, currentRoom.id, partySession.invite).href;
			try {
				await navigator.clipboard.writeText(link);
				announcement = 'Invite link copied.';
				return;
			} catch {
				// Fall through to the room page, which shows the link.
			}
		}
		devices.closePicker();
		await goto(partyLink(window.location.origin, currentRoom.id).href);
	}

	async function roomLeave(): Promise<void> {
		const currentRoom = partySession.room;
		if (!currentRoom) return;
		const done = currentRoom.host
			? await partySession.endRoom()
			: await partySession.leave();
		if (done) announcement = currentRoom.host ? 'Party ended.' : 'You left this party.';
	}

	function focusableRows(): HTMLElement[] {
		if (!dialog) return [];
		return Array.from(
			dialog.querySelectorAll<HTMLElement>(
				'.sheet-focusable:not([disabled]):not([aria-disabled="true"])'
			)
		);
	}

	function moveFocus(event: KeyboardEvent): void {
		if (!['ArrowDown', 'ArrowUp', 'Home', 'End'].includes(event.key)) return;
		const rows = focusableRows();
		if (rows.length === 0) return;
		event.preventDefault();
		const index = rows.findIndex((row) => row === document.activeElement);
		let next: number;
		if (event.key === 'Home') next = 0;
		else if (event.key === 'End') next = rows.length - 1;
		else if (event.key === 'ArrowDown') next = (index + 1) % rows.length;
		else next = index <= 0 ? rows.length - 1 : index - 1;
		rows[next]?.focus({ preventScroll: true });
	}

	$effect(() => {
		if (!devices.pickerOpen) {
			if (dialog?.open) dialog.close();
			return;
		}
		if (
			!devices.available &&
			devices.identityState !== 'retrying' &&
			devices.identityState !== 'registering' &&
			!inParty
		) {
			devices.pickerOpen = false;
			return;
		}
		void tick().then(() => {
			if (dialog && !dialog.open && devices.pickerOpen) dialog.showModal();
			titleEl?.focus({ preventScroll: true });
		});
	});

	$effect(() => {
		if (devices.pickerOpen && devices.playback?.playing) {
			const t = setInterval(() => (devices.tick += 1), 1000);
			return () => clearInterval(t);
		}
	});
</script>

<dialog
	class="device-dialog"
	bind:this={dialog}
	aria-labelledby="device-picker-title"
	onkeydown={moveFocus}
	oncancel={(event) => {
		event.preventDefault();
		devices.closePicker();
	}}
	onclick={(event) => {
		if (event.target === dialog) devices.closePicker();
	}}
>
	{#if devices.pickerOpen}
		<div class="picker-shell">
			<header class="picker-head">
				<h2 id="device-picker-title" tabindex="-1" bind:this={titleEl}>Play on</h2>
				<button
					class="icon-button close sheet-focusable"
					type="button"
					aria-label="Close Play on"
					onclick={() => devices.closePicker()}
				>
					<Icon name="close" size={20} />
				</button>
			</header>

			{#if inParty && room}
				<div class="room-card">
					<span class="room-bars" aria-hidden="true">
						<i></i><i></i><i></i>
					</span>
					<span class="room-copy">
						<span class="room-name"><bdi>{room.name}</bdi></span>
						<span class="room-sub">
							{listeningCount} listening{room.host ? ' · Host' : ''}
						</span>
					</span>
					<span class="room-actions">
						<button
							class="button button--secondary sheet-focusable"
							type="button"
							onclick={() => void roomInvite()}
						>
							Invite
						</button>
						<button
							class="button button--quiet sheet-focusable"
							type="button"
							onclick={() => void roomLeave()}
						>
							{room.host ? 'End party' : 'Leave party'}
						</button>
					</span>
				</div>
				<p class="muted-line" role="status">Playing in the Party</p>
			{:else}
				{#if current}
					<DeviceRow
						device={current}
						variant="current"
						playback={station ? null : playback}
						localState={station ? null : currentLocalState}
						{trackTitle}
						{trackSubtitle}
					/>
				{/if}
				{#if devices.identityState === 'retrying'}
					<p class="muted-line">This device is reconnecting…</p>
				{/if}
				{#if devices.stationNeedsGesture}
					<button class="button button--primary sheet-focusable" type="button"
						onclick={() => void devices.retryStationTransfer()}>Tap to listen</button>
				{/if}

				<div class="device-list" role="list">
					{#each listDevices as device (device.id)}
						{@const target = isTarget(device.id, device.thisDevice)}
						{@const away = !device.online}
						<DeviceRow
							{device}
							playback={station ? null : playback}
							pending={pendingId === device.id}
							disabled={away}
							ariaDisabled={!target}
							onclick={() => void choose(device.id)}
						/>
					{/each}
				</div>
				{#if !hasOtherDevices}
					<p class="muted-line">No other devices</p>
				{/if}

				{#if devices.pendingTransfer && devices.pendingTransfer.targetDeviceId !== devices.deviceId}
					<div class="transfer-pending">
						<p class="picker-notice" role="status">
							{devices.pendingTransfer.blocked
								? `Tap ${station ? 'to listen' : 'to play'} on ${devices.devices.find((d) => d.id === devices.pendingTransfer?.targetDeviceId)?.name ?? 'the other device'}.`
								: station ? 'Moving Radio…' : 'Playing there…'}
						</p>
						<button
							class="button button--secondary sheet-focusable"
							type="button"
							onclick={() => {
								const id = devices.pendingTransfer?.commandId;
								if (id) void devices.cancelTransfer(id);
							}}
						>
							Cancel transfer
						</button>
					</div>
				{/if}

				<div class="sheet-actions">
					<button
						class="sheet-row sheet-focusable start-party"
						type="button"
						onclick={() => void startParty()}
					>
						<span class="sheet-icon" aria-hidden="true">
							<span class="room-bars"><i></i><i></i><i></i></span>
						</span>
						<span class="sheet-label">Start a party</span>
					</button>
				</div>
			{/if}

			{#if devices.notice}
				<p class="picker-notice" role="status">{devices.notice}</p>
			{/if}
			<p class="sr-only" aria-live="polite">{announcement}</p>
		</div>
	{/if}
</dialog>

<style>
	.device-dialog {
		position: fixed;
		inset: 0;
		width: min(400px, calc(100vw - 2 * var(--space-4)));
		max-width: min(400px, calc(100vw - 2 * var(--space-4)));
		max-height: min(85dvh, 640px);
		margin: auto;
		padding: 0;
		border: 1px solid var(--line-strong);
		border-radius: var(--radius-lg);
		background: var(--surface-raised);
		color: var(--ink);
		box-shadow: var(--shadow-2);
		overflow: hidden;
	}

	.device-dialog::backdrop {
		background: color-mix(in oklab, var(--bg) 70%, transparent);
	}

	@media (prefers-reduced-motion: no-preference) {
		.device-dialog[open] {
			animation: device-enter 160ms var(--ease-out) both;
		}
	}

	@keyframes device-enter {
		from {
			opacity: 0;
			transform: translateY(6px);
		}
		to {
			opacity: 1;
			transform: none;
		}
	}

	.picker-shell {
		display: grid;
		gap: var(--space-3);
		padding: var(--space-4);
		max-height: inherit;
		overflow-y: auto;
		overscroll-behavior: contain;
	}

	.picker-head {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: var(--space-3);
		min-height: var(--control);
	}

	.picker-head h2 {
		font-size: var(--text-h2);
		letter-spacing: -0.02em;
	}

	.picker-head h2:focus {
		outline: none;
	}

	.device-list {
		display: grid;
		gap: var(--space-1);
		grid-auto-rows: max-content;
	}

	.muted-line {
		margin: 0;
		color: var(--muted);
		font-size: var(--text-meta);
		line-height: 1.4;
	}

	.transfer-pending {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: var(--space-3);
	}

	.picker-notice {
		min-height: 1.35em;
		margin: 0;
		color: var(--muted);
		font-size: var(--text-meta);
		line-height: 1.4;
	}

	.room-card {
		display: grid;
		grid-template-columns: auto minmax(0, 1fr);
		align-items: center;
		gap: var(--space-3);
		min-height: calc(var(--row) + var(--space-2));
		padding: var(--space-3) var(--space-4);
		border: 1px solid var(--line);
		border-radius: var(--radius-lg);
		background: var(--surface);
	}

	.room-bars {
		display: flex;
		align-items: flex-end;
		gap: 2px;
		width: 16px;
		height: 14px;
		color: var(--accent);
	}

	.room-bars i {
		width: 2px;
		height: 6px;
		background: currentColor;
	}

	.room-bars i:nth-child(2) {
		height: 12px;
	}

	.room-copy {
		display: grid;
		gap: var(--space-1);
		min-width: 0;
	}

	.room-name {
		overflow: hidden;
		font-size: var(--text-h2);
		font-weight: 650;
		line-height: 1.3;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.room-sub {
		color: var(--muted);
		font-size: var(--text-meta);
		line-height: 1.3;
	}

	.room-actions {
		grid-column: 1 / -1;
		display: flex;
		flex-wrap: wrap;
		gap: var(--space-1);
		justify-content: flex-end;
	}

	/* Party: the same geometry as an interactive device row, so the
	   sheet reads as one list with one left edge. */
	.sheet-actions {
		display: grid;
		gap: var(--space-1);
		padding-top: var(--space-2);
		border-top: 1px solid var(--line);
	}

	.sheet-row {
		display: grid;
		grid-template-columns: 1.5rem minmax(0, 1fr);
		align-items: center;
		column-gap: var(--space-3);
		width: calc(100% + 2 * var(--space-2));
		min-height: var(--control);
		margin-inline: calc(-1 * var(--space-2));
		padding: var(--space-2);
		border: 0;
		border-radius: var(--radius-md);
		background: transparent;
		color: var(--ink);
		text-align: left;
		cursor: pointer;
	}

	.sheet-row:focus-visible {
		outline: 2px solid var(--accent);
		outline-offset: -2px;
	}

	@media (hover: hover) and (pointer: fine) {
		.sheet-row:hover {
			background: var(--surface-hover);
		}
	}

	.sheet-row:active {
		background: var(--surface-hover);
	}

	.sheet-icon {
		display: grid;
		place-items: center start;
		width: 1.5rem;
		color: var(--muted);
	}

	.sheet-label {
		font-size: var(--text-body);
		font-weight: 650;
		line-height: 1.3;
	}

	/* Desktop: an anchored card above the player bar, at the trailing edge. */
	@media (min-width: 1024px) {
		.device-dialog {
			inset: auto calc(var(--space-5) + var(--safe-right))
				calc(var(--player-height) + var(--space-3) + var(--safe-bottom)) auto;
			margin: 0;
		}
	}

	/* Phones: a bottom sheet with the safe area kept clear. */
	@media (width < 600px) {
		.device-dialog {
			inset: auto 0 0;
			width: 100%;
			max-width: none;
			max-height: 85dvh;
			margin: 0;
			border: 0;
			border-top: 1px solid var(--line-strong);
			border-radius: var(--radius-lg) var(--radius-lg) 0 0;
		}

		.picker-shell {
			padding-bottom: calc(var(--space-4) + var(--safe-bottom));
		}
	}
</style>
