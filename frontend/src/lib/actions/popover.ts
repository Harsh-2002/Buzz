/**
 * Placement and scroll-affordance helpers for portaled menus and popovers.
 *
 * A popover is a `.popover-layer` node moved to `<body>` with `use:portal`.
 * `placePopover` fits it into the visible viewport: it stays above the fixed
 * player bar, flips upward when there is more room there, shifts sideways to
 * stay on screen, and caps the height so the menu scrolls inside instead of
 * being cut off. `scrollFade` marks a scroll container with `data-fade` so the
 * `.scroll-fade` utility in global.css can show an edge fade where content
 * continues, because scrollbars are hidden app-wide.
 */

export interface PopoverOptions {
	/** Preferred width in px; shrinks to fit the viewport. */
	width?: number;
	/** Align the popover's right edge (`end`) or left edge (`start`) to the trigger. */
	align?: 'start' | 'end';
	/** Open upward first (used by menus that live at the bottom of the screen). */
	prefer?: 'down' | 'up';
	/** Gap between the trigger and the popover. */
	gap?: number;
	/** Vertical anchor when it should differ from the trigger (e.g. the whole row). */
	anchor?: Element;
	/** Minimum distance to every viewport edge. */
	margin?: number;
}

function safeTop(): number {
	const value = getComputedStyle(document.documentElement).getPropertyValue('--safe-top');
	return Number.parseFloat(value) || 0;
}

/** The first pixel row taken by fixed bottom chrome (the player), if any. */
function bottomLimit(): number {
	const player = document.querySelector<HTMLElement>('.player');
	const rect = player?.getBoundingClientRect();
	const visible = rect && rect.height > 0 && getComputedStyle(player as Element).visibility !== 'hidden';
	return visible ? Math.min(window.innerHeight, rect.top) : window.innerHeight;
}

/**
 * Position `popover` (a fixed node) next to `trigger`. Measures the node's
 * natural height, so call it after it rendered. Writes inline styles.
 */
export function placePopover(
	trigger: Element,
	popover: HTMLElement,
	{ width = 256, align = 'end', prefer = 'down', gap = 8, margin = 8, anchor }: PopoverOptions = {}
): void {
	const rect = trigger.getBoundingClientRect();
	const vertical = anchor ? anchor.getBoundingClientRect() : rect;
	const viewportWidth = document.documentElement.clientWidth;
	const w = Math.min(width, viewportWidth - margin * 2);
	let left = align === 'end' ? rect.right - w : rect.left;
	left = Math.min(Math.max(margin, left), viewportWidth - w - margin);

	// Measure at the final width and without a height cap.
	popover.style.width = `${w}px`;
	popover.style.maxHeight = 'none';
	const natural = popover.offsetHeight;

	const topEdge = safeTop() + margin;
	const bottomEdge = bottomLimit() - margin;
	const below = Math.max(0, bottomEdge - vertical.bottom - gap);
	const above = Math.max(0, vertical.top - topEdge - gap);
	const fitsBelow = natural <= below;
	const fitsAbove = natural <= above;
	const up = prefer === 'up' ? fitsAbove || above >= below : !fitsBelow && (fitsAbove || above > below);

	const height = Math.max(Math.min(natural, 96), Math.min(natural, up ? above : below));
	const top = up ? vertical.top - gap - height : vertical.bottom + gap;

	popover.style.left = `${Math.round(left)}px`;
	popover.style.top = `${Math.round(Math.max(topEdge, top))}px`;
	popover.style.maxHeight = `${Math.round(height)}px`;
	popover.style.visibility = 'visible';
}

/**
 * Sets `data-fade="start end"` on a scroll container while content continues
 * past the start and/or end edge. Pair with the `.scroll-fade` utility.
 */
export function scrollFade(node: HTMLElement): { destroy(): void } {
	const update = () => {
		const max = node.scrollHeight - node.clientHeight;
		const marks: string[] = [];
		if (max > 1) {
			if (node.scrollTop > 1) marks.push('start');
			if (node.scrollTop < max - 1) marks.push('end');
		}
		const next = marks.join(' ');
		if (node.dataset.fade !== next) node.dataset.fade = next;
	};
	node.classList.add('scroll-fade');
	update();
	node.addEventListener('scroll', update, { passive: true });
	const resize = new ResizeObserver(update);
	resize.observe(node);
	const mutations = new MutationObserver(update);
	mutations.observe(node, { childList: true, subtree: true });
	return {
		destroy() {
			node.removeEventListener('scroll', update);
			resize.disconnect();
			mutations.disconnect();
		}
	};
}
