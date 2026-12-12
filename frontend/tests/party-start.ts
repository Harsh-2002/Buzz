import { expect, type Page } from '@playwright/test';

/**
 * Start a party from the lobby the way a person does: a name and one button.
 * Every party starts private and its Invite sheet opens by itself, because
 * sharing is the next step. With `guest`, the guest link is then turned on from
 * that sheet (the lifetime radio is optional) and the sheet stays open on the
 * fresh link; without it the sheet is closed so the room is ready to use.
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
	const sheet = page.locator('dialog[open]');
	await expect(sheet.getByRole('heading', { name: 'Invite' })).toBeVisible();
	if (!options.guest) {
		await page.keyboard.press('Escape');
		await expect(page.locator('dialog[open]')).toHaveCount(0);
		return;
	}
	const panel = sheet.locator('[data-guest-panel]');
	await panel.getByRole('button', { name: 'Create link' }).click();
	if (options.lifetime) await panel.getByRole('radio', { name: options.lifetime }).check({ force: true });
	await panel.getByRole('checkbox').check();
	await panel.getByRole('button', { name: 'Create link', exact: true }).click();
	await expect(panel.locator('[data-guest-link-card]')).toBeVisible();
}
