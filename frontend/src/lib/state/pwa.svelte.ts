interface InstallPromptEvent extends Event {
	prompt(): Promise<void>;
	userChoice: Promise<{ outcome: 'accepted' | 'dismissed'; platform?: string }>;
}

class PwaStore {
	installed = $state(false);
	canInstall = $state(false);
	updateReady = $state(false);
	private promptEvent: InstallPromptEvent | null = null;
	private registration: ServiceWorkerRegistration | null = null;
	private reloading = false;
	private initialized = false;

	init(): void {
		if (this.initialized || typeof window === 'undefined') return;
		this.initialized = true;
		this.installed =
			window.matchMedia('(display-mode: standalone)').matches ||
			(navigator as Navigator & { standalone?: boolean }).standalone === true;
		window.matchMedia('(display-mode: standalone)').addEventListener('change', (event) => {
			this.installed = event.matches;
		});
		window.addEventListener('beforeinstallprompt', (event) => {
			event.preventDefault();
			this.promptEvent = event as InstallPromptEvent;
			this.canInstall = true;
		});
		window.addEventListener('appinstalled', () => {
			this.installed = true;
			this.canInstall = false;
			this.promptEvent = null;
		});
		if (import.meta.env.PROD && 'serviceWorker' in navigator) {
			void this.register();
		}
	}

	private async register(): Promise<void> {
		try {
			const registration = await navigator.serviceWorker.register('/sw.js');
			this.registration = registration;
			if (registration.waiting) this.updateReady = true;
			registration.addEventListener('updatefound', () => {
				const installing = registration.installing;
				installing?.addEventListener('statechange', () => {
					if (installing.state === 'installed' && navigator.serviceWorker.controller) {
						this.updateReady = true;
					}
				});
			});
			navigator.serviceWorker.addEventListener('controllerchange', () => {
				if (this.reloading) window.location.reload();
			});
		} catch {
			// Installability and updates are enhancements.
		}
	}

	/**
	 * Apply a waiting update out of sight: called when the app is hidden, it
	 * reloads only if a new version is ready and nothing would be interrupted
	 * (no audio playing, no download running, no Party room). The next time the
	 * app opens it is already the new version. The Settings button remains the
	 * manual path.
	 */
	applyUpdateWhenIdle(busy: { playing: boolean; downloading: boolean; inRoom: boolean }): boolean {
		if (!this.updateReady || this.reloading) return false;
		if (busy.playing || busy.downloading || busy.inRoom) return false;
		this.applyUpdate();
		return true;
	}

	applyUpdate(): void {
		this.reloading = true;
		const waiting = this.registration?.waiting;
		if (waiting) waiting.postMessage({ type: 'SKIP_WAITING' });
		else window.location.reload();
	}

	async install(): Promise<void> {
		const prompt = this.promptEvent;
		if (!prompt) return;
		await prompt.prompt();
		const choice = await prompt.userChoice;
		if (choice.outcome === 'accepted') {
			this.canInstall = false;
			this.promptEvent = null;
		}
	}
}

export const pwa = new PwaStore();
