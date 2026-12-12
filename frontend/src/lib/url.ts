/**
 * Keep navigation values that come from the API, storage or the queue context
 * inside this app. Only root-relative paths are accepted, so a stored value
 * like `//evil.example`, `https://evil.example` or `javascript:` can never be
 * rendered as an anchor href.
 */
export function safeInternalHref(value: unknown): string | null {
	if (typeof value !== 'string') return null;
	if (!value.startsWith('/') || value.startsWith('//')) return null;
	// Browsers treat backslashes as slashes in URLs; reject any ambiguity and
	// raw control characters rather than trying to normalise them.
	if (value.includes('\\') || /[\u0000-\u001f\u007f]/.test(value)) return null;
	return value;
}
