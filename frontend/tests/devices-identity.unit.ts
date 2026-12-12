import assert from 'node:assert/strict';
import { test } from 'node:test';
import {
	androidModel,
	detectBrave,
	deviceIdentity,
	isStandalone,
	registrationIdentity,
	type NavigatorLike
} from '../src/lib/devices/identity.ts';

const mm = (matches: boolean) => () => ({ matches });

function uaNav(userAgent: string, extra: Partial<NavigatorLike> = {}): NavigatorLike {
	return { userAgent, screen: { width: 1440, height: 900 }, ...extra };
}

test('iPhone Safari in a tab derives Safari on iPhone (phone)', () => {
	const nav = uaNav(
		'Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Mobile/15E148 Safari/604.1',
		{ platform: 'iPhone', maxTouchPoints: 5 }
	);
	const id = deviceIdentity(nav, mm(false));
	assert.equal(id.name, 'Safari on iPhone');
	assert.equal(id.kind, 'phone');
	assert.equal(id.standalone, false);
});

test('installed iPhone PWA derives Buzz on iPhone (standalone)', () => {
	const nav = uaNav(
		'Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Mobile/15E148 Safari/604.1',
		{ platform: 'iPhone', standalone: true }
	);
	const id = deviceIdentity(nav, mm(true));
	assert.equal(id.name, 'Buzz on iPhone');
	assert.equal(id.standalone, true);
});

test('iPadOS desktop mode (Macintosh + touch) is an iPad tablet', () => {
	const nav = uaNav(
		'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Safari/605.1.15',
		{ platform: 'MacIntel', maxTouchPoints: 5, screen: { width: 1180, height: 820 } }
	);
	const id = deviceIdentity(nav, mm(false));
	assert.equal(id.name, 'Safari on iPad');
	assert.equal(id.kind, 'tablet');
});

test('Mac without touch points stays a Mac computer', () => {
	const nav = uaNav(
		'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Safari/605.1.15',
		{ platform: 'MacIntel', maxTouchPoints: 0 }
	);
	assert.equal(deviceIdentity(nav, mm(false)).name, 'Safari on Mac');
	assert.equal(deviceIdentity(nav, mm(false)).kind, 'computer');
});

test('desktop Chrome on Mac/Windows/Linux', () => {
	const chrome = (os: string) =>
		uaNav(
			`Mozilla/5.0 (${os}) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36`,
			{ platform: os.split(';')[0].trim() }
		);
	assert.equal(deviceIdentity(chrome('Macintosh; Intel Mac OS X 10_15_7'), mm(false)).name, 'Chrome on Mac');
	assert.equal(deviceIdentity(chrome('Windows NT 10.0; Win64; x64'), mm(false)).name, 'Chrome on Windows');
	assert.equal(deviceIdentity(chrome('X11; Linux x86_64'), mm(false)).name, 'Chrome on Linux');
});

test('Edge, Opera and Samsung Internet win over Chrome in UA order', () => {
	const edge = uaNav('Mozilla/5.0 (Windows NT 10.0) AppleWebKit/537.36 Chrome/126.0.0.0 Safari/537.36 Edg/126.0.0.0', { platform: 'Win32' });
	assert.equal(deviceIdentity(edge, mm(false)).name, 'Edge on Windows');
	const opera = uaNav('Mozilla/5.0 (Windows NT 10.0) AppleWebKit/537.36 Chrome/126.0.0.0 Safari/537.36 OPR/111.0.0.0', { platform: 'Win32' });
	assert.equal(deviceIdentity(opera, mm(false)).name, 'Opera on Windows');
	const samsung = uaNav('Mozilla/5.0 (Linux; Android 14) AppleWebKit/537.36 Chrome/126.0.0.0 Mobile Safari/537.36 SamsungBrowser/25.0', { platform: 'Linux armv8l' });
	assert.equal(deviceIdentity(samsung, mm(false)).name, 'Samsung Internet on Android phone');
});

test('Firefox (desktop and FxiOS) derives Firefox', () => {
	const ff = uaNav('Mozilla/5.0 (X11; Linux x86_64; rv:128.0) Gecko/20100101 Firefox/128.0', { platform: 'Linux x86_64' });
	assert.equal(deviceIdentity(ff, mm(false)).name, 'Firefox on Linux');
	const fxios = uaNav('Mozilla/5.0 (iPhone; CPU iPhone OS 17_0) Gecko/20100101 FxiOS/128.0 Mobile/15E148 Safari/605.1.15', { platform: 'iPhone' });
	assert.equal(deviceIdentity(fxios, mm(false)).name, 'Firefox on iPhone');
});

test('Chrome on iOS (CriOS) derives Chrome', () => {
	const nav = uaNav('Mozilla/5.0 (iPhone; CPU iPhone OS 17_0) AppleWebKit/605.1.15 CriOS/126.0.0.0 Mobile/15E148 Safari/604.1', { platform: 'iPhone' });
	assert.equal(deviceIdentity(nav, mm(false)).name, 'Chrome on iPhone');
});

test('userAgentData platform + brands drive the label on Chromium', () => {
	const nav: NavigatorLike = {
		userAgent: 'Mozilla/5.0totally-opaque',
		userAgentData: {
			platform: 'macOS',
			mobile: false,
			brands: [
				{ brand: 'Not A Brand', version: '8' },
				{ brand: 'Chromium', version: '126' },
				{ brand: 'Google Chrome', version: '126' }
			]
		},
		screen: { width: 1440, height: 900 }
	};
	const id = deviceIdentity(nav, mm(false));
	assert.equal(id.name, 'Chrome on Mac');
	assert.equal(id.kind, 'computer');
});

test('every GREASE decoy spelling is ignored wherever it sits in the brand list', () => {
	const decoys = ['Not A Brand', 'Not/A)Brand', 'Not;A=Brand', 'Not_A Brand', 'Not)A;Brand', 'Not.A/Brand', 'Not=A?Brand'];
	for (const decoy of decoys) {
		for (const order of [0, 1, 2]) {
			const list = [
				{ brand: 'Chromium', version: '126' },
				{ brand: 'Google Chrome', version: '126' }
			];
			list.splice(order, 0, { brand: decoy, version: '24' });
			const nav: NavigatorLike = {
				userAgent: 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 Chrome/126.0.0.0 Safari/537.36',
				userAgentData: { platform: 'macOS', mobile: false, brands: list },
				screen: { width: 1440, height: 900 }
			};
			assert.equal(deviceIdentity(nav, mm(false)).name, 'Chrome on Mac', `${decoy} at ${order}`);
		}
	}
});

test('a decoy plus Chromium alone falls back to the user agent, never to the decoy', () => {
	for (const decoy of ['Not/A)Brand', 'Not A;Brand', 'Not_A Brand']) {
		const nav: NavigatorLike = {
			userAgent: 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 Chrome/126.0.0.0 Safari/537.36',
			userAgentData: {
				platform: 'macOS',
				mobile: false,
				brands: [
					{ brand: decoy, version: '24' },
					{ brand: 'Chromium', version: '126' }
				]
			},
			screen: { width: 1440, height: 900 }
		};
		const name = deviceIdentity(nav, mm(false)).name;
		assert.equal(name, 'Chrome on Mac');
		assert.doesNotMatch(name, /not/i);
	}
});

test('an unfamiliar real brand is used by name and the decoy is not', () => {
	const nav: NavigatorLike = {
		userAgent: 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 Chrome/126.0.0.0 Safari/537.36',
		userAgentData: {
			platform: 'macOS',
			mobile: false,
			brands: [
				{ brand: 'Not/A)Brand', version: '24' },
				{ brand: 'Chromium', version: '126' },
				{ brand: 'Vivaldi', version: '6' }
			]
		},
		screen: { width: 1440, height: 900 }
	};
	assert.equal(deviceIdentity(nav, mm(false)).name, 'Vivaldi on Mac');
});

test('Edge brand beats Chromium in userAgentData.brands', () => {
	const nav: NavigatorLike = {
		userAgentData: {
			platform: 'Windows',
			mobile: false,
			brands: [
				{ brand: 'Chromium', version: '126' },
				{ brand: 'Microsoft Edge', version: '126' }
			]
		},
		screen: { width: 1440, height: 900 }
	};
	assert.equal(deviceIdentity(nav, mm(false)).name, 'Edge on Windows');
});

test('Android phone vs tablet from the Mobile token', () => {
	const phone = uaNav('Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 Chrome/126.0.0.0 Mobile Safari/537.36', { platform: 'Linux armv8l' });
	assert.equal(deviceIdentity(phone, mm(false)).name, 'Chrome on Android phone');
	assert.equal(deviceIdentity(phone, mm(false)).kind, 'phone');
	const tablet = uaNav('Mozilla/5.0 (Linux; Android 14) AppleWebKit/537.36 Chrome/126.0.0.0 Safari/537.36', { platform: 'Linux armv8l' });
	assert.equal(deviceIdentity(tablet, mm(false)).name, 'Chrome on Android tablet');
	assert.equal(deviceIdentity(tablet, mm(false)).kind, 'tablet');
});

test('Android model from getHighEntropyValues names the device', async () => {
	const nav: NavigatorLike = uaNav('Mozilla/5.0 (Linux; Android 14) Chrome/126.0.0.0 Mobile Safari/537.36', {
		userAgentData: {
			platform: 'Android',
			mobile: true,
			getHighEntropyValues: async () => ({ model: 'Pixel 8' })
		}
	});
	const model = await androidModel(nav);
	assert.equal(model, 'Pixel 8');
	assert.equal(deviceIdentity(nav, mm(false), model).name, 'Chrome on Pixel 8');
	// Without a model the form-factor fallback still names the device.
	assert.equal(deviceIdentity(nav, mm(false)).name, 'Chrome on Android phone');
});

test('Android model empty/throwing falls back without hanging', async () => {
	const empty: NavigatorLike = {
		userAgentData: {
			platform: 'Android',
			mobile: true,
			getHighEntropyValues: async () => ({ model: '  ' })
		}
	};
	assert.equal(await androidModel(empty), null);
	const throwing: NavigatorLike = {
		userAgentData: {
			getHighEntropyValues: async () => {
				throw new Error('denied');
			}
		}
	};
	assert.equal(await androidModel(throwing), null);
	assert.equal(await androidModel({}), null);
});

test('unknown browser/platform falls back to This device', () => {
	const id = deviceIdentity({ userAgent: 'curl/8.0' }, mm(false));
	assert.equal(id.name, 'This device');
	assert.equal(id.kind, 'computer');
	assert.equal(id.standalone, false);
});

test('standalone detection: media query, navigator.standalone, neither', () => {
	assert.equal(isStandalone({}, mm(true)), true);
	assert.equal(isStandalone({ standalone: true }, mm(false)), true);
	assert.equal(isStandalone({}, mm(false)), false);
	assert.equal(isStandalone({}, null), false);
	assert.equal(isStandalone({}, () => { throw new Error('stub'); }), false);
});

test('names are stripped of control characters and truncated to 40', () => {
	const nav: NavigatorLike = {
		userAgentData: {
			platform: 'Android',
			mobile: true,
			getHighEntropyValues: async () => ({ model: `Pix\u0001el\t${'x'.repeat(60)}` })
		}
	};
	const id = deviceIdentity(nav, mm(false), `Pix\u0001el\t${'x'.repeat(60)}`);
	assert.ok(id.name.length <= 40);
	assert.ok(!/[\u0000-\u001f]/.test(id.name));
});

test('the label is deterministic across calls on the same navigator', () => {
	const nav = uaNav('Mozilla/5.0 (Macintosh) AppleWebKit/537.36 Chrome/126.0.0.0 Safari/537.36', { platform: 'MacIntel' });
	assert.deepEqual(deviceIdentity(nav, mm(false)), deviceIdentity(nav, mm(false)));
});

/**
 * Corpus of real-world user-agent strings and UA Client Hints brand lists.
 * Sources consulted Dec 2026:
 * - MDN "Browser detection using the user agent string" (token table:
 *   Firefox/, Chrome/, Safari/, OPR/, Mobile Safari) — developer.mozilla.org
 * - DeviceAtlas "List of User-Agent strings" / Jake Bathman's gist of major
 *   UAs (EdgiOS, OPR, Vivaldi/, FxiOS spellings) — deviceatlas.com/blog,
 *   gist.github.com/jakebathman/e57bad07fae95f4776f2588c919777d7
 * - Microsoft Edge token system (Edg desktop, EdgA Android, EdgiOS iOS) —
 *   testmuai.com/latest-version/edge-user-agents
 * - Brave: UA identical to Chrome; brands name Brave and
 *   navigator.brave.isBrave() is the official probe — blog.castle.io,
 *   ctrl.blog/entry/brave-user-agent-detection.html
 * - Vivaldi reverses its UA for compatibility (now Chrome-identical except
 *   a few sites; older builds append Vivaldi/) — vivaldi.com/blog/user-agent-changes
 * - Arc sends only a Chromium brand / Chrome UA (indistinguishable from
 *   Chrome on the web platform) — nielsleenheer.com/articles/2024/should-we-rely-on-browser-detection,
 *   Asymptote-Labs agent-beacon browser-extension-chromium doc
 * - iPadOS desktop-class browsing reports a Macintosh UA with touch —
 *   Apple Safari 7.0 release notes pattern, live iPadOS behaviour.
 * Apple-Silicon Macs always report "Intel Mac OS X 10_15_7" (frozen token),
 * so Mac labels never claim a CPU. Windows ARM reports Win64/x64 in the UA
 * for compatibility and Win64; ARM64 in some builds — both are Windows here.
 */
const CORPUS: Array<{
	name: string;
	ua: string;
	extra?: Partial<NavigatorLike>;
	standalone?: boolean;
	expected: string;
	kind: 'phone' | 'tablet' | 'computer';
}> = [
	{
		name: 'Chrome on macOS (reduced UA + brands)',
		ua: 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/139.0.0.0 Safari/537.36',
		extra: {
			platform: 'MacIntel',
			maxTouchPoints: 0,
			userAgentData: {
				platform: 'macOS',
				mobile: false,
				brands: [
					{ brand: 'Not?A;Brand', version: '99' },
					{ brand: 'Chromium', version: '139' },
					{ brand: 'Google Chrome', version: '139' }
				]
			}
		},
		expected: 'Chrome on Mac',
		kind: 'computer'
	},
	{
		name: 'Chrome on Windows 11',
		ua: 'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/139.0.0.0 Safari/537.36',
		extra: { platform: 'Win32' },
		expected: 'Chrome on Windows',
		kind: 'computer'
	},
	{
		name: 'Chrome on Windows ARM64',
		ua: 'Mozilla/5.0 (Windows NT 10.0; Win64; ARM64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/139.0.0.0 Safari/537.36',
		extra: { platform: 'Win32' },
		expected: 'Chrome on Windows',
		kind: 'computer'
	},
	{
		name: 'Chrome on Linux',
		ua: 'Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/139.0.0.0 Safari/537.36',
		extra: { platform: 'Linux x86_64' },
		expected: 'Chrome on Linux',
		kind: 'computer'
	},
	{
		name: 'Chrome on ChromeOS',
		ua: 'Mozilla/5.0 (X11; CrOS x86_64 14541.0.0) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/139.0.0.0 Safari/537.36',
		extra: { platform: 'Linux x86_64' },
		expected: 'Chrome on ChromeOS',
		kind: 'computer'
	},
	{
		name: 'Edge on Windows (Edg token)',
		ua: 'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/139.0.0.0 Safari/537.36 Edg/139.0.0.0',
		extra: { platform: 'Win32' },
		expected: 'Edge on Windows',
		kind: 'computer'
	},
	{
		name: 'Edge on Android (EdgA token)',
		ua: 'Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/139.0.0.0 Mobile Safari/537.36 EdgA/139.0.0.0',
		extra: { platform: 'Linux armv8l' },
		expected: 'Edge on Android phone',
		kind: 'phone'
	},
	{
		name: 'Edge on iPhone (EdgiOS token)',
		ua: 'Mozilla/5.0 (iPhone; CPU iPhone OS 26_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/26.0 EdgiOS/150.0.4078.65 Mobile/15E148 Safari/604.1',
		extra: { platform: 'iPhone' },
		expected: 'Edge on iPhone',
		kind: 'phone'
	},
	{
		name: 'Opera on Windows (OPR token)',
		ua: 'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/139.0.0.0 Safari/537.36 OPR/123.0.0.0',
		extra: { platform: 'Win32' },
		expected: 'Opera on Windows',
		kind: 'computer'
	},
	{
		name: 'Opera on Android (OPR + Mobile)',
		ua: 'Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/139.0.0.0 Mobile Safari/537.36 OPR/83.0.0.0',
		extra: { platform: 'Linux armv8l' },
		expected: 'Opera on Android phone',
		kind: 'phone'
	},
	{
		name: 'Opera on iPhone (OPiOS token)',
		ua: 'Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 OPiOS/120.0.0.0 Mobile/15E148 Safari/605.1.15',
		extra: { platform: 'iPhone' },
		expected: 'Opera on iPhone',
		kind: 'phone'
	},
	{
		name: 'Samsung Internet on Android',
		ua: 'Mozilla/5.0 (Linux; Android 14) AppleWebKit/537.36 (KHTML, like Gecko) SamsungBrowser/27.0 Chrome/134.0.6998.135 Mobile Safari/537.36',
		extra: { platform: 'Linux armv8l' },
		expected: 'Samsung Internet on Android phone',
		kind: 'phone'
	},
	{
		name: 'Firefox on Windows',
		ua: 'Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:145.0) Gecko/20100101 Firefox/145.0',
		extra: { platform: 'Win32' },
		expected: 'Firefox on Windows',
		kind: 'computer'
	},
	{
		name: 'Firefox on macOS',
		ua: 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10.15; rv:145.0) Gecko/20100101 Firefox/145.0',
		extra: { platform: 'MacIntel', maxTouchPoints: 0 },
		expected: 'Firefox on Mac',
		kind: 'computer'
	},
	{
		name: 'Firefox on Linux',
		ua: 'Mozilla/5.0 (X11; Linux x86_64; rv:145.0) Gecko/20100101 Firefox/145.0',
		extra: { platform: 'Linux x86_64' },
		expected: 'Firefox on Linux',
		kind: 'computer'
	},
	{
		name: 'Firefox on Android',
		ua: 'Mozilla/5.0 (Android 15; Mobile; rv:145.0) Gecko/145.0 Firefox/145.0',
		extra: { platform: 'Linux armv8l' },
		expected: 'Firefox on Android phone',
		kind: 'phone'
	},
	{
		name: 'Firefox on iPad',
		ua: 'Mozilla/5.0 (iPad; CPU OS 17_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) FxiOS/145.0 Mobile/15E148 Safari/605.1.15',
		extra: { platform: 'iPad' },
		expected: 'Firefox on iPad',
		kind: 'tablet'
	},
	{
		name: 'Safari on macOS',
		ua: 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/26.0 Safari/605.1.15',
		extra: { platform: 'MacIntel', maxTouchPoints: 0 },
		expected: 'Safari on Mac',
		kind: 'computer'
	},
	{
		name: 'Safari on iPhone',
		ua: 'Mozilla/5.0 (iPhone; CPU iPhone OS 26_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/26.0 Mobile/15E148 Safari/604.1',
		extra: { platform: 'iPhone', maxTouchPoints: 5 },
		expected: 'Safari on iPhone',
		kind: 'phone'
	},
	{
		name: 'Safari on iPod touch',
		ua: 'Mozilla/5.0 (iPod touch; CPU iPhone OS 15_7 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/15.7 Mobile/15E148 Safari/604.1',
		extra: { platform: 'iPod touch', maxTouchPoints: 5 },
		expected: 'Safari on iPod touch',
		kind: 'phone'
	},
	{
		name: 'Safari on iPad (classic iPad UA)',
		ua: 'Mozilla/5.0 (iPad; CPU OS 17_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Mobile/15E148 Safari/604.1',
		extra: { platform: 'iPad', maxTouchPoints: 5 },
		expected: 'Safari on iPad',
		kind: 'tablet'
	},
	{
		name: 'iPadOS desktop-class UA (Macintosh + touch) is an iPad',
		ua: 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/26.0 Safari/605.1.15',
		extra: { platform: 'MacIntel', maxTouchPoints: 5, screen: { width: 1180, height: 820 } },
		expected: 'Safari on iPad',
		kind: 'tablet'
	},
	{
		name: 'Chrome on iPhone (CriOS)',
		ua: 'Mozilla/5.0 (iPhone; CPU iPhone OS 26_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) CriOS/139.0.7258.66 Mobile/15E148 Safari/604.1',
		extra: { platform: 'iPhone' },
		expected: 'Chrome on iPhone',
		kind: 'phone'
	},
	{
		name: 'Chrome on iPad (CriOS)',
		ua: 'Mozilla/5.0 (iPad; CPU OS 26_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) CriOS/139.0.7258.66 Mobile/15E148 Safari/604.1',
		extra: { platform: 'iPad' },
		expected: 'Chrome on iPad',
		kind: 'tablet'
	},
	{
		name: 'Chrome on Android phone (reduced UA, Android 10; K)',
		ua: 'Mozilla/5.0 (Linux; Android 10; K) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/139.0.0.0 Mobile Safari/537.36',
		extra: { platform: 'Linux armv8l' },
		expected: 'Chrome on Android phone',
		kind: 'phone'
	},
	{
		name: 'Chrome on Android tablet (no Mobile token)',
		ua: 'Mozilla/5.0 (Linux; Android 14; SM-X710) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/139.0.0.0 Safari/537.36',
		extra: { platform: 'Linux armv8l' },
		expected: 'Chrome on Android tablet',
		kind: 'tablet'
	},
	{
		name: 'DuckDuckGo on Android',
		ua: 'Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/139.0.0.0 Mobile Safari/537.36 DuckDuckGo/5',
		extra: { platform: 'Linux armv8l' },
		expected: 'DuckDuckGo on Android phone',
		kind: 'phone'
	},
	{
		name: 'DuckDuckGo on iPhone',
		ua: 'Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 DuckDuckGo/7.100.0 Mobile/15E148 Safari/605.1.15',
		extra: { platform: 'iPhone' },
		expected: 'DuckDuckGo on iPhone',
		kind: 'phone'
	},
	{
		name: 'Yandex on Windows (YaBrowser token)',
		ua: 'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/139.0.0.0 Safari/537.36 YaBrowser/26.6.0.418',
		extra: { platform: 'Win32' },
		expected: 'Yandex on Windows',
		kind: 'computer'
	},
	{
		name: 'Vivaldi with its legacy UA token',
		ua: 'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/139.0.0.0 Safari/537.36 Vivaldi/7.9.3875.56',
		extra: { platform: 'Win32' },
		expected: 'Vivaldi on Windows',
		kind: 'computer'
	},
	{
		name: 'Vivaldi today claims Chrome brands (indistinguishable)',
		ua: 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/139.0.0.0 Safari/537.36',
		extra: {
			platform: 'MacIntel',
			userAgentData: {
				platform: 'macOS',
				mobile: false,
				brands: [
					{ brand: 'Not?A;Brand', version: '99' },
					{ brand: 'Chromium', version: '139' },
					{ brand: 'Google Chrome', version: '139' }
				]
			}
		},
		expected: 'Chrome on Mac',
		kind: 'computer'
	},
	{
		name: 'Arc claims only Chromium (indistinguishable from Chrome)',
		ua: 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/139.0.0.0 Safari/537.36',
		extra: {
			platform: 'MacIntel',
			userAgentData: {
				platform: 'macOS',
				mobile: false,
				brands: [{ brand: 'Chromium', version: '139' }]
			}
		},
		expected: 'Chrome on Mac',
		kind: 'computer'
	},
	{
		name: 'Brave named in brands (modern Brave)',
		ua: 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/139.0.0.0 Safari/537.36',
		extra: {
			platform: 'MacIntel',
			userAgentData: {
				platform: 'macOS',
				mobile: false,
				brands: [
					{ brand: 'Not;A=Brand', version: '99' },
					{ brand: 'Chromium', version: '139' },
					{ brand: 'Brave', version: '139' }
				]
			}
		},
		expected: 'Brave on Mac',
		kind: 'computer'
	},
	{
		name: 'Instagram in-app webview on Android',
		ua: 'Mozilla/5.0 (Linux; Android 13; Pixel 7 Build/TQ2A.230305) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/139.0.0.0 Mobile Safari/537.36 Instagram 320.0.0.31.113 Android (34/14; 420dpi; 1080x2280; Google; Pixel 7; panther; panther; en_US; 611589092)',
		extra: { platform: 'Linux armv8l' },
		expected: 'Instagram on Android phone',
		kind: 'phone'
	},
	{
		name: 'Facebook in-app webview on iPhone (FBAN/FBAV)',
		ua: 'Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Mobile/15E148 Safari/604.1 FBAN/FBIOS;FBAV/450.0.0.44.109;FBBV/640958163;FBDV/iPhone15,2;FBMD/iPhone;FBSN/iOS;FBSV/17.0;FBSS/3;FBID/phone;FBLC/en_US;FBOP/5;FBRV/640958163',
		extra: { platform: 'iPhone' },
		expected: 'Facebook on iPhone',
		kind: 'phone'
	},
	{
		name: 'LINE in-app webview on Android',
		ua: 'Mozilla/5.0 (Linux; Android 13; Pixel 7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/139.0.0.0 Mobile Safari/537.36 Line/14.0.0',
		extra: { platform: 'Linux armv8l' },
		expected: 'LINE on Android phone',
		kind: 'phone'
	},
	{
		name: 'installed PWA on Mac (standalone)',
		ua: 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/139.0.0.0 Safari/537.36',
		extra: { platform: 'MacIntel', maxTouchPoints: 0 },
		standalone: true,
		expected: 'Buzz on Mac',
		kind: 'computer'
	},
	{
		name: 'installed PWA on Android phone (standalone)',
		ua: 'Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/139.0.0.0 Mobile Safari/537.36',
		extra: { platform: 'Linux armv8l' },
		standalone: true,
		expected: 'Buzz on Android phone',
		kind: 'phone'
	}
];

test('corpus: every real UA derives its exact label and kind', () => {
	for (const row of CORPUS) {
		const nav = uaNav(row.ua, row.extra ?? {});
		const id = deviceIdentity(nav, mm(row.standalone === true));
		assert.equal(id.name, row.expected, row.name);
		assert.equal(id.kind, row.kind, row.name);
		assert.equal(id.standalone, row.standalone === true, row.name);
	}
});

test('corpus property: labels stay inside the charset and 40 chars', () => {
	const hostile: NavigatorLike[] = [
		...CORPUS.map((row) => uaNav(row.ua, row.extra ?? {})),
		{
			userAgentData: {
				platform: 'Android',
				mobile: true,
				brands: [{ brand: 'Evil;Brand/=*', version: '1' }],
				getHighEntropyValues: async () => ({ model: 'SM-S928B/DS+😀\u0001\tXYZ' })
			}
		},
		{ userAgent: 'Mozilla/5.0 (Linux; Android 14) Chrome/139 Mobile Safari', userAgentData: { platform: 'Android', mobile: true, brands: [{ brand: 'Not.A/Brand' }, { brand: 'Chromium' }] } },
		{}
	];
	for (const nav of hostile) {
		const id = deviceIdentity(nav, mm(false), 'SM-S928B/DS+😀\u0001\tXYZ');
		assert.ok(id.name.length <= 40, JSON.stringify(id.name));
		assert.match(id.name, /^[\p{L}\p{N} ()-]*$/u, JSON.stringify(id.name));
		assert.ok(!id.name.startsWith(' ') && !id.name.endsWith(' ') && !id.name.includes('  '), JSON.stringify(id.name));
	}
});

test('Brave: sync label is Chrome, async probe refines to Brave', async () => {
	const nav = uaNav(
		'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/139.0.0.0 Safari/537.36',
		{ platform: 'Win32', brave: { isBrave: async () => true } }
	);
	assert.equal(deviceIdentity(nav, mm(false)).name, 'Chrome on Windows');
	assert.equal(await detectBrave(nav), true);
	assert.equal((await registrationIdentity(nav, mm(false))).name, 'Brave on Windows');
});

test('Brave: a slow, throwing or absent probe falls back to Chrome quietly', async () => {
	const base = 'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/139.0.0.0 Safari/537.36';
	const slow = uaNav(base, { platform: 'Win32', brave: { isBrave: () => new Promise<boolean>(() => {}) } });
	assert.equal(await detectBrave(slow, 20), false);
	assert.equal((await registrationIdentity(slow, mm(false), null, 20)).name, 'Chrome on Windows');
	const throwing = uaNav(base, {
		platform: 'Win32',
		brave: { isBrave: async () => { throw new Error('nope'); } }
	});
	assert.equal(await detectBrave(throwing), false);
	const absent = uaNav(base, { platform: 'Win32' });
	assert.equal(await detectBrave(absent), false);
	assert.equal((await registrationIdentity(absent, mm(false))).name, 'Chrome on Windows');
});

test('Brave: an installed PWA keeps its Music label', async () => {
	const nav = uaNav(
		'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 Chrome/139.0.0.0 Safari/537.36',
		{ platform: 'MacIntel', brave: { isBrave: async () => true } }
	);
	const id = await registrationIdentity(nav, mm(true));
	assert.equal(id.name, 'Buzz on Mac');
	assert.equal(id.standalone, true);
});
