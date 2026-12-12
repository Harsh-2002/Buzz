import { expect, test, type Page } from '@playwright/test';
import { e2ePassword, e2eUsername } from './e2e-env.ts';

interface JobSnapshot {
	key: string;
	title: string;
	state: string;
}

async function signIn(page: Page): Promise<void> {
	await page.goto('/setup');
	await page.getByLabel('Username').fill(e2eUsername);
	await page.getByLabel('Password').fill(e2ePassword);
	await page.getByRole('button', { name: 'Sign in' }).click();
	await page.waitForURL('/');
	await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible();
}

async function readJobs(page: Page): Promise<JobSnapshot[]> {
	return page.evaluate(async () => {
		const db = await new Promise<IDBDatabase>((resolve, reject) => {
			const request = indexedDB.open('music-cache');
			request.onsuccess = () => resolve(request.result);
			request.onerror = () => reject(request.error ?? new Error('IndexedDB open failed.'));
		});
		try {
			return await new Promise<JobSnapshot[]>((resolve, reject) => {
				const request = db.transaction('downloadJobs', 'readonly').objectStore('downloadJobs').getAll();
				request.onsuccess = () => resolve(request.result as JobSnapshot[]);
				request.onerror = () => reject(request.error ?? new Error('IndexedDB read failed.'));
			});
		} finally {
			db.close();
		}
	});
}

async function downloadTrack(page: Page, title: string): Promise<void> {
	const row = page.locator('.track-row', { hasText: title }).first();
	await row.locator('summary').click();
	await page.getByRole('menuitem', { name: 'Download', exact: true }).click();
	await expect.poll(async () => (await readJobs(page)).some((job) => job.title === title)).toBe(true);
}

async function holdRenditionFiles(page: Page): Promise<() => void> {
	let release!: () => void;
	const gate = new Promise<void>((resolve) => {
		release = resolve;
	});
	await page.route('**/api/v1/downloads/renditions/*/file', async (route) => {
		await gate;
		await route.continue().catch(() => undefined);
	});
	return release;
}

test.describe('download queue status', () => {
	test('shows active and queued jobs with stable geometry on Downloads', async ({ page }) => {
		await page.setViewportSize({ width: 390, height: 844 });
		await signIn(page);
		await page.goto('/album/alb-1');
		const release = await holdRenditionFiles(page);
		try {
			await downloadTrack(page, 'Paper Orbit');
			await expect
				.poll(async () => (await readJobs(page)).find((job) => job.title === 'Paper Orbit')?.state)
				.toBe('downloading');

			await downloadTrack(page, 'Glass Meridian');
			await expect
				.poll(async () => {
					const states = (await readJobs(page))
						.filter((job) => job.title === 'Paper Orbit' || job.title === 'Glass Meridian')
						.map((job) => job.state)
						.sort();
					return states.join(',');
				})
				.toBe('downloading,queued');

			await page.goto('/library/downloads');
			await expect(page.getByRole('heading', { level: 2, name: 'Download queue' })).toBeVisible();
			await expect(page.locator('.queue-count')).toHaveText('1 active · 1 queued');

			const jobs = page.locator('.job');
			await expect(jobs).toHaveCount(2);
			const first = jobs.filter({ hasText: 'Paper Orbit' });
			const second = jobs.filter({ hasText: 'Glass Meridian' });
			await expect(first).toHaveAttribute('data-state', 'downloading');
			await expect(second).toHaveAttribute('data-state', 'queued');
			await expect(first.locator('.job-state')).toContainText('Downloading');
			await expect(second.locator('.job-state')).toHaveText('Queued');

			const beforeFirst = await first.boundingBox();
			const beforeSecond = await second.boundingBox();
			expect(beforeFirst).not.toBeNull();
			expect(beforeSecond).not.toBeNull();
			expect(beforeFirst!.height).toBeGreaterThanOrEqual(80);
			expect(beforeSecond!.height).toBeGreaterThanOrEqual(80);

			await first.getByRole('button', { name: 'Pause' }).click();
			await expect(first).toHaveAttribute('data-state', 'paused');
			await expect(first.locator('.job-state')).toHaveText('Paused');
			await expect(second).toHaveAttribute('data-state', /preparing|downloading/);
			await expect(page.locator('.queue-count')).toHaveText('1 active · 1 paused');

			const afterFirst = await first.boundingBox();
			const afterSecond = await second.boundingBox();
			expect(afterFirst).not.toBeNull();
			expect(afterSecond).not.toBeNull();
			expect(Math.abs(afterFirst!.height - beforeFirst!.height)).toBeLessThan(1);
			expect(Math.abs(afterSecond!.height - beforeSecond!.height)).toBeLessThan(1);
			await expect(first.getByRole('button', { name: 'Resume' })).toBeVisible();

			await page.evaluate(() => {
				document.documentElement.style.fontSize = '32px';
			});
			await page.evaluate(
				() =>
					new Promise<void>((resolve) => {
						requestAnimationFrame(() => requestAnimationFrame(() => resolve()));
					})
			);
			const largeText = await page.evaluate(() => {
				const main = document.querySelector<HTMLElement>('main');
				const items = [...document.querySelectorAll<HTMLElement>('.job')].map((job) => {
					const box = job.getBoundingClientRect();
					return {
						scrollWidth: job.scrollWidth,
						clientWidth: job.clientWidth,
						left: box.left,
						right: box.right
					};
				});
				const head = document.querySelector<HTMLElement>('.section-head');
				const headBox = head?.getBoundingClientRect();
				return {
					mainOverflow: main ? main.scrollWidth - main.clientWidth : -1,
					items,
					head: headBox ? { left: headBox.left, right: headBox.right } : null
				};
			});
			expect(largeText.mainOverflow, '200% Downloads overflow').toBeLessThanOrEqual(0);
			for (const item of largeText.items) {
				expect(item.scrollWidth, '200% job scroll width').toBeLessThanOrEqual(
					item.clientWidth + 1
				);
				expect(item.left).toBeGreaterThanOrEqual(0);
				expect(item.right).toBeLessThanOrEqual(390);
			}
			expect(largeText.head).not.toBeNull();
			expect(largeText.head!.left).toBeGreaterThanOrEqual(0);
			expect(largeText.head!.right).toBeLessThanOrEqual(390);
		} finally {
			release();
			await page.unroute('**/api/v1/downloads/renditions/*/file');
		}
	});

	test('keeps failed jobs visible and confirms queue cancellation', async ({ page }) => {
		await page.setViewportSize({ width: 390, height: 844 });
		await signIn(page);
		await page.goto('/album/alb-1');
		await page.route('**/api/v1/downloads/renditions/*/file', async (route) => {
			await route.abort('failed');
		});
		await downloadTrack(page, 'Paper Orbit');
		await page.goto('/library/downloads');

		const job = page.locator('.job', { hasText: 'Paper Orbit' });
		await expect(job).toHaveAttribute('data-state', 'failed', { timeout: 30_000 });
		await expect(job.locator('.job-state')).toContainText('Failed');
		await expect(page.locator('.queue-count')).toHaveText('1 failed');
		await expect(job.getByRole('button', { name: 'Retry' })).toBeVisible();
		await expect(page.locator('.status-card')).toHaveCount(0);

		let dialogs = 0;
		page.on('dialog', async (dialog) => {
			dialogs += 1;
			if (dialogs === 1) await dialog.dismiss();
			else await dialog.accept();
		});

		await job.getByRole('button', { name: 'Cancel' }).click();
		await expect.poll(() => dialogs).toBe(1);
		await expect(job).toHaveAttribute('data-state', 'failed');

		await job.getByRole('button', { name: 'Cancel' }).click();
		await expect(page.locator('.job')).toHaveCount(0);
		await expect(page.getByRole('heading', { level: 2, name: 'Download queue' })).toHaveCount(0);
		await expect(page.locator('.status-card')).toHaveCount(0);
	});

	test('shows download queue count on the Library Downloads tab without shifting it', async ({
		page
	}) => {
		await page.setViewportSize({ width: 390, height: 844 });
		await signIn(page);
		await page.goto('/library/albums');
		const tab = page.locator('.library-nav').getByRole('link', { name: 'Downloads', exact: true });
		await expect(tab).toBeVisible();
		await expect(tab.locator('.badge')).toHaveCount(0);
		const idleBox = await tab.boundingBox();
		expect(idleBox).not.toBeNull();
		expect(idleBox!.width).toBeGreaterThanOrEqual(44);
		expect(idleBox!.height).toBeGreaterThanOrEqual(44);

		await page.goto('/album/alb-1');
		const release = await holdRenditionFiles(page);
		try {
			await downloadTrack(page, 'Paper Orbit');
			await page.goto('/library/albums');
			await expect(tab.locator('.badge')).toHaveText('1');
			const activeBox = await tab.boundingBox();
			expect(activeBox).not.toBeNull();
			expect(Math.abs(activeBox!.width - idleBox!.width)).toBeLessThan(1);
			expect(Math.abs(activeBox!.height - idleBox!.height)).toBeLessThan(1);

			await page.goto('/album/alb-1');
			await downloadTrack(page, 'Glass Meridian');
			await page.goto('/library/downloads');
			await expect(page.getByRole('heading', { level: 1, name: 'Downloads' })).toBeVisible();
			await expect(tab.locator('.badge')).toHaveText('2');
			await expect(tab).toHaveAttribute('aria-current', 'page');
			const library = page
				.getByRole('navigation', { name: 'Main' })
				.getByRole('link', { name: 'Library', exact: true });
			await expect(library).toHaveAttribute('aria-current', 'page');
			await expect(
				page.getByRole('navigation', { name: 'Main' }).getByRole('link', { name: 'Downloads' })
			).toHaveCount(0);

			// The rail auto-centers the selected tab, and at phone widths it can
			// overflow, so measure the tab in the same scroll state as the badge
			// instead of reusing the box captured on the Albums tab.
			const currentBox = await tab.boundingBox();
			const badgeBox = await tab.locator('.badge').boundingBox();
			expect(currentBox).not.toBeNull();
			expect(badgeBox).not.toBeNull();
			expect(badgeBox!.x).toBeGreaterThanOrEqual(currentBox!.x);
			expect(badgeBox!.y).toBeGreaterThanOrEqual(currentBox!.y);
			expect(badgeBox!.x + badgeBox!.width).toBeLessThanOrEqual(
				currentBox!.x + currentBox!.width
			);
			expect(badgeBox!.y + badgeBox!.height).toBeLessThanOrEqual(
				currentBox!.y + currentBox!.height
			);
			await expect(tab).toBeInViewport();

			await page.setViewportSize({ width: 1440, height: 900 });
			await expect(tab.locator('.badge')).toHaveText('2');
			expect(
				await page.evaluate(
					() => document.documentElement.scrollWidth - document.documentElement.clientWidth
				)
			).toBeLessThanOrEqual(0);

			await page.setViewportSize({ width: 320, height: 568 });
			await page.addStyleTag({ content: 'html { font-size: 200%; }' });
			const largeBox = await tab.boundingBox();
			expect(largeBox).not.toBeNull();
			expect(largeBox!.width).toBeGreaterThanOrEqual(44);
			expect(largeBox!.height).toBeGreaterThanOrEqual(44);
			expect(
				await page.evaluate(
					() => document.documentElement.scrollWidth - document.documentElement.clientWidth
				)
			).toBeLessThanOrEqual(0);

			release();
			await expect(tab.locator('.badge')).toHaveCount(0, { timeout: 15_000 });
			await expect(page.locator('.status-card')).toHaveCount(0);
		} finally {
			await page.unroute('**/api/v1/downloads/renditions/*/file');
		}
	});
});
