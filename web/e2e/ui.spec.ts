import { expect, test, type Page } from '@playwright/test'

// One signed-in walk through the main pages against a real `angelia serve`
// (e2e/run.sh). The fake provider approves its one user, e2e-admin, at once.

async function signIn(page: Page) {
  await page.goto('/ui/')
  await page.getByRole('link', { name: 'Sign in with E2E provider' }).click()
  await expect(page.getByTestId('user-menu')).toContainText('e2e-admin')
  await expect(page.getByLabel('Role: admin')).toBeVisible()
}

test('sign in, walk the pages, create and delete a watch, sign out', async ({ page }) => {
  await test.step('sign in through the OIDC provider', () => signIn(page))

  await test.step('overview', async () => {
    await expect(page.getByRole('heading', { level: 1, name: 'Overview' })).toBeVisible()
    await expect(page.getByTestId('server-version')).toBeVisible()
  })

  const main = page.getByRole('navigation', { name: 'Main' })

  await test.step('events list', async () => {
    await main.getByRole('link', { name: 'Events' }).click()
    await expect(page).toHaveURL(/\/ui\/events$/)
    await expect(page.getByRole('heading', { level: 1, name: 'Events' })).toBeVisible()
    await expect(page.getByRole('alert')).toHaveCount(0)
  })

  const name = `e2e-watch-${Date.now()}`

  await test.step('create a watch', async () => {
    await main.getByRole('link', { name: 'Watches' }).click()
    await page.getByRole('button', { name: 'New watch' }).click()
    const form = page.getByRole('form', { name: 'New watch' })
    await form.getByRole('textbox', { name: 'Name', exact: true }).fill(name)
    await form.getByLabel('Source').selectOption('pypi')
    // The api role publishes no coordinate schema for pypi: one key/value row.
    await form.getByRole('button', { name: 'Add coordinate' }).click()
    await form.getByRole('textbox', { name: 'Coordinate key' }).fill('name')
    await form.getByRole('textbox', { name: 'Coordinate value' }).fill('requests')
    await form.getByRole('button', { name: 'Create watch' }).click()
    await expect(form).toBeHidden()
    await expect(page.getByRole('table', { name: 'Watches' }).getByRole('link', { name })).toBeVisible()
  })

  await test.step('delete the watch', async () => {
    await page.getByRole('table', { name: 'Watches' }).getByRole('link', { name }).click()
    await expect(page.getByRole('heading', { level: 1, name })).toBeVisible()
    await page.getByRole('button', { name: `Delete watch ${name}` }).click()
    const confirm = page.getByRole('alertdialog', { name: `Confirm delete of watch ${name}` })
    await confirm.getByRole('button', { name: 'Confirm delete' }).click()
    await expect(page).toHaveURL(/\/ui\/watches$/)
    await expect(page.getByRole('link', { name })).toHaveCount(0)
  })

  await test.step('sign out', async () => {
    await page.getByRole('button', { name: 'Sign out' }).click()
    await expect(page.getByRole('link', { name: 'Sign in with E2E provider' })).toBeVisible()
    // The session is gone on the server too.
    const me = await page.request.get('/v1/me')
    expect(me.status()).toBe(401)
  })
})
