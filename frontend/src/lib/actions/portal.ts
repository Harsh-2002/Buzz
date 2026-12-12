/**
 * Moves a node to `<body>` so a menu or popover is not trapped inside the
 * navigation or player stacking context. The moved node should use
 * `position: fixed` and `z-index: var(--layer-popover)` (the `.popover-layer`
 * utility in global.css). Native `<dialog>` elements do not need this.
 *
 *   <div class="popover-layer" use:portal>…</div>
 */
export function portal(node: HTMLElement): { destroy(): void } {
	document.body.appendChild(node);
	return {
		destroy() {
			node.remove();
		}
	};
}
