<script lang="ts">
	import { encodeQr, qrSvg, type QrMatrix } from './qr-encoder.ts';

	/**
	 * A QR code for one invite link, drawn as inline SVG from a matrix the
	 * device encodes itself (see qr-encoder.ts). Dark modules on a light
	 * tile in both themes — a QR must stay scannable, so it is never
	 * inverted at night. The tile keeps its square size while the lazy
	 * encoder loads, so showing it never shifts the sheet around it.
	 */
	interface Props {
		/** The exact string the Copy/Share actions use. */
		value: string;
		label?: string;
	}

	let { value, label = 'QR code to join' }: Props = $props();

	let matrix = $state<QrMatrix | null>(null);
	let generation = 0;

	$effect(() => {
		const current = value;
		const mine = ++generation;
		matrix = null;
		if (!current) return;
		void encodeQr(current)
			.then((encoded) => {
				if (mine === generation) matrix = encoded;
			})
			.catch(() => {
				// No code is shown; the link stays available as text and actions.
				if (mine === generation) matrix = null;
			});
	});

	let drawing = $derived(matrix ? qrSvg(matrix) : null);
</script>

{#if drawing}
	<svg
		class="qr"
		data-qr-code
		viewBox="0 0 {drawing.size} {drawing.size}"
		role="img"
		aria-label={label}
		shape-rendering="crispEdges"
	>
		<rect width="100%" height="100%" fill="#ffffff" />
		<path d={drawing.path} fill="#111111" />
	</svg>
{:else}
	<svg
		class="qr"
		data-qr-code
		data-qr-loading
		viewBox="0 0 8 8"
		role="img"
		aria-label={label}
		aria-busy="true"
		shape-rendering="crispEdges"
	>
		<rect width="100%" height="100%" fill="#ffffff" />
	</svg>
{/if}

<style>
	.qr {
		display: block;
		width: min(15rem, 100%);
		height: auto;
		aspect-ratio: 1;
		margin-inline: auto;
		border: 1px solid var(--line);
		border-radius: var(--radius-md);
	}
</style>
