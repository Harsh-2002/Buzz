<script lang="ts">
	import { ICON_LABELS, type IconName } from './icons';

	interface Props {
		name: IconName;
		size?: number;
		filled?: boolean;
		strokeWidth?: number;
		class?: string;
	}

	let { name, size = 24, filled = false, strokeWidth = 2, class: className = '' }: Props =
		$props();
</script>

<svg
	class={className}
	width={size}
	height={size}
	viewBox="0 0 24 24"
	fill="none"
	stroke="currentColor"
	stroke-width={strokeWidth}
	stroke-linecap="round"
	stroke-linejoin="round"
	aria-hidden="true"
	focusable="false"
	data-icon={ICON_LABELS[name]}
>
	{#if name === 'home'}
		<path d="m3 11 9-8 9 8M5 9.3V20h5v-6h4v6h5V9.3" />
	{:else if name === 'search'}
		<circle cx="10.9" cy="10.9" r="6.4" />
		<path d="m15.6 15.6 4.1 4.1" />
	{:else if name === 'library'}
		<rect x="4" y="8" width="13" height="13" rx="2" />
		<path d="M8 4h10a2 2 0 0 1 2 2v11M8.5 14.5h4" />
	{:else if name === 'radio'}
		<circle cx="12" cy="12" r="1.5" fill="currentColor" stroke="none" />
		<path d="M8.5 8.5a5 5 0 0 0 0 7m7-7a5 5 0 0 1 0 7M5.5 5.5a9.2 9.2 0 0 0 0 13m13-13a9.2 9.2 0 0 1 0 13" />
	{:else if name === 'queue'}
		<path d="M8 6h12M8 12h12M8 18h12M4 6h.01M4 12h.01M4 18h.01" />
	{:else if name === 'settings'}
		<path d="M4 7h16M4 17h16M9 4v6M15 14v6" />
	{:else if name === 'play'}
		<path
			fill="currentColor"
			stroke="none"
			d="M8.2 5.5c0-.9 1-1.45 1.75-.98l9.7 6.5c.72.48.72 1.5 0 1.96l-9.7 6.5c-.75.47-1.75-.08-1.75-.98V5.5Z"
		/>
	{:else if name === 'pause'}
		<rect x="6.8" y="5" width="3.6" height="14" rx="1.3" fill="currentColor" stroke="none" />
		<rect x="13.6" y="5" width="3.6" height="14" rx="1.3" fill="currentColor" stroke="none" />
	{:else if name === 'previous'}
		<path d="M18.4 6.2v11.6L9.2 12z" fill="currentColor" stroke="none" />
		<path d="M5.6 5.5v13" />
	{:else if name === 'next'}
		<path d="M5.6 6.2v11.6L14.8 12z" fill="currentColor" stroke="none" />
		<path d="M18.4 5.5v13" />
	{:else if name === 'shuffle'}
		<path d="M2 18h1.973a4 4 0 0 0 3.3-1.7l5.454-8.6a4 4 0 0 1 3.3-1.7H22" />
		<path d="M2 6h1.972a4 4 0 0 1 3.6 2.2" />
		<path d="M22 18h-6.041a4 4 0 0 1-3.3-1.8l-.359-.45" />
		<path d="m19.2 3.8 2.8 2.2-2.8 2.2" />
		<path d="m19.2 15.8 2.8 2.2-2.8 2.2" />
	{:else if name === 'repeat'}
		<path d="M3 11V9a4 4 0 0 1 4-4h12" />
		<path d="m16.2 2.8 2.8 2.2-2.8 2.2" />
		<path d="M21 13v2a4 4 0 0 1-4 4H5" />
		<path d="m7.8 21.2-2.8-2.2 2.8-2.2" />
	{:else if name === 'volume'}
		<path d="M4 9.5v5h3.4L12 18.4V5.6L7.4 9.5H4Z" fill="currentColor" stroke="none" />
		<path d="M15.3 9.1a4.2 4.2 0 0 1 0 5.8M18 6.4a8 8 0 0 1 0 11.2" />
	{:else if name === 'mute'}
		<path d="M4 9.5v5h3.4L12 18.4V5.6L7.4 9.5H4Z" fill="currentColor" stroke="none" />
		<path d="m15.6 9.4 5 5m0-5-5 5" />
	{:else if name === 'plus'}
		<path d="M12 5v14M5 12h14" />
	{:else if name === 'sparkle'}
		<path d="M12 3l1.8 5.2L19 10l-5.2 1.8L12 17l-1.8-5.2L5 10l5.2-1.8L12 3Z" />
	{:else if name === 'heart'}
		<path
			fill={filled ? 'currentColor' : 'none'}
			d="M20.7 5.2a5.6 5.6 0 0 0-7.9 0L12 6l-.8-.8a5.6 5.6 0 0 0-7.9 7.9L12 21.8l8.7-8.7a5.6 5.6 0 0 0 0-7.9Z"
		/>
	{:else if name === 'download'}
		<path d="M12 3v12m-5-5 5 5 5-5M4 16v4h16v-4" />
	{:else if name === 'album'}
		<circle cx="12" cy="12" r="8.4" />
		<circle cx="12" cy="12" r="2.2" />
	{:else if name === 'artist'}
		<circle cx="12" cy="8.4" r="3.3" />
		<path d="M5.4 20.2c.6-3.6 3.2-5.7 6.6-5.7s6 2.1 6.6 5.7" />
	{:else if name === 'genre'}
		<path d="M4.3 10.2V5.5a1.2 1.2 0 0 1 1.2-1.2h4.7l9.5 9.5-5.9 5.9z" />
		<circle cx="8.3" cy="8.3" r="1.15" fill="currentColor" stroke="none" />
	{:else if name === 'close'}
		<path d="m6 6 12 12M18 6 6 18" />
	{:else if name === 'refresh'}
		<path d="M20 12a8 8 0 1 1-2.8-6.1L20 8.4" />
		<path d="M20 3.8v4.6h-4.6" />
	{:else if name === 'check'}
		<path d="m5 12.6 4.2 4.2L19 6.8" />
	{:else if name === 'chevron-left'}
		<path d="M14.5 5.5 8 12l6.5 6.5" />
	{:else if name === 'chevron-right'}
		<path d="M9.5 5.5 16 12l-6.5 6.5" />
	{:else if name === 'chevron-down'}
		<path d="m6 9.5 6 6 6-6" />
	{:else if name === 'chevron-up'}
		<path d="m6 14.5 6-6 6 6" />
	{:else if name === 'eye'}
		<path d="M2.5 12S6 5.2 12 5.2s9.5 6.8 9.5 6.8-3.5 6.8-9.5 6.8-9.5-6.8-9.5-6.8Z" />
		<circle cx="12" cy="12" r="3" />
	{:else if name === 'eye-off'}
		<path d="M10.6 6.1A9.8 9.8 0 0 1 12 5.2c6 0 9.5 6.8 9.5 6.8a17 17 0 0 1-2.7 3.4M6.4 6.9A16.9 16.9 0 0 0 2.5 12S6 18.8 12 18.8c1.2 0 2.3-.3 3.3-.7" />
		<path d="M9.9 9.9a3 3 0 0 0 4.2 4.2M4 4l16 16" />
	{:else if name === 'more'}
		<circle cx="5.5" cy="12" r="1.35" fill="currentColor" stroke="none" />
		<circle cx="12" cy="12" r="1.35" fill="currentColor" stroke="none" />
		<circle cx="18.5" cy="12" r="1.35" fill="currentColor" stroke="none" />
	{:else if name === 'devices'}
		<rect x="5" y="3" width="14" height="18" rx="3" />
		<circle cx="12" cy="14" r="3.2" />
		<path d="M9.5 7.2h5" />
	{:else if name === 'phone'}
		<rect x="7" y="3" width="10" height="18" rx="2.4" />
		<path d="M10.8 18h2.4" />
	{:else if name === 'tablet'}
		<rect x="5" y="3" width="14" height="18" rx="2.4" />
		<path d="M10.8 18h2.4" />
	{:else if name === 'computer'}
		<rect x="3" y="4.5" width="18" height="12" rx="2" />
		<path d="M9 20.5h6M12 16.5v4" />
	{/if}
</svg>
