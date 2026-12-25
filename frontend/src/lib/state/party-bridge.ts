import type { PlayContext } from '#lib/state/queue-order.ts';

/**
 * Narrow adapter used by the personal player store so its public play/queue
 * actions can route to the shared Party queue without a circular import.
 * Party-session registers itself once on module load.
 */
export interface PartyPlaybackBridge {
	active(): boolean;
	canReplaceQueue(): boolean;
	canAppendQueue(): boolean;
	canControl(): boolean;
	playTracks(
		trackIds: string[],
		options: {
			startIndex?: number;
			positionMs?: number;
			context?: PlayContext | null;
			shuffle?: boolean;
		}
	): Promise<boolean>;
	playEntry(entryId: string): Promise<void>;
	appendTracks(trackIds: string[]): Promise<boolean>;
	insertNextTracks(trackIds: string[]): Promise<boolean>;
	togglePlayback(): Promise<void>;
	toggleForListener(): void;
	next(): Promise<void>;
	previous(): Promise<void>;
	seek(positionMs: number): Promise<void>;
	removeAt(index: number): Promise<void>;
	moveAt(index: number, direction: -1 | 1): Promise<void>;
	clearUpcoming(): Promise<void>;
	playing(): boolean;
}

let bridge: PartyPlaybackBridge | null = null;

export function setPartyPlaybackBridge(value: PartyPlaybackBridge | null): void {
	bridge = value;
}

export function getPartyPlaybackBridge(): PartyPlaybackBridge | null {
	return bridge;
}
