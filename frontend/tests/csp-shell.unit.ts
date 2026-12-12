import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { test } from 'node:test';
import { CSP_HEAD, CSP_TAIL, inlineScriptBodies, shellPolicy } from './csp-shell.ts';

const goSource = readFileSync(new URL('../../backend/internal/web/web.go', import.meta.url), 'utf8');

function goConstant(name: string): string {
	const start = goSource.indexOf(`${name} = `);
	assert.ok(start >= 0, `web.go has no ${name}`);
	const rest = goSource.slice(start + name.length + 3);
	const end = rest.search(/\n\t?(cspTail|\))/);
	const literal = (end < 0 ? rest : rest.slice(0, end)).match(/"(?:[^"\\]|\\.)*"/g) ?? [];
	return literal.map((part) => JSON.parse(part) as string).join('');
}

test('the test helper builds the policy the Go server builds', () => {
	assert.equal(CSP_HEAD, goConstant('cspHead'));
	assert.equal(CSP_TAIL, goConstant('cspTail'));
});

test('the policy never allows inline script and hashes each distinct inline body once', () => {
	const html = `<script>a()</script><script src="/x.js"></script><script type="module">b()</script><script>a()</script>`;
	assert.deepEqual(inlineScriptBodies(html), ['a()', 'b()', 'a()']);
	const policy = shellPolicy(html);
	const script = /script-src ([^;]*)/.exec(policy)?.[1] ?? '';
	assert.ok(!script.includes("'unsafe-inline'"));
	assert.equal(script.match(/'sha256-/g)?.length, 2);
	assert.ok(script.startsWith("'self' "));
});
