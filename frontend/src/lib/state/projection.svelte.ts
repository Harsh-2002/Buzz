class ProjectionStatus {
	preparing = $state(false);
	private loads = 0;

	begin(): void {
		this.loads += 1;
		if (this.loads !== 1) return;
		this.preparing = true;
		notify(true);
	}

	end(): void {
		this.loads = Math.max(0, this.loads - 1);
		if (this.loads !== 0) return;
		this.preparing = false;
		notify(false);
	}
}

// The static boot shell in app.html listens for this so a first load can show
// "Preparing your music…" instead of the generic library loader while the
// server builds the projection.
function notify(preparing: boolean): void {
	if (typeof window === 'undefined') return;
	window.dispatchEvent(
		new CustomEvent('music:projection', { detail: { preparing } })
	);
}

export const projectionStatus = new ProjectionStatus();
