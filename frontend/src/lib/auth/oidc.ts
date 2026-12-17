import { ApiError } from '#lib/api/client.ts';

const DEFAULT_PROVIDER = 'SSO';

const LOGIN_ERRORS: Record<string, string> = {
	oidc_unavailable: 'Single sign-on is unavailable right now.',
	oidc_cancelled: 'Single sign-on was cancelled.',
	oidc_state: 'Single sign-on expired. Try signing in again.',
	oidc_failed: 'Single sign-on failed. Try again.',
	oidc_denied: 'Single sign-on was denied for this account.',
	oidc_not_linked:
		"This single sign-on account isn't linked to a Jellyfin account yet. Sign in with your Jellyfin password, then link it in Settings.",
	oidc_relink:
		'Your linked Jellyfin sign-in is no longer valid. Sign in with your Jellyfin password, then reconnect it in Settings.',
	oidc_quick_connect_disabled:
		'Jellyfin Quick Connect is off. Turn it on to use single sign-on.'
};

const LINK_ERRORS: Record<string, string> = {
	oidc_unavailable: 'Single sign-on is unavailable right now.',
	oidc_cancelled: 'Linking was cancelled.',
	oidc_state: 'Linking expired. Try again.',
	oidc_failed: "Couldn't link single sign-on. Try again.",
	oidc_denied: 'Single sign-on was denied for this account.',
	oidc_not_linked: "This single sign-on account isn't linked yet. Try again.",
	oidc_relink: 'Single sign-on needs to be reconnected. Try again.',
	oidc_quick_connect_disabled:
		'Jellyfin Quick Connect is off. Turn it on in Jellyfin to link single sign-on.',
	quick_connect_disabled:
		'Jellyfin Quick Connect is off. Turn it on in Jellyfin to link single sign-on.',
	oidc_link_conflict:
		'That single sign-on account is already linked to another Jellyfin account.'
};

export function oidcProviderLabel(name: string | null | undefined): string {
	const trimmed = name?.trim();
	return trimmed ? trimmed : DEFAULT_PROVIDER;
}

export function oidcLoginErrorMessage(code: string | null | undefined): string {
	if (code && LOGIN_ERRORS[code]) return LOGIN_ERRORS[code];
	return "Single sign-on couldn't be completed. Try again.";
}

export function oidcLinkErrorMessage(code: string | null | undefined): string {
	if (code && LINK_ERRORS[code]) return LINK_ERRORS[code];
	return "Couldn't link single sign-on. Try again.";
}

export function oidcLinkStartErrorMessage(cause: unknown): string {
	if (cause instanceof ApiError) {
		if (cause.code === 'quick_connect_disabled' || cause.code === 'oidc_quick_connect_disabled') {
			return LINK_ERRORS.quick_connect_disabled;
		}
		return cause.message;
	}
	return "Couldn't start linking single sign-on. Try again.";
}

export function oidcStartUrl(redirect = '/'): string {
	const safe = redirect.startsWith('/') && !redirect.startsWith('//') ? redirect : '/';
	const params = new URLSearchParams({ redirect: safe });
	return `/api/v1/auth/oidc/start?${params.toString()}`;
}

/** One per line or comma-separated, trimmed, deduplicated, in entered order. */
export function parseOidcList(text: string): string[] {
	const seen = new Set<string>();
	const items: string[] = [];
	for (const part of text.split(/[\n,]+/)) {
		const item = part.trim();
		if (!item || seen.has(item)) continue;
		seen.add(item);
		items.push(item);
	}
	return items;
}

export function formatOidcList(values: string[] | null | undefined): string {
	return Array.isArray(values) ? values.join('\n') : '';
}
