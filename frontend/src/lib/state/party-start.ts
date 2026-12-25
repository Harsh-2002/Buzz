import { hasStationOutput, radio } from '#lib/radio/index.ts';
import { stationAvailability } from '#lib/state/station-availability.svelte.ts';
import { player } from '#lib/state/player.svelte.ts';
import { partySession } from '#lib/state/party-session.svelte.ts';
import { session } from '#lib/state/session.svelte.ts';
import type { PartyQueueSeed, PartySnapshot, PartySource } from '#lib/state/party.ts';

function currentQueueSeed(): PartyQueueSeed | undefined {
	const items = [player.current, ...player.upNext].filter(
		(item): item is NonNullable<typeof item> => Boolean(item && !item.unavailable)
	);
	const trackIds = items.map((item) => item.id).filter(Boolean).slice(0, 500);
	if (trackIds.length === 0) return undefined;
	return {
		trackIds,
		currentIndex: 0,
		positionMs: Math.max(0, Math.round(player.positionMs)),
		playing: player.playbackActive,
		context: player.playContext
	};
}

function radioIsActive(): boolean {
	return (
		stationAvailability.enabled &&
		radio.player.audioElement !== null &&
		radio.player.status !== 'idle' &&
		hasStationOutput()
	);
}

/**
 * Promote whatever this device is currently playing (personal queue or Live
 * Radio) into a party, start listening immediately, and remember the room.
 */
export async function startPartyFromCurrentPlayer(
	options: { name?: string } = {}
): Promise<PartySnapshot | null> {
	if (!session.signedIn || !session.canMutate) return null;
	if (partySession.room) return partySession.room;
	const source: PartySource = radioIsActive() ? 'radio' : 'queue';
	const seed = source === 'queue' ? currentQueueSeed() : undefined;
	const requestOptions = {
		name: options.name ?? '',
		visibility: 'private' as const,
		source,
		...(seed ? { queue: seed } : {})
	};
	const created = await partySession.create(requestOptions);
	if (!created) return null;
	// Starting the party was an explicit user gesture, so start the local
	// room audio right away instead of asking for a second "Listen" tap.
	partySession.listen();
	return partySession.room ?? created;
}
