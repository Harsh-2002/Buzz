import type { Page } from '@playwright/test';

/**
 * Flicker probe: records DOM churn around one interaction so a spec can
 * assert that a state change touched only the control it meant to touch.
 *
 * Install it, interact, then read the report. `removedImgs`/`addedImgs`
 * count artwork <img> nodes created or destroyed (a recreated cover flashes
 * to its placeholder and fades back in); `removedRows`/`addedRows` count
 * track-row <li> nodes; `removedCards` counts media cards; `skeletons`
 * counts nodes added with a skeleton class; `busyFlips` counts aria-busy
 * attributes flipping to "true" in the subtree; `cls` is the accumulated
 * layout-shift score from PerformanceObserver.
 */
export interface FlickerReport {
	removedImgs: number;
	addedImgs: number;
	removedRows: number;
	addedRows: number;
	removedCards: number;
	skeletons: number;
	busyFlips: number;
	cls: number;
	scrollY: number;
}

export interface FlickerProbe {
	report(): Promise<FlickerReport>;
	stop(): Promise<void>;
}

declare global {
	interface Window {
		__flickerProbe?: {
			counts: {
				removedImgs: number;
				addedImgs: number;
				removedRows: number;
				addedRows: number;
				removedCards: number;
				skeletons: number;
				busyFlips: number;
			};
			cls: number;
			observer: MutationObserver;
			shiftObserver: PerformanceObserver | null;
		};
	}
}

export async function installFlickerProbe(page: Page): Promise<FlickerProbe> {
	await page.evaluate(() => {
		const counts = {
			removedImgs: 0,
			addedImgs: 0,
			removedRows: 0,
			addedRows: 0,
			removedCards: 0,
			skeletons: 0,
			busyFlips: 0
		};
		let cls = 0;
		const countIn = (node: Node, what: 'img' | 'row' | 'card' | 'skeleton'): number => {
			if (node.nodeType !== 1) return 0;
			let n = 0;
			const check = (candidate: Element) => {
				if (what === 'img' && candidate.tagName === 'IMG') n += 1;
				if (what === 'row' && candidate.classList.contains('track-row')) n += 1;
				if (what === 'card' && candidate.classList.contains('media-card')) n += 1;
				if (
					what === 'skeleton' &&
					typeof candidate.className === 'string' &&
					candidate.className.includes('skeleton')
				) {
					n += 1;
				}
			};
			check(node as Element);
			(node as Element).querySelectorAll('*').forEach(check);
			return n;
		};
		let shiftObserver: PerformanceObserver | null = null;
		try {
			shiftObserver = new PerformanceObserver((list) => {
				for (const raw of list.getEntries()) {
					const entry = raw as PerformanceEntry & { hadRecentInput?: boolean; value?: number };
					if (!entry.hadRecentInput && typeof entry.value === 'number') cls += entry.value;
				}
			});
			shiftObserver.observe({ type: 'layout-shift', buffered: false });
		} catch {
			shiftObserver = null;
		}
		const observer = new MutationObserver((mutations) => {
			for (const mutation of mutations) {
				if (mutation.type === 'childList') {
					mutation.removedNodes.forEach((node) => {
						counts.removedImgs += countIn(node, 'img');
						counts.removedRows += countIn(node, 'row');
						counts.removedCards += countIn(node, 'card');
					});
					mutation.addedNodes.forEach((node) => {
						counts.addedImgs += countIn(node, 'img');
						counts.addedRows += countIn(node, 'row');
						counts.skeletons += countIn(node, 'skeleton');
					});
				} else if (
					mutation.type === 'attributes' &&
					mutation.attributeName === 'aria-busy' &&
					(mutation.target as Element).getAttribute('aria-busy') === 'true'
				) {
					counts.busyFlips += 1;
				}
			}
		});
		observer.observe(document.body, {
			childList: true,
			subtree: true,
			attributes: true,
			attributeFilter: ['aria-busy']
		});
		window.__flickerProbe = {
			counts,
			get cls() {
				return cls;
			},
			set cls(value: number) {
				cls = value;
			},
			observer,
			shiftObserver
		};
	});
	return {
		async report(): Promise<FlickerReport> {
			return page.evaluate(() => {
				const probe = window.__flickerProbe;
				if (!probe) throw new Error('Flicker probe is not installed.');
				return { ...probe.counts, cls: probe.cls, scrollY: window.scrollY };
			});
		},
		async stop(): Promise<void> {
			await page.evaluate(() => {
				const probe = window.__flickerProbe;
				probe?.observer.disconnect();
				probe?.shiftObserver?.disconnect();
				delete window.__flickerProbe;
			});
		}
	};
}

/**
 * Tag every node matching `selector` with its index, so the spec can later
 * count how many of those exact nodes survived (`countSurvivingNodes`). A
 * remounted list loses them all even when the replacement looks identical.
 */
export async function snapshotNodes(page: Page, selector: string): Promise<number> {
	return page.evaluate((sel) => {
		const nodes = document.querySelectorAll(sel);
		nodes.forEach((el, index) => {
			(el as HTMLElement).dataset.flickerSnap = String(index);
		});
		return nodes.length;
	}, selector);
}

export async function countSurvivingNodes(page: Page, selector: string): Promise<number> {
	return page.evaluate((sel) => {
		let surviving = 0;
		document.querySelectorAll(sel).forEach((el) => {
			if ((el as HTMLElement).dataset.flickerSnap !== undefined) surviving += 1;
		});
		return surviving;
	}, selector);
}
