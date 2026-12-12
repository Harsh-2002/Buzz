import { expect, test, type Page } from '@playwright/test';
import { e2ePassword, e2eSecondPassword, e2eSecondUsername, e2eUsername } from './e2e-env.ts';

interface Snapshot {
	manifests: Array<{ key: string; title?: string; albumId?: string; tracks?: unknown[] }>;
	tracks: Array<{ key: string; renditionId: string; trackId: string; bytes: number; path: string }>;
	jobs: Array<{ key: string; title: string; state: string }>;
	art: Array<{ key: string; path: string }>;
	parts: Array<{ key: string; renditionId: string }>;
	opfs: Array<{ path: string; size: number }>;
}

async function signInAs(page: Page, username: string, password = 'fixture'): Promise<void> {
	await page.goto('/setup');
	await page.getByLabel('Username').fill(username);
	await page.getByLabel('Password').fill(password);
	await page.getByRole('button', { name: 'Sign in' }).click();
	await page.waitForURL('/');
	await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
}

async function accountKey(page: Page): Promise<string> {
	return page.evaluate(() => {
		const raw = localStorage.getItem('music.account.v1');
		if (!raw) throw new Error('account state missing');
		const parsed = JSON.parse(raw) as { accountKey?: string };
		if (!parsed.accountKey) throw new Error('account key missing');
		return parsed.accountKey;
	});
}

async function snapshot(page: Page): Promise<Snapshot> {
	return page.evaluate(async () => {
		const db = await new Promise<IDBDatabase>((resolve, reject) => {
			const request = indexedDB.open('music-cache');
			request.onsuccess = () => resolve(request.result);
			request.onerror = () => reject(request.error ?? new Error('IndexedDB open failed.'));
		});
		const getAll = <T,>(store: string): Promise<T[]> =>
			new Promise((resolve, reject) => {
				const request = db.transaction(store, 'readonly').objectStore(store).getAll();
				request.onsuccess = () => resolve(request.result as T[]);
				request.onerror = () => reject(request.error ?? new Error('IndexedDB read failed.'));
			});
		let manifests, tracks, jobs, art, parts;
		try {
			[manifests, tracks, jobs, art, parts] = await Promise.all([
				getAll<{ key: string; title?: string; albumId?: string; tracks?: unknown[] }>(
					'downloadManifests'
				),
				getAll<{ key: string; renditionId: string; trackId: string; bytes: number; path: string }>(
					'downloadTracks'
				),
				getAll<{ key: string; title: string; state: string }>('downloadJobs'),
				getAll<{ key: string; path: string }>('downloadArt'),
				getAll<{ key: string; renditionId: string }>('downloadParts')
			]);
		} finally {
			db.close();
		}
		const opfs: Array<{ path: string; size: number }> = [];
		const root = await navigator.storage.getDirectory();
		async function walk(dir: FileSystemDirectoryHandle, prefix: string): Promise<void> {
			try {
				for await (const [name, handle] of dir.entries()) {
					const path = `${prefix}/${name}`;
					try {
						if (handle.kind === 'file') {
							const file = await handle.getFile();
							opfs.push({ path, size: file.size });
						} else {
							await walk(handle, path);
						}
					} catch {
						// A concurrent delete removes the entry between iteration and
						// getFile; the next snapshot sees the settled state.
					}
				}
			} catch {
				// The directory itself may be removed while walking.
			}
		}
		await walk(root, '');
		return { manifests, tracks, jobs, art, parts, opfs };
	});
}

async function downloadTrack(page: Page, title: string): Promise<void> {
	const row = page.locator('.track-row', { hasText: title }).first();
	await row.locator('summary').click();
	await page.getByRole('menuitem', { name: 'Download', exact: true }).click();
	await expect
		.poll(async () => (await snapshot(page)).manifests.some((manifest) => manifest.title === title))
		.toBe(true);
}

async function downloadAlbum(page: Page, albumId: string, label: string): Promise<void> {
	await page.goto(`/album/${albumId}`);
	await page.getByRole('button', { name: 'Download album' }).click();
	await expect(page.getByText(label)).toBeVisible({ timeout: 60_000 });
}

async function removeSong(page: Page, title: string): Promise<void> {
	await page.getByRole('button', { name: `Remove ${title} download` }).click();
	await expect(page.locator('.song', { hasText: title })).toHaveCount(0);
}

async function opfsFile(page: Page, path: string): Promise<{ path: string; size: number } | null> {
	const rows = (await snapshot(page)).opfs;
	return rows.find((entry) => entry.path.includes(path)) ?? null;
}

async function writeOrphanFile(
	page: Page,
	accountKey: string,
	namespace: string,
	name: string
): Promise<void> {
	await page.evaluate(
		async ({ accountKey, namespace, name }) => {
			const root = await navigator.storage.getDirectory();
			const downloads = await root.getDirectoryHandle('music-downloads', { create: true });
			const account = await downloads.getDirectoryHandle(
				accountKey.replace(/[^A-Za-z0-9._-]/g, '_').slice(0, 180) || 'account',
				{ create: true }
			);
			const audio = await account.getDirectoryHandle(namespace, { create: true });
			const handle = await audio.getFileHandle(name, { create: true });
			const writable = await handle.createWritable();
			await writable.write(new Uint8Array(4096).fill(7));
			await writable.close();
		},
		{ accountKey, namespace, name }
	);
}

test.describe('download deletion storage', () => {
	test.use({ viewport: { width: 390, height: 844 } });

	test.beforeEach(async ({ page }) => {
		page.on('dialog', (dialog) => void dialog.accept());
	});

	test('reclaims the rendition, artwork, and journal rows when the last download is removed', async ({
		page
	}) => {
		await signInAs(page, e2eUsername, e2ePassword);
		await page.goto('/album/alb-1');
		await downloadTrack(page, 'Paper Orbit');
		await page.goto('/library/downloads');
		await expect(page.locator('.song', { hasText: 'Paper Orbit' })).toBeVisible();

		await expect.poll(async () => (await snapshot(page)).tracks.length).toBe(1);
		const before = await snapshot(page);
		const renditionId = before.tracks[0].renditionId;
		const trackPath = before.tracks[0].path;
		expect(before.opfs.some((entry) => entry.path.endsWith(`/${trackPath}`))).toBe(true);
		expect(before.art.length).toBe(1);
		expect(before.opfs.some((entry) => entry.path.includes('/art/'))).toBe(true);

		await removeSong(page, 'Paper Orbit');
		await expect(page.getByText('No downloads yet')).toBeVisible();
		await expect
			.poll(async () => {
				const state = await snapshot(page);
				return {
					manifests: state.manifests.length,
					tracks: state.tracks.filter((row) => row.renditionId === renditionId).length,
					jobs: state.jobs.filter((job) => job.title === 'Paper Orbit').length,
					art: state.art.length,
					parts: state.parts.length,
					files: state.opfs.filter((entry) => entry.path.includes(renditionId)).length,
					artFiles: state.opfs.filter((entry) => entry.path.includes('/art/')).length
				};
			})
			.toEqual({ manifests: 0, tracks: 0, jobs: 0, art: 0, parts: 0, files: 0, artFiles: 0 });

		await page.reload();
		await expect(page.getByText('No downloads yet')).toBeVisible();
		const reloaded = await snapshot(page);
		expect(reloaded.manifests).toHaveLength(0);
		expect(reloaded.tracks.filter((row) => row.renditionId === renditionId)).toHaveLength(0);
		expect(reloaded.jobs).toHaveLength(0);
		expect(reloaded.opfs.some((entry) => entry.path.includes(renditionId))).toBe(false);
	});

	test('updates the Downloads quota immediately when one of two songs is removed', async ({
		page
	}) => {
		await signInAs(page, e2eUsername, e2ePassword);
		await page.goto('/album/alb-1');
		await downloadTrack(page, 'Glass Meridian');
		await downloadTrack(page, 'Paper Orbit');
		await page.goto('/library/downloads');
		await expect(page.locator('.song')).toHaveCount(2, { timeout: 60_000 });
		const meta = page.locator('.page-header__meta');
		const before = await meta.textContent();
		expect(before).toContain('2 songs');
		expect(before).toMatch(/\d+(\.\d+)? MB/);

		await removeSong(page, 'Paper Orbit');
		await expect(page.locator('.song')).toHaveCount(1);
		// The list drops from the manifest immediately; the byte total follows
		// the bounded mark-and-sweep that reclaims the rendition and artwork.
		await expect(meta).toContainText('1 song ·');
		const megabytes = (text: string | null): number => {
			const match = /([\d.]+) MB/.exec(text ?? '');
			return match ? Number(match[1]) : -1;
		};
		const beforeMb = megabytes(before);
		expect(beforeMb).toBeGreaterThan(0);
		await expect
			.poll(async () => megabytes(await meta.textContent()), { timeout: 10_000 })
			.toBeLessThan(beforeMb);
		const after = await meta.textContent();
		expect(after).not.toBe(before);
		expect(megabytes(after)).toBeGreaterThan(0);
	});

	test('removing an album keeps a separately downloaded track and its shared blob', async ({
		page
	}) => {
		await signInAs(page, e2eUsername, e2ePassword);
		await page.goto('/album/alb-1');
		await downloadTrack(page, 'Paper Orbit');
		await downloadAlbum(page, 'alb-1', 'Downloaded · 4 songs');
		await page.goto('/library/downloads');
		await expect(page.locator('.download-album', { hasText: 'Glass Meridian' })).toBeVisible();
		const shared = (await snapshot(page)).tracks.find((row) => row.trackId === 'trk-102');
		expect(shared).toBeTruthy();
		const sharedRendition = shared!.renditionId;
		const before = await snapshot(page);
		expect(before.tracks).toHaveLength(4);
		expect(before.manifests).toHaveLength(2);
		expect(before.opfs.filter((entry) => entry.path.includes('/audio/'))).toHaveLength(4);

		await page
			.locator('.download-album', { hasText: 'Glass Meridian' })
			.getByRole('button', { name: 'Remove', exact: true })
			.click();
		await expect(page.locator('.download-album')).toHaveCount(0);
		await expect(page.locator('.song', { hasText: 'Paper Orbit' })).toBeVisible();
		await expect
			.poll(async () => {
				const state = await snapshot(page);
				return {
					tracks: state.tracks.map((row) => row.renditionId).sort(),
					files: state.opfs.filter((entry) => entry.path.includes('/audio/')).length
				};
			})
			.toEqual({ tracks: [sharedRendition], files: 1 });

		const after = await snapshot(page);
		expect(after.manifests).toHaveLength(1);
		expect(after.manifests[0].title).toBe('Paper Orbit');
		expect(after.tracks.map((row) => row.renditionId)).toEqual([sharedRendition]);
		expect(after.art.length).toBe(1);
		expect(after.opfs.filter((entry) => entry.path.includes('/audio/'))).toHaveLength(1);
		expect(after.opfs.some((entry) => entry.path.includes(`/audio/${sharedRendition}.bin`))).toBe(
			true
		);
		expect(after.opfs.some((entry) => entry.path.endsWith(shared!.path))).toBe(true);

		// The remaining download still plays from its blob.
		await page.locator('.song', { hasText: 'Paper Orbit' }).locator('.play-button').click();
		await expect
			.poll(() => page.evaluate(() => document.querySelector('audio')?.src.startsWith('blob:')))
			.toBe(true);
		await page.evaluate(() => {
			const audio = document.querySelector('audio');
			if (!audio) throw new Error('audio element missing');
			audio.pause();
			audio.removeAttribute('src');
			audio.load();
		});

		// Removing the pin now reclaims the shared rendition and its art.
		await removeSong(page, 'Paper Orbit');
		await expect(page.getByText('No downloads yet')).toBeVisible();
		await expect
			.poll(async () => {
				const state = await snapshot(page);
				return {
					tracks: state.tracks.length,
					art: state.art.length,
					files: state.opfs.filter((entry) =>
						entry.path.includes('/audio/') || entry.path.includes('/art/')
					).length
				};
			})
			.toEqual({ tracks: 0, art: 0, files: 0 });
	});

	test('keeps a playing local blob alive, then removes its file when playback stops', async ({
		page
	}) => {
		await signInAs(page, e2eUsername, e2ePassword);
		await page.goto('/album/alb-1');
		await downloadTrack(page, 'Paper Orbit');
		await page.goto('/library/downloads');
		const song = page.locator('.song', { hasText: 'Paper Orbit' });
		await expect(song).toBeVisible({ timeout: 60_000 });
		await song.locator('.play-button').click();
		await expect
			.poll(() => page.evaluate(() => document.querySelector('audio')?.src.startsWith('blob:')))
			.toBe(true);
		await expect
			.poll(() => page.evaluate(() => !document.querySelector('audio')?.paused), {
				timeout: 10_000
			})
			.toBe(true);
		const playing = await page.evaluate(() => ({
			src: document.querySelector('audio')?.src ?? '',
			time: document.querySelector('audio')?.currentTime ?? 0
		}));
		const record = (await snapshot(page)).tracks[0];

		await removeSong(page, 'Paper Orbit');
		// The list and account rows drop immediately.
		await expect.poll(async () => (await snapshot(page)).tracks).toHaveLength(0);
		// Playback is not interrupted and the blob stays valid.
		expect(await page.evaluate(() => document.querySelector('audio')?.paused)).toBe(false);
		expect(await page.evaluate(() => document.querySelector('audio')?.src)).toBe(playing.src);
		await expect
			.poll(() => page.evaluate(() => document.querySelector('audio')?.currentTime ?? 0), {
				timeout: 10_000
			})
			.toBeGreaterThan(playing.time);
		// The file is deferred while the element still uses its URL.
		expect(await opfsFile(page, `/audio/${record.renditionId}.bin`)).not.toBeNull();

		await page.evaluate(() => {
			const audio = document.querySelector('audio');
			if (!audio) throw new Error('audio element missing');
			audio.pause();
			audio.removeAttribute('src');
			audio.load();
		});
		await expect
			.poll(async () => opfsFile(page, `/audio/${record.renditionId}.bin`), { timeout: 10_000 })
			.toBeNull();
	});

	test('cancelling a failed job removes its journal row and partial data', async ({ page }) => {
		await signInAs(page, e2eUsername, e2ePassword);
		await page.goto('/album/alb-1');
		await page.route(/\/api\/v1\/downloads\/renditions\/[^/]+\/file/, (route) =>
			route.abort('failed')
		);
		const row = page.locator('.track-row', { hasText: 'Paper Orbit' }).first();
		await row.locator('summary').click();
		await page.getByRole('menuitem', { name: 'Download', exact: true }).click();
		await expect
			.poll(async () => (await snapshot(page)).jobs.some((job) => job.title === 'Paper Orbit'))
			.toBe(true);
		await page.goto('/library/downloads');
		const job = page.locator('.job', { hasText: 'Paper Orbit' });
		await expect(job).toHaveAttribute('data-state', 'failed', { timeout: 30_000 });
		const failed = await snapshot(page);
		expect(failed.jobs.some((entry) => entry.title === 'Paper Orbit')).toBe(true);

		await job.getByRole('button', { name: 'Cancel' }).click();
		await expect(page.locator('.job')).toHaveCount(0);
		await expect(page.locator('.status-card')).toHaveCount(0);

		await expect
			.poll(async () => (await snapshot(page)).jobs.filter((entry) => entry.title === 'Paper Orbit'))
			.toHaveLength(0);
		const after = await snapshot(page);
		expect(after.parts).toHaveLength(0);
		expect(after.opfs.filter((entry) => entry.path.includes('/audio/'))).toHaveLength(0);
	});

	test('cancelling a queued job leaves no journal, track, or partial file behind', async ({
		page
	}) => {
		await signInAs(page, e2eUsername, e2ePassword);
		await page.goto('/album/alb-1');
		let release!: () => void;
		const gate = new Promise<void>((resolve) => {
			release = resolve;
		});
		await page.route(/\/api\/v1\/downloads\/renditions\/[^/]+\/file/, async (route) => {
			await gate;
			await route.continue().catch(() => undefined);
		});
		try {
			const first = page.locator('.track-row', { hasText: 'Paper Orbit' }).first();
			await first.locator('summary').click();
			await page.getByRole('menuitem', { name: 'Download', exact: true }).click();
			await expect
				.poll(async () => (await snapshot(page)).jobs.find((job) => job.title === 'Paper Orbit')?.state)
				.toBe('downloading');
			const second = page.locator('.track-row', { hasText: 'Glass Meridian' }).first();
			await second.locator('summary').click();
			await page.getByRole('menuitem', { name: 'Download', exact: true }).click();
			await expect
				.poll(async () => (await snapshot(page)).jobs.find((job) => job.title === 'Glass Meridian')?.state)
				.toBe('queued');

			await page.goto('/library/downloads');
			const queued = page.locator('.job', { hasText: 'Glass Meridian' });
			await expect(queued).toHaveAttribute('data-state', 'queued');
			await queued.getByRole('button', { name: 'Cancel' }).click();
			await expect(queued).toHaveCount(0);

			await expect
				.poll(async () => {
					const state = await snapshot(page);
					return {
						jobs: state.jobs.filter((job) => job.title === 'Glass Meridian').length,
						tracks: state.tracks.filter((row) => row.trackId === 'trk-101').length,
						manifests: state.manifests.filter((row) => row.title === 'Glass Meridian').length,
						parts: state.parts.length,
						files: state.opfs.filter((entry) => entry.path.includes('/audio/')).length
					};
				})
				.toEqual({ jobs: 0, tracks: 0, manifests: 0, parts: 0, files: 0 });
			// The active job is untouched by cancelling the one behind it.
			// The page was reloaded above, so the active job resumes through `preparing`
			// before it is `downloading` again: wait for it instead of reading once.
			await expect
				.poll(async () => (await snapshot(page)).jobs.find((job) => job.title === 'Paper Orbit')?.state)
				.toBe('downloading');
		} finally {
			release();
			await page.unroute('**/api/v1/downloads/renditions/*/file');
		}
	});

	test('sweeps orphan files and stale rows on reload without touching another account', async ({
		page
	}) => {
		await signInAs(page, e2eUsername, e2ePassword);
		await page.goto('/album/alb-1');
		await downloadTrack(page, 'Paper Orbit');
		await page.goto('/library/downloads');
		await expect(page.locator('.song', { hasText: 'Paper Orbit' })).toBeVisible();
		const account = await accountKey(page);
		const valid = (await snapshot(page)).tracks[0];

		await writeOrphanFile(page, account, 'audio', 'rnd_orphan.bin');
		await writeOrphanFile(page, account, 'audio', `${valid.renditionId}${'.part'}`);
		await writeOrphanFile(page, account, 'art', 'orphan-art.img');
		await writeOrphanFile(page, 'acct_someone_else', 'audio', 'rnd_other.bin');
		await page.evaluate(async (account) => {
			const db = await new Promise<IDBDatabase>((resolve, reject) => {
				const request = indexedDB.open('music-cache');
				request.onsuccess = () => resolve(request.result);
				request.onerror = () => reject(request.error ?? new Error('IndexedDB open failed.'));
			});
			const write = (store: string, key: string, value: unknown): Promise<void> =>
				new Promise((resolve, reject) => {
					const request = db.transaction(store, 'readwrite').objectStore(store).put(value, key);
					request.onsuccess = () => resolve();
					request.onerror = () => reject(request.error ?? new Error('IndexedDB write failed.'));
				});
			await write('downloadTracks', `${account}|rnd_orphan`, {
				key: `${account}|rnd_orphan`,
				accountKey: account,
				renditionId: 'rnd_orphan',
				trackId: 'trk-999',
				title: 'Orphan',
				artist: null,
				albumId: null,
				disc: 1,
				no: 1,
				durationMs: 1000,
				bytes: 4096,
				sha256: 'x',
				etag: '"x"',
				contentType: 'audio/mpeg',
				path: 'audio/rnd_orphan.bin',
				verifiedAt: new Date().toISOString()
			});
			await write('downloadJobs', `${account}|track|trk-998`, {
				key: `${account}|track|trk-998`,
				accountKey: account,
				kind: 'track',
				id: 'trk-998',
				title: 'Stale complete',
				state: 'complete',
				manifest: null,
				totalTracks: 1,
				completedTracks: 1,
				totalBytes: 1,
				completedBytes: 1,
				currentTrackTitle: null,
				error: null,
				waiting: false,
				addedAt: new Date().toISOString(),
				updatedAt: new Date().toISOString()
			});
			db.close();
		}, account);

		await page.reload();
		await expect(page.locator('.song', { hasText: 'Paper Orbit' })).toBeVisible();
		await expect
			.poll(async () => (await snapshot(page)).opfs.some((entry) => entry.path.endsWith('/rnd_orphan.bin')))
			.toBe(false);
		await expect
			.poll(async () =>
				(await snapshot(page)).opfs.some((entry) => entry.path.includes(`${valid.renditionId}.part`))
			)
			.toBe(false);
		await expect
			.poll(async () => (await snapshot(page)).opfs.some((entry) => entry.path.endsWith('/orphan-art.img')))
			.toBe(false);
		const after = await snapshot(page);
		expect(after.tracks.filter((row) => row.renditionId === 'rnd_orphan')).toHaveLength(0);
		expect(after.jobs.filter((job) => job.title === 'Stale complete')).toHaveLength(0);
		expect(after.opfs.some((entry) => entry.path.includes('/acct_someone_else/audio/rnd_other.bin'))).toBe(
			true
		);
		expect(after.opfs.some((entry) => entry.path.endsWith(valid.path))).toBe(true);
		expect(after.manifests.some((manifest) => manifest.title === 'Paper Orbit')).toBe(true);
	});

	test('keeps account namespaces separate and purge clears only the signed-in account', async ({
		page
	}) => {
		await signInAs(page, e2eUsername, e2ePassword);
		await page.goto('/album/alb-1');
		await downloadTrack(page, 'Paper Orbit');
		await page.goto('/library/downloads');
		await expect(page.locator('.song', { hasText: 'Paper Orbit' })).toBeVisible();
		const firstAccount = await accountKey(page);
		const firstOpfs = (await snapshot(page)).opfs.map((entry) => entry.path);

		await page.goto('/settings');
		await page.getByRole('button', { name: 'Sign out' }).click();
		await page.waitForURL('**/setup');
		await signInAs(page, e2eSecondUsername, e2eSecondPassword);
		await page.goto('/library/downloads');
		await expect(page.getByText('No downloads yet')).toBeVisible();
		const second = await snapshot(page);
		expect(second.opfs.filter((entry) => entry.path.includes(`/${firstAccount}/`))).toHaveLength(
			firstOpfs.length
		);
		const firstPrefix = `${firstAccount}|`;
		expect(second.tracks.filter((row) => row.key.startsWith(firstPrefix))).toHaveLength(1);
		expect(second.tracks.filter((row) => !row.key.startsWith(firstPrefix))).toHaveLength(0);

		await page.goto('/album/alb-1');
		await downloadTrack(page, 'Glass Meridian');
		const secondAccount = await accountKey(page);
		const secondPrefix = `${secondAccount}|`;
		expect(
			(await snapshot(page)).tracks.filter((row) => row.key.startsWith(secondPrefix))
		).toHaveLength(1);
		await page.goto('/settings');
		await page.getByRole('button', { name: 'Remove downloads' }).click();
		await expect(page.getByText('Downloads removed.', { exact: true })).toBeVisible();
		const afterPurge = await snapshot(page);
		expect(afterPurge.tracks.filter((row) => row.key.startsWith(secondPrefix))).toHaveLength(0);
		expect(afterPurge.manifests.filter((row) => row.key.startsWith(secondPrefix))).toHaveLength(0);
		expect(afterPurge.art.filter((row) => row.key.startsWith(secondPrefix))).toHaveLength(0);
		expect(afterPurge.parts.filter((row) => row.key.startsWith(secondPrefix))).toHaveLength(0);
		// The first account's rows and files are untouched.
		expect(afterPurge.tracks.filter((row) => row.key.startsWith(firstPrefix))).toHaveLength(1);
		expect(afterPurge.manifests.filter((row) => row.key.startsWith(firstPrefix))).toHaveLength(1);
		const remaining = afterPurge.opfs.map((entry) => entry.path);
		expect(remaining.sort()).toEqual([...firstOpfs].sort());

		await page.goto('/settings');
		await page.getByRole('button', { name: 'Sign out' }).click();
		await page.waitForURL('**/setup');
		await signInAs(page, e2eUsername, e2ePassword);
		await page.goto('/library/downloads');
		await expect(page.locator('.song', { hasText: 'Paper Orbit' })).toBeVisible({ timeout: 30_000 });
	});

});
