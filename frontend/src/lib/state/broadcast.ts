export type BroadcastMessage =
	| { type: 'logout'; accountKey: string | null }
	| { type: 'login'; accountKey: string }
	| { type: 'favorite-track'; accountKey: string; trackId: string; favorite: boolean }
	| { type: 'favorite-album'; accountKey: string; albumId: string; favorite: boolean }
	| { type: 'queue'; accountKey: string }
	| { type: 'downloads'; accountKey: string }
	| { type: 'playlists'; accountKey: string };

let channel: BroadcastChannel | null = null;

function getChannel(): BroadcastChannel | null {
	if (typeof BroadcastChannel === 'undefined') return null;
	if (!channel) channel = new BroadcastChannel('music-account');
	return channel;
}

export function broadcast(message: BroadcastMessage): void {
	try {
		getChannel()?.postMessage(message);
	} catch {
		// Cross-tab messaging is an enhancement.
	}
}

export function listenBroadcast(handler: (message: BroadcastMessage) => void): () => void {
	const current = getChannel();
	if (!current) return () => {};
	const listener = (event: MessageEvent<BroadcastMessage>) => {
		if (event.data && typeof event.data.type === 'string') handler(event.data);
	};
	current.addEventListener('message', listener);
	return () => current.removeEventListener('message', listener);
}
