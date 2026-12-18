import { test, expect, type Page } from '@playwright/test'
import { login, unique } from './helpers'

// 002-flatcar US2 (T051): build a Flatcar profile in the UI, hit the install
// disk and firewall validation, save it and preview the Ignition JSON.
// SC-006 / A1: the scripted create-and-preview flow, measured from opening
// the dialog to the saved toast, must take under 3 minutes.
const SC006_BUDGET_MS = 3 * 60 * 1000
const SSH_KEY = 'ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIE2eFlatcarE2eKeyOnlyForTests e2e@test'

async function addFirewallEntry(page: Page, entry: string): Promise<void> {
  const input = page.getByTestId('field-firewall').locator('input')
  await input.fill(entry)
  await input.press('Enter')
}

test('operator creates, validates and previews a Flatcar profile', async ({ page }) => {
  test.setTimeout(SC006_BUDGET_MS + 60_000)
  const name = `flatcar-${unique()}`

  await login(page)
  await page.getByRole('link', { name: /profiles/i }).click()

  const started = Date.now()
  await page.getByRole('button', { name: /new profile/i }).click()
  const dialog = page.getByRole('dialog')
  await expect(dialog).toBeVisible()

  await page.getByRole('textbox', { name: 'Profile name' }).fill(name)
  await page
    .getByTestId('field-os-family')
    .getByRole('button', { name: /flatcar/i })
    .click()
  await expect(page.getByTestId('ssh-keys-label')).toContainText(/required/i)
  await page.getByTestId('field-ssh-0').locator('textarea').first().fill(SSH_KEY)

  // Invalid values first: a relative-escape install disk and a non tcp/udp port.
  await page.getByTestId('field-install-disk').locator('input').fill('/dev/../etc/shadow')
  await addFirewallEntry(page, 'tcp/6443')
  await addFirewallEntry(page, 'http/80')
  await page.getByTestId('save-btn').click()

  await expect(page.getByTestId('field-install-disk')).toContainText(/absolute \/dev path/i)
  await expect(page.getByTestId('field-firewall')).toContainText(/http\/80: .*(tcp|udp)/i)
  await expect(dialog).toBeVisible()

  // Fix both and save.
  await page.getByTestId('field-install-disk').locator('input').fill('/dev/sda')
  await page
    .getByTestId('field-firewall')
    .locator('.v-chip', { hasText: 'http/80' })
    .getByRole('button', { name: /close/i })
    .click()
  await page.getByTestId('save-btn').click()

  await expect(page.getByTestId('saved-toast')).toBeVisible()
  const elapsed = Date.now() - started
  expect(elapsed).toBeLessThan(SC006_BUDGET_MS)

  // The list shows the OS family + channel chip, and the preview is Ignition JSON.
  const row = page.getByRole('row', { name: new RegExp(name) })
  await expect(row.getByTestId('profile-os-chip')).toContainText(/flatcar.*stable/i)
  await row.getByRole('button', { name: 'Preview' }).click()

  await expect(page.getByTestId('preview-user-data')).toContainText('"version": "3.4.0"')
  await expect(page.getByTestId('preview-user-data')).not.toContainText('$6$')
  await expect(page.getByTestId('preview-copy')).toBeVisible()
})
