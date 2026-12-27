import { expect, test, type Page } from '@playwright/test';

async function metricsBackend(page: Page, role: 'owner' | 'manager') {
  const requests: string[] = [];
  const saved: Record<string, unknown>[] = [];
  const company = { id: 1, name: 'Аналитика', timezone: 'Europe/Moscow', no_reply_threshold: 7_200_000_000_000 };
  await page.addInitScript(() => localStorage.setItem('telecorp.auth-token.v1', 'metrics-test'));
  await page.route('**/api/**', (route) => {
    const request = route.request();
    const path = new URL(request.url()).pathname.replace(/^\/api/, '');
    const respond = (json: unknown, status = 200) => route.fulfill({ status, json });
    if (path === '/me') return respond({
      company,
      user: { id: 1, company_id: 1, role, employee_id: 1, email: 'metrics@example.invalid' },
    });
    if (path === '/companies/1') return respond(company);
    if (!path.startsWith('/analytics/metrics/')) return respond([]);
    const key = request.method() + ' ' + path;
    requests.push(key);
    if (key === 'GET /analytics/metrics/widgets') return respond(saved);
    if (key === 'POST /analytics/metrics/query') {
      const { formula } = request.postDataJSON();
      return respond({
        unit: 'number', series: [], total: formula?.op === 'div' ? 0.8 : 90,
        operands: { messages_in: 50, messages_out: 40 },
      });
    }
    if (key === 'POST /analytics/metrics/widgets') {
      saved.push({ id: 3, position: 0, ...request.postDataJSON() });
      return respond(saved[0], 201);
    }
    if (key === 'PATCH /analytics/metrics/widgets/3') {
      Object.assign(saved[0], request.postDataJSON());
      return respond(saved[0]);
    }
    if (key === 'DELETE /analytics/metrics/widgets/3') {
      saved.splice(0, 1);
      return route.fulfill({ status: 204 });
    }
    return respond({ error: 'Unexpected metrics request' }, 404);
  });
  return { requests, saved };
}

test('owner previews a ratio, restores it after reload, edits the operation and deletes the widget', async ({ page }) => {
  const backend = await metricsBackend(page, 'owner');
  await page.goto('/metrics');
  await expect(page.getByRole('link', { name: 'Метрики', exact: true })).toBeVisible();
  await page.getByRole('button', { name: 'Добавить виджет', exact: true }).click();
  const editor = page.getByRole('dialog', { name: 'Новый виджет' });
  await editor.getByText('Соотношение исходящих и входящих', { exact: true }).click();
  await editor.getByLabel('Название', { exact: true }).fill('Доля ответов');
  const save = editor.getByRole('button', { name: 'Сохранить', exact: true });
  await expect(save).toBeDisabled();
  await editor.getByRole('button', { name: 'Рассчитать' }).click();
  await expect(editor.getByText('0,8', { exact: true })).toBeVisible();
  await expect(editor.getByText('Исходящие · 40')).toBeVisible();
  await expect(editor.getByText('Входящие · 50')).toBeVisible();
  await save.click();
  const card = page.getByRole('article', { name: 'Доля ответов' });
  await expect(card).toBeVisible();
  expect(backend.saved).toMatchObject([{
    title: 'Доля ответов', chart_type: 'kpi',
    query: { formula: { op: 'div', left: { metric: 'messages_out' }, right: { metric: 'messages_in' } } },
  }]);
  await page.reload();
  await expect(card.getByText('0,8', { exact: true })).toBeVisible();
  await card.getByRole('button', { name: 'Изменить' }).click();
  const edit = page.getByRole('dialog', { name: 'Изменить виджет' });
  await edit.getByLabel('Название', { exact: true }).fill('Всего');
  await edit.getByLabel('Действие 1', { exact: true }).selectOption('add');
  await expect(edit.getByRole('button', { name: 'Сохранить' })).toBeDisabled();
  await edit.getByRole('button', { name: 'Рассчитать' }).click();
  await expect(edit.getByText('90', { exact: true })).toBeVisible();
  await edit.getByRole('button', { name: 'Сохранить' }).click();
  const updated = page.getByRole('article', { name: 'Всего' });
  await expect(updated.getByText('90', { exact: true })).toBeVisible();
  expect(backend.saved).toMatchObject([{ id: 3, title: 'Всего', query: { formula: { op: 'add' } } }]);
  await updated.getByRole('button', { name: 'Удалить' }).click();
  await page.getByRole('dialog', { name: 'Удалить виджет?' }).getByRole('button', { name: 'Удалить', exact: true }).click();
  await expect(updated).toHaveCount(0);
  expect(backend.saved).toEqual([]);
});

test('manager cannot load metrics by direct URL or navigation', async ({ page }) => {
  const backend = await metricsBackend(page, 'manager');
  await page.goto('/metrics');
  await expect(page).toHaveURL(/\/chats(?:\?|$)/);
  await expect(page.getByRole('banner').getByText('Менеджер', { exact: true })).toBeVisible();
  await expect(page.getByRole('link', { name: 'Метрики', exact: true })).toHaveCount(0);
  expect(backend.requests).toEqual([]);
});
