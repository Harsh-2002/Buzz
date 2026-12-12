<script lang="ts">
	import Icon from './Icon.svelte';
	import { devices } from '#lib/devices/store.svelte.ts';
	import { network } from '#lib/state/network.svelte.ts';
	import { partySession } from '#lib/state/party-session.svelte.ts';
	import { session } from '#lib/state/session.svelte.ts';

	interface Props {
		class?: string;
	}

	let { class: className = '' }: Props = $props();

	// Connect is honest: offline there is nothing to show. Inside a Party
	// room this same button carries the room state (a listening count) and
	// opens the one sheet instead of disappearing.
	let offline = $derived(!network.online || session.offline);
	let room = $derived(partySession.room);
	let inParty = $derived(Boolean(room));
	let listeningCount = $derived(room ? room.members.filter((m) => m.online).length : 0);
	// Visible while live, and while this device is still reconnecting its
	// identity: a transient registration failure must not make Play-on
	// disappear from the tab.
	let visible = $derived(
		(devices.available || devices.identityState === 'retrying' || inParty) && !offline
	);
	let label = $derived.by(() => {
		// Action first, like the non-Party names: this button opens the
		// Play-on sheet. The room name and count stay in the name, but the
		// word must not collide with the room's own "Listen" action button
		// for anyone navigating by accessible name.
		if (room) return `Play on, Party ${room.name}, ${listeningCount} here`;
		if (devices.remoteLive && devices.activeDevice) {
			return `Playing on ${devices.activeDevice.name}`;
		}
		return 'Play on';
	});
</script>

{#if visible}
	<button
		class="icon-button devices-button {className}"
		type="button"
		aria-label={label}
		aria-haspopup="dialog"
		aria-expanded={devices.pickerOpen}
		title={label}
		onclick={(event) => devices.openPicker(event.currentTarget)}
	>
		<Icon name="devices" size={20} />
		{#if inParty}
			<span class="party-count" aria-hidden="true">{listeningCount}</span>
		{/if}
	</button>
{/if}

<style>
	.devices-button {
		position: relative;
	}

	.party-count {
		position: absolute;
		top: 2px;
		right: 2px;
		display: grid;
		place-items: center;
		min-width: 16px;
		height: 16px;
		padding: 0 4px;
		border-radius: var(--radius-pill);
		background: var(--accent);
		color: var(--accent-ink);
		font-size: 0.625rem;
		font-weight: 700;
		line-height: 1;
		pointer-events: none;
	}
</style>
