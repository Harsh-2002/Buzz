import { devices } from '#lib/devices/store.svelte.ts';
import { session } from '#lib/state/session.svelte.ts';
import { stationAvailability } from '#lib/state/station-availability.svelte.ts';
import {
	cancelRadioOutput,
	hasStationOutput,
	radio,
	reserveRadioOutput,
	stopStationPlayback,
	toggleRadioPlayback
} from './index.ts';

type Preparation = 'ready' | 'blocked' | 'failed';

async function prepareStation(playing: boolean, signal: AbortSignal): Promise<Preparation> {
	if (signal.aborted) return 'failed';
	if (!radio.snapshot?.current) await radio.connect();
	if (signal.aborted || !radio.snapshot?.current) return 'failed';
	const held = reserveRadioOutput();
	if (!held) return 'failed';
	signal.addEventListener('abort', () => cancelRadioOutput(held), { once: true });
	if (!playing) {
		radio.player.pause();
		return 'ready';
	}
	return new Promise<Preparation>((resolve) => {
		let stopObserving = () => {};
		const finish = (result: Preparation) => {
			signal.removeEventListener('abort', abort);
			queueMicrotask(stopObserving);
			resolve(result);
		};
		const abort = () => finish('failed');
		signal.addEventListener('abort', abort, { once: true });
		stopObserving = $effect.root(() => {
			$effect(() => {
				const { status, audioElement } = radio.player;
				if (signal.aborted || !audioElement || status === 'error' || status === 'unsupported') {
					finish('failed');
				} else if (status === 'blocked') {
					finish('blocked');
				} else if (status === 'playing' && !audioElement.paused && !audioElement.muted && audioElement.volume > 0) {
					finish('ready');
				}
			});
		});
		if (!radio.player.playing) radio.player.toggle();
	});
}

export function bindStationDeviceOutput(audio: HTMLAudioElement | undefined): void {
	devices.bindStation({
		available: () => Boolean(audio && session.canMutate && stationAvailability.enabled),
		prepare: prepareStation,
		stop: stopStationPlayback
	});
}

export async function toggleStationOutput(): Promise<boolean> {
	if (devices.stationNeedsGesture) return devices.retryStationTransfer();
	if (!session.signedIn || !devices.available) return toggleRadioPlayback();
	if (radio.player.audioElement && !hasStationOutput()) return false;
	if (!devices.isStationHere && !(await devices.selectStation())) return false;
	return toggleRadioPlayback();
}

export async function stopStationOutput(): Promise<void> {
	stopStationPlayback();
	if (devices.isStationHere) await devices.claim({ mode: 'adopt' });
}
