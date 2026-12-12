class NetworkStore {
	online = $state(true);
	usingCache = $state(false);
	lastSyncedAt = $state<string | null>(null);
	private initialized = false;

	get degraded(): boolean {
		return !this.online || this.usingCache;
	}

	init(): void {
		if (this.initialized || typeof window === 'undefined') return;
		this.initialized = true;
		this.online = navigator.onLine;
		window.addEventListener('online', () => {
			this.online = true;
		});
		window.addEventListener('offline', () => {
			this.online = false;
		});
	}

	markFresh(): void {
		this.usingCache = false;
	}

	markCache(syncedAt: string | null): void {
		this.usingCache = true;
		this.lastSyncedAt = syncedAt;
	}

	markOffline(): void {
		this.online = false;
	}
}

export const network = new NetworkStore();
