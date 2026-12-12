import { createHash } from 'node:crypto';
import type { BrowserContext, Page } from '@playwright/test';

/**
 * The page policy the Go server sends, for runs where it does not: vite
 * preview adds no headers. The directives are read from
 * backend/internal/web/web.go by csp-shell.unit.ts, which fails if they drift.
 */
export const CSP_HEAD =
	"default-src 'self'; base-uri 'self'; form-action 'self'; frame-ancestors 'none'; object-src 'none'; ";
export const CSP_TAIL =
	"; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; media-src 'self' blob:; " +
	"connect-src 'self'; font-src 'self'; worker-src 'self' blob:";

/** Bodies of every <script> without a src, as a browser hashes them. */
export function inlineScriptBodies(html: string): string[] {
	const bodies: string[] = [];
	for (const match of html.matchAll(/<script(\s[^>]*)?>([\s\S]*?)<\/script>/gi)) {
		if (/\ssrc\s*=/i.test(match[1] ?? '')) continue;
		bodies.push(match[2]);
	}
	return bodies;
}

export function shellPolicy(html: string): string {
	const sources = new Set(
		inlineScriptBodies(html).map(
			(body) => `'sha256-${createHash('sha256').update(body).digest('base64')}'`
		)
	);
	return `${CSP_HEAD}script-src 'self'${[...sources].map((source) => ` ${source}`).join('')}${CSP_TAIL}`;
}

/** Give every HTML document the same hash policy the Go server would. */
export async function enforceShellCsp(context: BrowserContext): Promise<void> {
	await context.route('**/*', async (route) => {
		if (route.request().resourceType() !== 'document') return route.fallback();
		const response = await route.fetch();
		const body = await response.text();
		const headers = { ...response.headers() };
		delete headers['content-encoding'];
		delete headers['content-length'];
		headers['content-security-policy'] = shellPolicy(body);
		return route.fulfill({ status: response.status(), headers, body });
	});
}

export interface CspWatch {
	/** Every policy violation and every browser message about one, so far. */
	violations: () => Promise<string[]>;
	/** The policies the page's documents arrived with. */
	policies: string[];
}

/** Record securitypolicyviolation events, CSP console errors, and document policies. */
export async function watchCsp(page: Page): Promise<CspWatch> {
	const messages: string[] = [];
	const policies: string[] = [];
	await page.addInitScript(() => {
		const w = window as unknown as { __cspViolations: string[] };
		w.__cspViolations = [];
		document.addEventListener('securitypolicyviolation', (event) => {
			w.__cspViolations.push(
				`${event.violatedDirective} blocked ${event.blockedURI || 'inline'} at ${event.sourceFile || location.pathname}:${event.lineNumber}`
			);
		});
	});
	page.on('console', (message) => {
		const text = message.text();
		if (/Content Security Policy|Refused to (execute|load|apply|connect)/i.test(text)) messages.push(text);
	});
	page.on('response', (response) => {
		if (response.request().resourceType() !== 'document') return;
		const policy = response.headers()['content-security-policy'];
		if (policy) policies.push(policy);
	});
	return {
		policies,
		violations: async () => {
			const inPage = await page
				.evaluate(() => (window as unknown as { __cspViolations?: string[] }).__cspViolations ?? [])
				.catch(() => [] as string[]);
			return [...messages, ...inPage];
		}
	};
}
