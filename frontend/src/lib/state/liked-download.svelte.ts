import { request } from '#lib/api/client.ts';
import type { ListResponse, Track } from '#lib/api/types.ts';
import { DownloadUnsupportedError, downloads } from '#lib/downloads/manager.svelte.ts';
import { favorites } from '#lib/state/favorites.svelte.ts';
import { pwa } from '#lib/state/pwa.svelte.ts';
import { session } from '#lib/state/session.svelte.ts';

const KEY_PREFIX = 'music.download-liked.';
const PAGE = 100;
/** A burst of likes (or a reconnect) becomes one pass. */
const SETTLE_MS = 4000;

/**
 * Keeps Liked Songs on this device. When it is on (an installed app only,
 * where downloads are kept), every liked song that is not yet downloaded is
 * queued for download: the ones liked before the switch was turned on, and each
 * new like afterwards. A song removed from Liked Songs keeps its download; remove it from
 * Downloads. The setting belongs to this device and account.
 */
class LikedDownload {
	enabled = $state(false);
	private account: string | null = null;
	private running = false;
	private again = false;
	private timer: ReturnType<typeof setTimeout> | null = null;
	/** Songs this app session found undownloadable; not retried until a reload. */
	private skipped = new Set<string>();

	/** The switch is offered only where downloads are kept. */
	get available(): boolean {
		return pwa.installed && downloads.supported;
	}

	adopt(accountKey: string | null): void {
		if (this.account === accountKey) return;
		this.account = accountKey;
		this.skipped = new Set();
		try {
			this.enabled = accountKey ? localStorage.getItem(KEY_PREFIX + accountKey) === '1' : false;
		} catch {
			this.enabled = false;
		}
		this.schedule();
	}

	setEnabled(next: boolean): void {
		this.enabled = next;
		if (this.account) {
			try {
				if (next) localStorage.setItem(KEY_PREFIX + this.account, '1');
				else localStorage.removeItem(KEY_PREFIX + this.account);
			} catch {
				// Storage is blocked: the choice holds until this tab closes.
			}
		}
		if (next) this.schedule(0);
	}

	/** Called when the liked set may have changed or a connection came back. */
	schedule(delay = SETTLE_MS): void {
		if (!this.enabled || !this.available) return;
		if (this.timer) clearTimeout(this.timer);
		this.timer = setTimeout(() => {
			this.timer = null;
			void this.run();
		}, delay);
	}

	private ready(accountKey: string): boolean {
		return (
			this.enabled &&
			this.available &&
			this.account === accountKey &&
			session.accountKey === accountKey &&
			downloads.canEnqueue &&
			session.canMutate
		);
	}

	private async run(): Promise<void> {
		const accountKey = this.account;
		if (!accountKey || !this.ready(accountKey)) return;
		if (this.running) {
			this.again = true;
			return;
		}
		this.running = true;
		try {
			do {
				this.again = false;
				await this.pass(accountKey);
			} while (this.again && this.ready(accountKey));
		} finally {
			this.running = false;
		}
	}

	private async pass(accountKey: string): Promise<void> {
		for (let offset = 0; ; offset += PAGE) {
			if (!this.ready(accountKey)) return;
			let page: ListResponse<Track>;
			try {
				page = await request<ListResponse<Track>>(
					`/tracks?favorite=true&sort=title&order=asc&limit=${PAGE}&offset=${offset}`
				);
			} catch {
				return;
			}
			for (const track of page.items) {
				if (!this.ready(accountKey)) return;
				// A like waiting to be sent, or one just undone, is not a liked song yet.
				if (favorites.effectiveTrack(track) === false) continue;
				favorites.remember(track.id, true);
				if (this.skipped.has(track.id) || downloads.trackState(track.id) !== 'none') continue;
				try {
					await downloads.enqueueTrack(track);
				} catch (error) {
					if (error instanceof DownloadUnsupportedError) this.skipped.add(track.id);
					else return;
				}
			}
			if (!page.hasMore) return;
		}
	}
}

export const likedDownload = new LikedDownload();
