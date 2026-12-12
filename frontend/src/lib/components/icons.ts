export type IconName =
	| 'home'
	| 'search'
	| 'library'
	| 'radio'
	| 'queue'
	| 'settings'
	| 'play'
	| 'pause'
	| 'previous'
	| 'next'
	| 'shuffle'
	| 'repeat'
	| 'volume'
	| 'mute'
	| 'plus'
	| 'sparkle'
	| 'heart'
	| 'download'
	| 'album'
	| 'artist'
	| 'genre'
	| 'close'
	| 'refresh'
	| 'check'
	| 'chevron-left'
	| 'chevron-right'
	| 'chevron-down'
	| 'chevron-up'
	| 'eye'
	| 'eye-off'
	| 'more'
	| 'devices'
	| 'phone'
	| 'tablet'
	| 'computer';

export const ICON_LABELS: Record<IconName, string> = {
	home: 'Home',
	search: 'Search',
	library: 'Library',
	radio: 'Radio',
	queue: 'Queue',
	settings: 'Settings',
	play: 'Play',
	pause: 'Pause',
	previous: 'Previous',
	next: 'Next',
	shuffle: 'Shuffle',
	repeat: 'Repeat',
	volume: 'Volume',
	mute: 'Mute',
	plus: 'Add',
	sparkle: 'Similar',
	heart: 'Liked',
	download: 'Download',
	album: 'Album',
	artist: 'Artist',
	genre: 'Genre',
	close: 'Close',
	refresh: 'Refresh',
	check: 'Selected',
	'chevron-left': 'Back',
	'chevron-right': 'Forward',
	'chevron-down': 'Expand',
	'chevron-up': 'Now Playing',
	eye: 'Show password',
	'eye-off': 'Hide password',
	more: 'More',
	devices: 'Devices',
	phone: 'Phone',
	tablet: 'Tablet',
	computer: 'Computer'
};
