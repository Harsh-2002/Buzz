import { player } from '#lib/state/player.svelte.ts';
import { partySession } from '#lib/state/party-session.svelte.ts';
import { session } from '#lib/state/session.svelte.ts';
import { TabTitleController, composeNowPlaying, trackArtist } from '#lib/state/tab-title.ts';

/**
 * Show the loaded track in the browser-tab title (`Title • Artist`), and give
 * the route's own `<title>` back when nothing is loaded.
 *
 * Routes are untouched: they keep using `<svelte:head><title>`. A
 * MutationObserver on the document head tells the controller about each new
 * route title so it can compose `nowPlaying ?? routeTitle`. The title follows
 * the personal player's queue (queue advance, skip, restore after a reload,
 * clear, sign-out and account switch all change `player.current`). It does not
 * touch the Media Session, which the player already keeps in step.
 *
 * Only the member layout starts this. A guest page never calls it, so a guest
 * keeps the page's own title. While Party holds the audio element the
 * personal player is suspended and the route title (Party) shows instead of a
 * stale personal track.
 *
 * Returns a function that stops it and restores the route title.
 */
export function startTabTitle(): () => void {
	if (typeof document === 'undefined') return () => {};
	const controller = new TabTitleController(document);
	const observer = new MutationObserver(() => controller.observed());
	observer.observe(document.head, { childList: true, subtree: true, characterData: true });
	const stopEffects = $effect.root(() => {
		$effect(() => {
			if (session.signedIn && partySession.room?.source === 'queue' && partySession.currentTrack) {
				const track = partySession.currentTrack;
				controller.setNowPlaying(composeNowPlaying(track.title, track.artist?.name ?? ''));
				return;
			}
			const item = session.signedIn && !player.leased ? player.current : null;
			controller.setNowPlaying(item ? composeNowPlaying(item.title, trackArtist(item)) : null);
		});
	});
	return () => {
		stopEffects();
		observer.disconnect();
		controller.stop();
	};
}
