<script lang="ts">
	import { page } from '$app/state';
	import { isGuestLinkUrl } from '#lib/state/party.ts';
	import { partyGuest } from '#lib/state/party-guest.svelte.ts';
	import { session } from '#lib/state/session.svelte.ts';
	import PartyGuest from './PartyGuest.svelte';
	import PartyRoom from './PartyRoom.svelte';

	// `?guest=1` is a public link. Without a Jellyfin session it is its own
	// page; a signed-in member who opens it is handed to the member room
	// (partyGuest.asMember) and joins as a member after confirming.
	let guest = $derived(isGuestLinkUrl(page.url) && !partyGuest.asMember);
</script>

{#if guest}
	<PartyGuest />
{:else}
	{#key session.accountKey}
		<PartyRoom />
	{/key}
{/if}
