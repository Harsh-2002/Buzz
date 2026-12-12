const COLLAPSED_KEY = 'music.sidebar.collapsed';
const ANIMATION_MS = 200;
export const compactSidebarQuery = '(1024px <= width < 1152px)';

function safeStorage(): Storage | null {
	try {
		return typeof localStorage === 'undefined' ? null : localStorage;
	} catch {
		return null;
	}
}

function readCollapsed(): boolean | null {
	try {
		const saved = safeStorage()?.getItem(COLLAPSED_KEY);
		return saved === '1' ? true : saved === '0' ? false : null;
	} catch {
		return null;
	}
}

/**
 * Desktop sidebar preference. Device-local on purpose: collapsing the sidebar
 * is a property of this screen, not of the Jellyfin account, so it never
 * travels with the queue or the theme.
 */
class SidebarStore {
	compactViewport = $state(typeof window !== 'undefined' && window.matchMedia(compactSidebarQuery).matches);
	private preference = $state(readCollapsed());
	private timer: ReturnType<typeof setTimeout> | null = null;

	get collapsed(): boolean {
		return this.preference ?? this.compactViewport;
	}

	toggle(): void {
		this.set(!this.collapsed);
	}

	set(collapsed: boolean): void {
		if (this.collapsed === collapsed) return;
		this.preference = collapsed;
		try {
			safeStorage()?.setItem(COLLAPSED_KEY, collapsed ? '1' : '0');
		} catch {
			// The preference still applies for this session.
		}
		this.animate();
	}

	private animate(): void {
		if (typeof document === 'undefined') return;
		// The transition is decorative; never hold the layout in an
		// animating state when the user asked for reduced motion.
		if (window.matchMedia?.('(prefers-reduced-motion: reduce)').matches) return;
		const root = document.documentElement;
		root.classList.add('sidebar-animating');
		if (this.timer) clearTimeout(this.timer);
		this.timer = setTimeout(() => {
			root.classList.remove('sidebar-animating');
			this.timer = null;
		}, ANIMATION_MS);
	}
}

export const sidebar = new SidebarStore();
