import { RadioStore } from './state/radio.svelte.ts';
import { setStationMediaActions } from './player/media-session.ts';

export const radio = new RadioStore();

let element: HTMLAudioElement | null = null;
let claim: ((mode: 'station' | 'party') => false | (() => void)) | null = null;
let views = 0;
let owner: symbol | undefined;
let attachment: object | null = null;

/** Music owns the element until the listener explicitly starts the station. */
export function configureRadioAudio(
	audio: HTMLAudioElement | null,
	beforeListen?: (mode: 'station' | 'party') => false | (() => void)
): void {
	if (audio !== element) stopRadioPlayback();
	element = audio;
	claim = beforeListen ?? null;
}

export function retainRadio(): () => void {
	views += 1;
	if (radio.connection === 'idle') void radio.connect();
	return () => {
		views -= 1;
		if (!views && !radio.player.audioElement) radio.destroy();
	};
}

export function reserveRadioOutput(listener?: symbol): object | null {
	if (!element) return null;
	if (attachment) return owner === listener ? attachment : null;
	const returnAudio = claim?.(listener ? 'party' : 'station');
	if (returnAudio === false) return null;
	const held = {};
	attachment = held;
	owner = listener;
	radio.player.attach(element, () => {
		attachment = null;
		owner = undefined;
		returnAudio?.();
	});
	setStationMediaActions(
		() => {
			if (radio.player.audioElement?.paused) radio.player.toggle();
		},
		() => radio.player.pause(),
		() => stopRadioPlayback(listener)
	);
	return held;
}

export function toggleRadioPlayback(listener?: symbol): boolean {
	if (!radio.snapshot?.current || !reserveRadioOutput(listener)) return false;
	radio.player.toggle();
	return true;
}
/**
 * Hand an already-playing station output to a party listener without
 * restarting the stream. Only an unowned station attachment can be adopted;
 * another listener's stream is never stolen.
 */
export function adoptRadioPlayback(listener: symbol): boolean {
	if (!attachment || !radio.player.audioElement) return false;
	if (owner === listener) return true;
	if (owner !== undefined) return false;
	owner = listener;
	return true;
}

/**
 * Give a Party-adopted station stream back to ordinary personal Radio without
 * restarting it. The attachment stays live and current playback continues.
 */
export function releaseRadioToStation(listener: symbol): boolean {
	if (!attachment || owner !== listener) return false;
	owner = undefined;
	return true;
}

/** Stop locally before Music sets a new source. This does not stop the station. */
export function stopRadioPlayback(listener?: symbol): void {
	if (listener !== undefined && owner !== listener) return;
	radio.player.release();
	if (!views && radio.connection !== 'idle') radio.destroy();
}

export function cancelRadioOutput(held: object): void {
	if (attachment === held) stopRadioPlayback();
}

export function hasStationOutput(): boolean {
	return Boolean(radio.player.audioElement && owner === undefined);
}

export function stopStationPlayback(): void {
	if (hasStationOutput()) stopRadioPlayback();
}

export function toggleCurrentRadioOutput(): void {
	if (attachment) toggleRadioPlayback(owner);
}

/** Reauthorize after an actual Music account change. */
export function restartRadioSession(): void {
	radio.destroy();
	if (views) void radio.connect();
}
