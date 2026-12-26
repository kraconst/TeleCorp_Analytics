import { expect, test, type Page } from '@playwright/test';

const SECRET = `tca_${'e2eSecret'.repeat(5)}`;
const company = { id: 1, name: 'ООО «Север»', timezone: 'Europe/Moscow', no_reply_threshold: 7_200_000_000_000, created_at: '2026-09-01T00:00:00Z' };

async function mockBackend(page: Page, role: 'owner' | 'manager') {
  const tokens: Record<string, unknown>[] = [];
  // The clipboard is replaced so that the test does not touch the one of the computer.
  await page.addInitScript(() => {
    localStorage.setItem('telecorp.auth-token.v1', 'session-jwt');
    Object.defineProperty(navigator, 'clipboard', {
      value: { writeText: async (text: string) => { (window as unknown as { copied: string }).copied = text; } },
    });
  });
  await page.route('**/api/**', (route) => {
    const request = route.request();
    const path = new URL(request.url()).pathname.replace(/^\/api/, '');
    const respond = (json: unknown, status = 200) => route.fulfill({ status, json });
    if (path === '/me') return respond({ user: { id: 5, company_id: 1, role, employee_id: role === 'manager' ? 2 : null, email: 'me@example.invalid' }, company });
    if (path === '/tokens' && request.method() === 'GET') return respond(tokens);
    if (path === '/tokens' && request.method() === 'POST') {
      const body = request.postDataJSON() as { name: string; expires_in_days: number };
      const token = {
        id: tokens.length + 1, name: body.name, created_at: new Date().toISOString(),
        expires_at: new Date(Date.now() + body.expires_in_days * 86_400_000).toISOString(),
      };
      tokens.unshift({ ...token, user_id: 5, last_used_at: null, revoked_at: null });
      return respond({ ...token, token: SECRET }, 201);
    }
    const revoked = path.match(/^\/tokens\/(\d+)$/);
    if (revoked && request.method() === 'DELETE') {
      tokens.find((token) => token.id === Number(revoked[1]))!.revoked_at = new Date().toISOString();
      return route.fulfill({ status: 204 });
    }
    if (path === '/companies/1') return respond(company);
    return respond([]);
  });
}

const storage = (page: Page) =>
  page.evaluate(() => JSON.stringify([{ ...localStorage }, { ...sessionStorage }, history.state, location.href]));

test('owner issues a token, sees the secret once and revokes the token', async ({ page }) => {
  await mockBackend(page, 'owner');
  await page.goto('/chats');
  await page.getByRole('link', { name: 'API-токены' }).click();
  await expect(page).toHaveURL(/\/tokens$/);
  await expect(page.getByText('Токенов пока нет')).toBeVisible();

  await page.getByRole('button', { name: 'Создать токен' }).click();
  const form = page.getByRole('dialog', { name: 'Создать API-токен' });
  await expect(form.getByLabel('Срок действия, дней')).toHaveValue('30');
  await form.getByLabel('Название').fill('Claude Code');
  await form.getByRole('button', { name: 'Создать', exact: true }).click();

  const created = page.getByRole('dialog', { name: 'Токен создан' });
  await expect(created.getByText(SECRET, { exact: true })).toBeVisible();
  await created.getByRole('button', { name: 'Скопировать токен' }).click();
  await expect(page.getByText('Токен скопирован')).toBeVisible();
  expect(await page.evaluate(() => (window as unknown as { copied: string }).copied)).toBe(SECRET);
  expect(await storage(page)).not.toContain(SECRET);
  await created.getByRole('button', { name: 'Закрыть' }).click();

  const row = page.getByRole('listitem').filter({ hasText: 'Claude Code' });
  await expect(row.getByText('Активен', { exact: true })).toBeVisible();
  expect(await page.content()).not.toContain(SECRET);
  expect(await storage(page)).not.toContain(SECRET);
  await page.reload();
  await expect(row.getByText('Активен', { exact: true })).toBeVisible();
  await expect(page.getByText(SECRET)).toHaveCount(0);

  await row.getByRole('button', { name: 'Отозвать токен «Claude Code»' }).click();
  await row.getByRole('button', { name: 'Отозвать токен', exact: true }).click();
  await expect(row.getByText('Отозван', { exact: true })).toBeVisible();
  await expect(row.getByRole('button')).toHaveCount(0);
});

for (const delayStorage of [false, true]) {
  test(`another tab switches identity before token submission (storage delayed: ${delayStorage})`, async ({ page, context }) => {
    await mockBackend(page, 'owner');
    if (delayStorage) {
      await page.addInitScript(() => window.addEventListener('storage', (event) => event.stopImmediatePropagation(), true));
    }
    await page.goto('/tokens');
    await page.getByRole('button', { name: 'Создать токен' }).click();
    await page.getByLabel('Название').fill('Старая вкладка');
    const posts: string[] = [];
    page.on('request', (request) => {
      if (request.method() === 'POST' && new URL(request.url()).pathname === '/api/tokens') posts.push(request.url());
    });
    const other = await context.newPage();
    await other.route('**/other-tab', (route) => route.fulfill({ contentType: 'text/html', body: '<html></html>' }));
    await other.goto('/other-tab');
    await other.evaluate(() => localStorage.setItem('telecorp.auth-token.v1', 'other-session'));
    if (delayStorage) await page.getByRole('button', { name: 'Создать', exact: true }).click();
    await expect(page.getByText('Сервер требует авторизацию по JWT')).toBeVisible();
    await expect(page.getByLabel('Название')).toHaveCount(0);
    expect(posts).toHaveLength(0);
    expect(await other.evaluate(() => localStorage.getItem('telecorp.auth-token.v1'))).toBe('other-session');
  });
}

test('a manager can issue a token on a narrow screen without horizontal scrolling', async ({ page }) => {
  await page.setViewportSize({ width: 320, height: 640 });
  await mockBackend(page, 'manager');
  await page.goto('/tokens');
  await page.getByRole('button', { name: 'Создать токен' }).click();
  const name = 'Н'.repeat(128);
  await page.getByLabel('Название').fill(name);
  await page.getByRole('button', { name: 'Создать', exact: true }).click();
  const created = page.getByRole('dialog', { name: 'Токен создан' });
  await expect(created.getByText(SECRET, { exact: true })).toBeVisible();
  const overflow = (selector: string) =>
    page.locator(selector).evaluate((element) => element.scrollWidth - element.clientWidth);
  expect(await overflow('[role="dialog"]')).toBe(0);
  await expect(created.getByRole('button', { name: 'Скопировать токен' })).toBeInViewport({ ratio: 1 });
  await created.getByRole('button', { name: 'Готово' }).click();

  await page.getByRole('button', { name: `Отозвать токен «${name}»` }).click();
  expect(await overflow('html')).toBe(0);
  expect(await overflow('main')).toBe(0);
});
