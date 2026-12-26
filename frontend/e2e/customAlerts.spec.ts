import { expect, test } from '@playwright/test';

test('owner manages rules and two custom alerts on one chat keep their own history', async ({ page }) => {
  const rules: { id: number; name: string; condition: string; is_active: boolean }[] = [];
  const alerts = [
    { id: 1, rule_id: 1, rule_name: 'Возврат', rule_condition: 'Клиент запрашивает возврат денег', resolved_at: null as string | null },
    { id: 2, rule_id: 2, rule_name: 'Конкурент', rule_condition: 'Клиент упоминает конкурента', resolved_at: null as string | null },
  ];
  await page.route('**/api/**', (route) => {
    const request = route.request();
    const url = new URL(request.url());
    const path = url.pathname.replace(/^\/api/, '');
    const method = request.method();
    const respond = (json: unknown, status = 200) => route.fulfill({ status, json });
    if (path === '/alert-rules' && method === 'GET') return respond(rules);
    if (path === '/alert-rules' && method === 'POST') {
      const body = request.postDataJSON() as Omit<(typeof rules)[number], 'id'>;
      const rule = { id: 1, ...body };
      rules.push(rule);
      return respond(rule, 201);
    }
    if (path === '/alert-rules/1' && method === 'PATCH') {
      Object.assign(rules[0], request.postDataJSON());
      return respond(rules[0]);
    }
    if (path === '/alert-rules/1' && method === 'DELETE') {
      rules.splice(0, 1);
      return respond({ status: 'deleted' });
    }
    if (path === '/alerts/1/resolve' && method === 'POST') {
      alerts[0].resolved_at = new Date().toISOString();
      return respond({ status: 'resolved' });
    }
    if (path === '/alerts') {
      return respond(alerts
        .filter((alert) => Boolean(alert.resolved_at) === (url.searchParams.get('resolved') === 'true'))
        .map((alert) => ({ ...alert, company_id: 1, chat_id: 42, type: 'custom', created_at: '2026-12-01T10:00:00Z' })));
    }
    if (['/accounts', '/employees', '/chats', '/contacts'].includes(path)) return respond([]);
    return respond({ error: 'Endpoint unavailable in test' }, 404);
  });

  await page.goto('/alerts?type=custom');
  const refund = page.getByRole('article').filter({ hasText: 'Клиент запрашивает возврат денег' });
  const competitor = page.getByRole('article').filter({ hasText: 'Клиент упоминает конкурента' });
  await expect(refund).toBeVisible();
  await expect(competitor).toBeVisible();
  await expect(refund.getByRole('link', { name: 'Открыть чат' })).toHaveAttribute('href', /chat_id=42$/);

  await page.getByRole('button', { name: 'Правила алертов' }).click();
  const rulesDialog = page.getByRole('dialog', { name: 'Правила алертов' });
  await rulesDialog.getByLabel('Название правила', { exact: true }).fill('Возврат');
  await rulesDialog.getByLabel('Условие срабатывания', { exact: true }).fill('Клиент запрашивает возврат денег');
  await rulesDialog.getByRole('button', { name: 'Создать правило' }).click();
  const rule = rulesDialog.getByRole('listitem').filter({ hasText: 'Клиент запрашивает возврат денег' });
  await expect(rule.getByText('Включено')).toBeVisible();
  await rule.getByRole('button', { name: 'Отключить' }).click();
  await expect(rule.getByText('Отключено')).toBeVisible();
  await rule.getByRole('button', { name: 'Изменить' }).click();
  await rule.getByLabel('Новое название правила').fill('Возврат товара');
  await rule.getByRole('button', { name: 'Сохранить правило' }).click();
  await expect(rule.getByText('Возврат товара')).toBeVisible();
  await rule.getByRole('button', { name: 'Удалить', exact: true }).click();
  await rule.getByRole('button', { name: 'Удалить правило' }).click();
  await expect(rule).toHaveCount(0);
  await rulesDialog.getByRole('button', { name: 'Закрыть' }).click();

  await refund.getByRole('button', { name: 'Обработано' }).click();
  await expect(refund).toHaveCount(0);
  await expect(competitor).toBeVisible();
  await page.getByRole('button', { name: /Архив\s+1/ }).click();
  await expect(refund.getByText('Возврат', { exact: true })).toBeVisible();
  await expect(refund.getByText('Обработан')).toBeVisible();
});

test('manager sees scoped custom alerts for chats outside the first page', async ({ page }) => {
  await page.addInitScript(() => localStorage.setItem('telecorp.auth-token.v1', 'manager-test'));
  const requestedRules: string[] = [];
  await page.route('**/api/**', (route) => {
    const url = new URL(route.request().url());
    const path = url.pathname.replace(/^\/api/, '');
    if (path === '/me') return route.fulfill({ json: {
      user: { id: 2, company_id: 1, role: 'manager', employee_id: 2, email: 'manager@example.invalid' },
      company: { id: 1, name: 'Компания', timezone: 'Europe/Moscow', no_reply_threshold: 7_200_000_000_000 },
    } });
    if (path === '/alerts') return route.fulfill({ json: url.searchParams.get('resolved') === 'false' ? [{
      id: 1, company_id: 1, chat_id: 72, type: 'custom', rule_id: 1,
      rule_name: 'Возврат', rule_condition: 'Клиент запросил возврат денег',
      created_at: '2026-12-01T10:00:00Z', resolved_at: null,
    }, {
      id: 2, company_id: 1, chat_id: 73, type: 'no_reply', created_at: '2026-12-01T10:00:00Z',
    }, {
      id: 3, company_id: 1, chat_id: 74, type: 'personal_chat', created_at: '2026-12-01T10:00:00Z',
    }, {
      id: 4, company_id: 2, chat_id: 75, type: 'custom', created_at: '2026-12-01T10:00:00Z',
    }] : [] });
    if (path === '/alert-rules') requestedRules.push(path);
    return route.fulfill({ json: [] });
  });

  await page.goto('/alerts?type=custom');
  await expect(page.getByRole('heading', { name: 'Чат #72' })).toBeVisible();
  const menu = page.getByRole('link', { name: /Алерты/ });
  await expect(menu).toContainText('2');
  await expect(page.getByRole('heading', { name: 'Чат #73' })).toHaveCount(0);
  await menu.click();
  await expect(page.getByRole('button', { name: /Активные\s+2/ })).toBeVisible();
  await expect(page.getByRole('heading', { name: 'Чат #73' })).toBeVisible();
  await expect(page.getByRole('heading', { name: /Чат #7[45]/ })).toHaveCount(0);
  await expect(page.getByText('Возврат', { exact: true })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Правила алертов' })).toHaveCount(0);
  expect(requestedRules).toHaveLength(0);
});
