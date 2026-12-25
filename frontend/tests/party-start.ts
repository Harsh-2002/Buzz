import { expect, type Page } from '@playwright/test';

/**
 * Start a party from the lobby the way a person does: a name and one button.
 * Every party starts private and the hub's Invite card is part of the normal
 * page. With `guest`, the guest link is turned on there (the lifetime radio is
 * optional) and the fresh link stays on screen; without it the hub is ready.
 */
export async function startParty(
	page: Page,
	name: string,
	options: { guest?: boolean; lifetime?: string } = {}
): Promise<void> {
	await page.goto('/party');
	await expect(page.getByRole('heading', { level: 1, name: 'Party' })).toBeVisible();
	await page.getByLabel('Party name').fill(name);
	await page.getByRole('button', { name: 'Start a party', exact: true }).click();
	await expect(page.getByRole('heading', { level: 1, name })).toBeVisible();
	await expect(page.locator('dialog[open]')).toHaveCount(0);
	await expect(page.getByRole('heading', { level: 2, name: 'Invite' })).toBeVisible();
	if (!options.guest) return;
	const panel = page.locator('[data-guest-panel]');
	await panel.getByRole('button', { name: 'Create link', exact: true }).click();
	if (options.lifetime) await panel.getByRole('radio', { name: options.lifetime }).check({ force: true });
	await panel.getByRole('checkbox').check();
	await panel.getByRole('button', { name: 'Create link', exact: true }).click();
	await expect(panel.locator('[data-guest-link-card]')).toBeVisible();
}
