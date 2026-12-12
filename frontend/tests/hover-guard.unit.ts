import assert from 'node:assert/strict';
import { existsSync, readFileSync, readdirSync } from 'node:fs';
import { dirname, relative, resolve } from 'node:path';
import { test } from 'node:test';
import { fileURLToPath } from 'node:url';

/**
 * A touch tap leaves the tapped element matching :hover on phones, tablets and
 * installed PWAs. Every hover-only style must therefore sit inside a
 * hover-capable media query. This guard keeps that rule true.
 */

const frontendRoot = resolve(dirname(fileURLToPath(import.meta.url)), '..');
const scanRoots = [resolve(frontendRoot, 'src'), resolve(frontendRoot, 'static')].filter((root) =>
	existsSync(root)
);

interface StyleBlock {
	file: string;
	/** 1-based line where the block's CSS text starts. */
	line: number;
	css: string;
}

interface Offender {
	file: string;
	line: number;
	selector: string;
}

function collectFiles(dir: string): string[] {
	const files: string[] = [];
	for (const entry of readdirSync(dir, { withFileTypes: true })) {
		if (entry.name === 'node_modules' || entry.name.startsWith('.')) continue;
		const full = resolve(dir, entry.name);
		if (entry.isDirectory()) files.push(...collectFiles(full));
		else if (/\.(svelte|css|html)$/.test(entry.name)) files.push(full);
	}
	return files.sort();
}

function countNewlines(text: string): number {
	let count = 0;
	for (const char of text) if (char === '\n') count += 1;
	return count;
}

function styleBlocks(file: string): StyleBlock[] {
	const source = readFileSync(file, 'utf8');
	const relativeFile = relative(frontendRoot, file);
	if (file.endsWith('.css')) return [{ file: relativeFile, line: 1, css: source }];

	const blocks: StyleBlock[] = [];
	const pattern = /<style[^>]*>([\s\S]*?)<\/style>/g;
	for (let match = pattern.exec(source); match; match = pattern.exec(source)) {
		blocks.push({
			file: relativeFile,
			line: countNewlines(source.slice(0, match.index)) + 1,
			css: match[1]
		});
	}
	return blocks;
}

/** Replace comments with spaces so line numbers stay stable. */
function stripComments(css: string): string {
	return css.replace(/\/\*[\s\S]*?\*\//g, (comment) => comment.replace(/[^\n]/g, ' '));
}

function hoverMedia(condition: string): boolean {
	return /\(\s*(?:any-)?hover\s*:\s*hover\s*\)/.test(condition);
}

/**
 * Walk a style block and report `:hover` selectors that no active
 * `@media (hover: hover)` query covers. Handles nested at-rules and the
 * `:global(...)` form Svelte uses.
 */
export function findRawHovers(css: string): Array<{ line: number; selector: string }> {
	const source = stripComments(css);
	const offenders: Array<{ line: number; selector: string }> = [];
	const mediaStack: boolean[] = [];
	const blockStack: string[] = [];
	let statementStart = 0;
	let quote: "'" | '"' | null = null;

	for (let index = 0; index < source.length; index += 1) {
		const char = source[index];
		if (quote) {
			if (char === '\\') index += 1;
			else if (char === quote) quote = null;
			continue;
		}
		if (char === "'" || char === '"') {
			quote = char;
			continue;
		}
		if (char === '{') {
			const prelude = source.slice(statementStart, index).trim();
			const isAtRule = prelude.startsWith('@');
			const line = countNewlines(source.slice(0, statementStart + (prelude.length - prelude.trimStart().length))) + 1;
			blockStack.push(isAtRule ? 'at' : 'rule');

			if (isAtRule) {
				const media = /^@media\b/i.test(prelude);
				mediaStack.push(media ? hoverMedia(prelude) : (mediaStack.at(-1) ?? false));
			} else if (prelude.includes(':hover')) {
				const covered = mediaStack.at(-1) ?? false;
				if (!covered) offenders.push({ line, selector: prelude.replace(/\s+/g, ' ').trim() });
			}
			statementStart = index + 1;
			continue;
		}
		if (char === '}') {
			const kind = blockStack.pop();
			if (kind === 'at') mediaStack.pop();
			statementStart = index + 1;
		}
	}
	return offenders;
}

test('guard sees unscoped hover, allows guarded hover and :global forms', () => {
	assert.equal(findRawHovers('.card:hover { color: red; }').length, 1);
	assert.equal(
		findRawHovers('@media (hover: hover) and (pointer: fine) { .card:hover { color: red; } }').length,
		0
	);
	assert.equal(
		findRawHovers(
			'@media (hover: hover) and (pointer: fine) { :global(.nav a:hover) { color: red; } }'
		).length,
		0
	);
	assert.equal(
		findRawHovers('@media (hover: none) { .card:hover { color: red; } }').length,
		1
	);
	assert.equal(
		findRawHovers('@media (hover: hover) { .card:hover { color: red; } }').length,
		0
	);
});

test('every :hover rule is scoped to a hover-capable media query', () => {
	const offenders: Offender[] = [];
	for (const root of scanRoots) {
		for (const file of collectFiles(root)) {
			for (const block of styleBlocks(file)) {
				for (const hit of findRawHovers(block.css)) {
					offenders.push({
						file: block.file,
						line: block.line + hit.line - 1,
						selector: hit.selector
					});
				}
			}
		}
	}

	assert.deepEqual(
		offenders,
		[],
		[
			'Unscoped :hover rules follow. Wrap each in @media (hover: hover) and (pointer: fine):',
			...offenders.map((item) => `${item.file}:${item.line}: ${item.selector}`)
		].join('\n')
	);
});
