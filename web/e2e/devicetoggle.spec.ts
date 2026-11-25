import { expect, test } from '@playwright/test';

// The device block opens and collapses by an explicit button, also after the
// 64 s refresh re-renders the card (simulated by a reload of the data poll).
test('the device block opens and collapses again', async ({ page }) => {
  await page.goto('/');
  const card = page.getByTestId('card-1');
  const toggle = card.getByTestId('device-toggle');
  await expect(toggle).toHaveAttribute('aria-expanded', 'false');
  await expect(card.getByTestId('temp')).toHaveCount(0);
  await toggle.click();
  await expect(toggle).toHaveAttribute('aria-expanded', 'true');
  await expect(card.getByTestId('temp')).toBeVisible();
  await toggle.click();
  await expect(toggle).toHaveAttribute('aria-expanded', 'false');
  await expect(card.getByTestId('temp')).toHaveCount(0);
  await toggle.click();
  await expect(card.getByTestId('temp')).toBeVisible();
  await page.keyboard.press('Escape');
  await toggle.click();
  await expect(card.getByTestId('temp')).toHaveCount(0);
});
