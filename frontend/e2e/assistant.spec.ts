import { expect, test, type Page } from '@playwright/test';

const company = { id: 1, name: 'ООО «Север»', timezone: 'Europe/Moscow', no_reply_threshold: 7_200_000_000_000, created_at: '2026-09-01T00:00:00Z' };
const longWord = 'ОченьДлинноеСловоБезПробелов'.repeat(12);

async function mockBackend(page: Page, options: { answer?: string; reason?: string } = {}) {
  const queries: { question: string; history: { role: string; content: string }[] }[] = [];
  const contacts = [
    { id: 1, company_id: 1, telegram_user_id: 101, name: 'Алексей Смирнов', username: 'asmirnov' },
    { id: 2, company_id: 1, telegram_user_id: 102, name: 'Марина Белова', username: 'marina_b' },
  ];
  const chats = contacts.map(({ id }) => ({
    id, account_id: 1, contact_id: id, status: 'negotiation', status_source: 'auto', priority: 'normal',
    last_message_at: `2026-12-0${id}T10:00:00Z`, awaiting_reply_since: null, unread_count: 0,
  }));
  await page.route('**/api/**', (route) => {
    const request = route.request();
    const url = new URL(request.url());
    const path = url.pathname.replace(/^\/api/, '');
    const respond = (json: unknown, status = 200) => route.fulfill({ status, json });
    if (path === '/assistant/query' && request.method() === 'POST') {
      expect(url.searchParams.get('company_id')).toBe('1');
      queries.push(request.postDataJSON() as (typeof queries)[number]);
      return respond({
        answer: options.answer ?? 'Скидку обсуждали в одном чате',
        chats: [{ id: 2, contact_name: 'Марина Белова', status: 'negotiation', reason: options.reason ?? 'Просила скидку 10%', url: 'https://example.invalid/' }],
        tools_used: ['search_messages'],
        degraded: false,
        history_truncated: false,
      });
    }
    if (path === '/accounts') return respond([{ id: 1, company_id: 1, employee_id: 2, phone: '+79991112233', username: '@sales', employee_name: 'Олег Соколов', telegram_user_id: 11, status: 'active', last_activity_at: null, created_at: '2026-09-01T10:00:00Z' }]);
    if (path === '/employees') return respond([{ id: 2, company_id: 1, name: 'Олег Соколов', position: 'Менеджер', is_active: true }]);
    if (path === '/contacts') return respond(contacts);
    if (path === '/companies/1') return respond(company);
    if (path === '/chats') return respond(chats);
    if (path === '/alerts' || path === '/tags' || path.endsWith('/messages')) return respond([]);
    const chat = path.match(/^\/chats\/(\d+)$/);
    if (chat) return respond({ ...chats[Number(chat[1]) - 1], contact: contacts[Number(chat[1]) - 1] });
    return respond({ error: 'not found' }, 404);
  });
  return queries;
}

test('question returns a chat card that opens the chat, and the dialog survives a reload', async ({ page }) => {
  const queries = await mockBackend(page);
  await page.goto('/chats');
  await page.getByRole('link', { name: 'AI-помощник' }).click();
  await expect(page).toHaveURL(/\/assistant$/);
  await expect(page.getByRole('heading', { name: 'AI-помощник', level: 1 })).toBeVisible();

  const field = page.getByLabel('Вопрос помощнику');
  await field.fill('Где обсуждали скидку?');
  await field.press('Enter');
  await expect(page.getByText('Скидку обсуждали в одном чате', { exact: true })).toBeVisible();
  await expect(page.getByText('Просила скидку 10%', { exact: true })).toBeVisible();
  await expect(field).toBeFocused();
  expect(queries).toEqual([{ question: 'Где обсуждали скидку?', history: [] }]);

  await page.reload();
  await expect(page.getByText('Где обсуждали скидку?', { exact: true })).toBeVisible();
  expect(queries).toHaveLength(1);

  await page.getByRole('link', { name: 'Перейти в чат: Марина Белова' }).click();
  await expect(page).toHaveURL(/\/chats\?view=split&chat_id=2$/);
  await expect(page.getByRole('heading', { name: 'Марина Белова', exact: true })).toBeVisible();

  await page.goBack();
  await page.getByLabel('Вопрос помощнику').fill('А ещё?');
  await page.getByRole('button', { name: 'Отправить' }).click();
  await expect(page.getByText('Скидку обсуждали в одном чате', { exact: true })).toHaveCount(2);
  expect(queries[1]).toEqual({
    question: 'А ещё?',
    history: [
      { role: 'user', content: 'Где обсуждали скидку?' },
      { role: 'assistant', content: 'Скидку обсуждали в одном чате' },
    ],
  });
});

test('a chat confirmed personal in another session is not replayed to the assistant', async ({ page }) => {
  const queries = await mockBackend(page);
  await page.goto('/assistant');
  const field = page.getByLabel('Вопрос помощнику');
  await field.fill('Где обсуждали скидку?');
  await field.press('Enter');
  await expect(page.getByText('Скидку обсуждали в одном чате', { exact: true })).toBeVisible();
  await page.route('**/api/chats/2?*', (route) => route.fulfill({ json: {
    id: 2, tags: [{ slug: 'личный-чат', source: 'manual', state: 'active' }],
  } }));
  await field.fill('Что нового?');
  await field.press('Enter');
  await expect.poll(() => queries.length).toBe(2);
  expect(queries[1].history).toEqual([]);
  await expect(page.getByText('Где обсуждали скидку?', { exact: true })).toHaveCount(0);
});

test('a manager can open the assistant, and signing out deletes the dialog', async ({ page }) => {
  await page.addInitScript(() => localStorage.setItem('telecorp.auth-token.v1', 'manager-token'));
  await mockBackend(page);
  await page.route('**/api/me', (route) => route.fulfill({
    json: { user: { id: 2, company_id: 1, role: 'manager', employee_id: 2, email: 'manager@example.invalid' }, company },
  }));
  await page.goto('/assistant');
  await expect(page.getByRole('link', { name: 'AI-помощник' })).toBeVisible();
  await expect(page.getByRole('link', { name: 'Дашборд' })).toHaveCount(0);
  await page.getByLabel('Вопрос помощнику').fill('Где обсуждали скидку?');
  await page.getByRole('button', { name: 'Отправить' }).click();
  await expect(page.getByRole('link', { name: 'Перейти в чат: Марина Белова' })).toBeVisible();

  await page.getByRole('button', { name: 'Выйти' }).click();
  await expect(page.getByText('Где обсуждали скидку?', { exact: true })).toHaveCount(0);
  expect(await page.evaluate(() => JSON.stringify(sessionStorage))).not.toContain('скидку');
});

test('a long answer fits a mobile screen without horizontal scrolling', async ({ page }) => {
  await page.setViewportSize({ width: 320, height: 640 });
  await mockBackend(page, { answer: `${longWord}\n${'Строка ответа\n'.repeat(60)}`, reason: longWord });
  await page.goto('/assistant');
  await page.getByRole('button', { name: 'Открыть меню' }).click();
  await page.getByRole('link', { name: 'AI-помощник' }).click();
  await page.getByLabel('Вопрос помощнику').fill('Где обсуждали скидку?');
  await page.getByRole('button', { name: 'Отправить' }).click();
  const link = page.getByRole('link', { name: 'Перейти в чат: Марина Белова' });
  await expect(link).toBeVisible();

  // The feed shows the new message from its start, and the composer stays on the screen.
  await expect(page.getByText('Где обсуждали скидку?', { exact: true })).toBeInViewport();
  await expect(page.getByRole('button', { name: 'Отправить' })).toBeInViewport();
  const overflow = (selector: string) =>
    page.locator(selector).evaluate((element) => element.scrollWidth - element.clientWidth);
  expect(await overflow('html')).toBe(0);
  expect(await overflow('main')).toBe(0);
  expect(await overflow('[role="log"]')).toBe(0);
  await link.scrollIntoViewIfNeeded();
  await expect(link).toBeInViewport({ ratio: 1 });
});
