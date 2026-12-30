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
    if (path === '/tags') return respond([
      { id: 7, name: 'Доставка', slug: 'доставка' },
      { id: 8, name: 'Личный чат', slug: 'личный-чат' },
    ]);
    if (!path.startsWith('/analytics/metrics/')) return respond([]);
    const key = request.method() + ' ' + path;
    requests.push(key);
    if (key === 'GET /analytics/metrics/notifications') return respond({ items: [], unread: 0 });
    if (key === 'GET /analytics/metrics/widgets') return respond(saved);
    if (key === 'POST /analytics/metrics/query') {
      const { formula, metric, group_by, compare_previous } = request.postDataJSON();
      if (metric === 'overdue_share') return respond({ unit: 'percent', total: 25, series: [], sample_size: 4, threshold_triggered: true });
      if (metric === 'total_chats') return respond({ unit: 'count', total: 4, series: [] });
      if (metric === 'avg_response_time' || metric === 'max_response_time') return respond({
        unit: 'seconds', total: 90, series: group_by === 'employee' ? [
          { key: '12', label: 'Анна', value: 90 }, { key: '13', label: 'Пётр', value: null },
        ] : [],
      });
      if (group_by === 'tag') return respond({
        unit: 'count', total: 12,
        series: [{ key: '7', label: 'Доставка', value: 12 }],
        comparison: compare_previous ? {
          from: '2026-11-01', to: '2026-11-07', total: 8, delta: 4, percent: 50,
          series: [{ key: '7', label: 'Доставка', value: 8 }],
        } : undefined,
      });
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

test('owner switches between maximum delay and current chat metrics', async ({ page }) => {
  await metricsBackend(page, 'owner');
  await page.goto('/metrics');
  await page.getByRole('button', { name: 'Среднее время ответа' }).click();
  const editor = page.getByRole('dialog', { name: 'Новый виджет' });
  const metric = editor.getByLabel('Метрика', { exact: true });
  const calculate = editor.getByRole('button', { name: 'Рассчитать' });
  const compare = editor.getByLabel('Сравнить с предыдущим периодом');
  await metric.selectOption('max_response_time');
  await calculate.click();
  await expect(editor.getByRole('button', { name: 'По сотрудникам', exact: true })).toBeVisible();
  await compare.check();
  await metric.selectOption('total_chats');
  await expect(compare).toBeDisabled();
  await expect(compare).not.toBeChecked();
  await expect(editor.getByRole('option', { name: 'По дням' })).toBeDisabled();
  await calculate.click();
  await expect(editor.getByText('Текущий срез', { exact: true })).toBeVisible();
  await metric.selectOption('overdue_share');
  await editor.getByLabel('Проверить порог').check();
  await editor.getByLabel('Минимальная выборка').fill('4');
  await calculate.click();
  await expect(editor.getByText('25 %', { exact: true })).toBeVisible();
  await expect(editor.getByText('Рабочие чаты · 4 (минимум 4)')).toBeVisible();
  await expect(editor.getByRole('button', { name: 'Проверить на истории' })).toHaveCount(0);
});

test('daily history supports 366 days without enabling an oversized preview or save', async ({ page }) => {
  const backend = await metricsBackend(page, 'owner');
  await page.route('**/analytics/metrics/history*', (route) => route.fulfill({ json: {
    triggered_days: 0, evaluated_days: 366, insufficient_days: 0, missing_days: 0, days: [],
  } }));
  await page.goto('/metrics');
  await page.getByRole('button', { name: 'Среднее время ответа' }).click();
  const editor = page.getByRole('dialog', { name: 'Новый виджет' });
  await editor.getByLabel('Группировка', { exact: true }).selectOption('day');
  await editor.getByLabel('Начало периода').fill('2024-01-01');
  await editor.getByLabel('Конец периода').fill('2024-12-31');
  await editor.getByLabel('Проверить порог').check();
  await editor.getByLabel('Сравнить с предыдущим периодом').check();
  const calculate = editor.getByRole('button', { name: 'Рассчитать' });
  const save = editor.getByRole('button', { name: 'Сохранить' });
  const history = editor.getByRole('button', { name: 'Проверить на истории' });
  await expect(calculate).toBeDisabled();
  await expect(save).toBeDisabled();
  const request = page.waitForRequest('**/analytics/metrics/history*');
  await history.click();
  expect((await request).postDataJSON()).toMatchObject({
    group_by: 'day', from: '2024-01-01', to: '2024-12-31', compare_previous: false,
  });
  const dialog = page.getByRole('dialog', { name: 'Проверка порога по дням' });
  await expect(dialog.getByText('Проверено дней')).toContainText('366');
  await dialog.getByRole('button', { name: 'Закрыть' }).click();
  await expect(save).toBeDisabled();
  expect(backend.requests).not.toContain('POST /analytics/metrics/query');
  await editor.getByLabel('Конец периода').fill('2025-01-01');
  await expect(history).toHaveCount(0);
  await expect(calculate).toBeDisabled();
  await editor.getByLabel('Конец периода').fill('2024-07-18');
  await expect(calculate).toBeEnabled();
  await expect(save).toBeDisabled();
});

test('owner checks daily threshold with a minimum sample and restores it on the saved widget', async ({ page }) => {
  const backend = await metricsBackend(page, 'owner');
  const threshold = { op: 'gt', value: 3600, min_sample: 10, notify: true };
  const history = { triggered_days: 1, evaluated_days: 2, insufficient_days: 1, missing_days: 1, days: [
    { day: '2026-12-01', value: 3700, sample_size: 9, status: 'insufficient' },
    { day: '2026-12-02', value: 3700, sample_size: 10, status: 'triggered' },
    { day: '2026-12-03', value: 3600, sample_size: 10, status: 'not_triggered' },
    { day: '2026-12-04', value: null, sample_size: 0, status: 'missing' },
  ] };
  await page.route('**/analytics/metrics/history*', (route) => route.fulfill({ json: history }));
  await page.goto('/metrics');
  await page.getByRole('button', { name: 'Среднее время ответа' }).click();
  const editor = page.getByRole('dialog', { name: 'Новый виджет' });
  await editor.getByLabel('Начало периода').fill('2026-12-01');
  await editor.getByLabel('Конец периода').fill('2026-12-04');
  await editor.getByLabel('Проверить порог').check();
  const notify = editor.getByLabel('Уведомлять о срабатывании порога');
  await expect(notify).not.toBeChecked();
  await notify.check();
  await editor.getByLabel('Значение порога').fill('3600');
  await editor.getByLabel('Минимальная выборка').fill('10');
  await editor.getByRole('button', { name: 'Рассчитать' }).click();
  const request = page.waitForRequest('**/analytics/metrics/history*');
  await editor.getByRole('button', { name: 'Проверить на истории' }).click();
  expect((await request).postDataJSON()).toMatchObject({ threshold, metric: 'avg_response_time', from: '2026-12-01', to: '2026-12-04' });
  const dialog = page.getByRole('dialog', { name: 'Проверка порога по дням' });
  for (const day of history.days) {
    const label = { insufficient: 'Мало данных', triggered: 'Сработал', not_triggered: 'Не сработал', missing: 'Нет результата' };
    await expect(dialog.getByRole('row').filter({ hasText: day.day.split('-').reverse().join('.') })).toContainText(label[day.status as keyof typeof label]);
  }
  await dialog.getByRole('button', { name: 'Закрыть' }).click();
  await editor.getByRole('button', { name: 'Сохранить' }).click();
  const card = page.getByRole('article', { name: 'Среднее время ответа' });
  await expect(card).toBeVisible();
  expect(backend.saved).toMatchObject([{ query: { threshold } }]);
  await page.reload();
  await expect(card.getByText(/Уведомления включены/)).toBeVisible();
  await page.getByRole('button', { name: 'Уведомления по метрикам' }).click();
  const notifications = page.getByRole('dialog', { name: 'Уведомления по метрикам' });
  await expect(notifications.getByText('Уведомлений пока нет.')).toBeVisible();
  await notifications.getByRole('button', { name: 'Закрыть' }).click();
  await card.getByRole('button', { name: 'Проверить на истории' }).click();
  await expect(dialog.getByText('Срабатываний')).toContainText('1');
});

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

test('tag grouping and comparison survive saving and reloading a widget', async ({ page }) => {
  const backend = await metricsBackend(page, 'owner');
  await page.goto('/metrics');
  await page.getByRole('button', { name: 'Добавить виджет', exact: true }).click();
  const editor = page.getByRole('dialog', { name: 'Новый виджет' });
  await editor.getByLabel('Название', { exact: true }).fill('Сообщения по тегам');
  await editor.getByRole('button', { name: 'Показатель', exact: true }).click();
  await editor.getByLabel('Метрика', { exact: true }).selectOption('total_messages');
  await editor.getByLabel('Группировка', { exact: true }).selectOption('tag');
  await editor.getByLabel('Начало периода').fill('2026-11-08');
  await editor.getByLabel('Конец периода').fill('2026-11-14');
  await editor.getByText('Фильтры', { exact: true }).click();
  await expect(editor.getByRole('checkbox', { name: 'Личный чат' })).toHaveCount(0);
  for (const name of ['Доставка', 'Переговоры', 'Новый лид', 'Срочно', 'Кастомный']) {
    await editor.getByRole('checkbox', { name, exact: true }).check();
  }
  const filters = { tag_ids: [7], statuses: ['negotiation', 'new_lead'], alert_types: ['urgent', 'custom'] };
  await editor.getByRole('checkbox', { name: 'Сравнить с предыдущим периодом' }).check();
  const calculation = page.waitForRequest('**/analytics/metrics/query*');
  await editor.getByRole('button', { name: 'Рассчитать' }).click();
  expect((await calculation).postDataJSON().filters).toEqual(filters);
  await expect(editor.getByRole('columnheader', { name: 'Тег', exact: true })).toBeVisible();
  await expect(editor.getByRole('row').filter({ hasText: 'Доставка' })).toContainText('8');
  await editor.getByRole('button', { name: 'Сохранить', exact: true }).click();
  const card = page.getByRole('article', { name: 'Сообщения по тегам' });
  await expect(card).toBeVisible();
  expect(backend.saved).toMatchObject([{
    chart_type: 'table',
    query: { metric: 'total_messages', group_by: 'tag', compare_previous: true, from: '2026-11-08', to: '2026-11-14', filters },
  }]);
  await page.reload();
  const row = card.getByRole('row').filter({ hasText: 'Доставка' });
  await expect(row.getByRole('cell', { name: '12', exact: true })).toBeVisible();
  await expect(row.getByRole('cell', { name: '8', exact: true })).toBeVisible();
  await expect(card).toContainText('Предыдущий период · 01.11.2026 — 07.11.2026');
  await expect(card).toContainText('Изменение +4 (+50 %)');
  await expect(card).toContainText('Типы алертов · Срочно, Кастомный');
  await page.route('**/analytics/metrics/chats?**', (route) => route.fulfill({ json: { chats: [] } }));
  const previous = page.waitForRequest('**/analytics/metrics/chats?**');
  await row.getByRole('button', { name: '8', exact: true }).click();
  const request = await previous;
  expect(new URL(request.url()).searchParams.get('group_key')).toBe('7');
  expect(request.postDataJSON()).toMatchObject({
    metric: 'total_messages', group_by: 'tag', compare_previous: false, from: '2026-11-01', to: '2026-11-07', filters,
  });
  const details = page.getByRole('dialog', { name: 'Чаты в расчёте' });
  await expect(details.getByText('Нет доступных чатов')).toBeVisible();
  await details.getByRole('button', { name: 'Закрыть' }).click();
  await card.getByRole('button', { name: 'Изменить' }).click();
  const edit = page.getByRole('dialog', { name: 'Изменить виджет' });
  await expect(edit.getByLabel('Группировка', { exact: true })).toHaveValue('tag');
  await expect(edit.getByRole('checkbox', { name: 'Сравнить с предыдущим периодом' })).toBeChecked();
  await edit.getByText('Фильтры · 5', { exact: true }).click();
  await expect(edit.getByRole('checkbox', { name: 'Доставка' })).toBeChecked();
  await edit.getByRole('button', { name: 'Сбросить фильтры' }).click();
  const reset = page.waitForRequest('**/analytics/metrics/query*');
  await edit.getByRole('button', { name: 'Рассчитать' }).click();
  expect((await reset).postDataJSON()).not.toHaveProperty('filters');
});

test('owner drills down from average reply time through an employee and retries pagination before opening a chat', async ({ page }) => {
  await metricsBackend(page, 'owner');
  let failed = false;
  await page.route('**/analytics/metrics/chats?**', (route) => {
    const request = route.request();
    const params = new URL(request.url()).searchParams;
    expect(params.get('company_id')).toBe('1');
    expect(params.get('group_key')).toBe('12');
    expect(request.postDataJSON()).toMatchObject({ metric: 'avg_response_time', group_by: 'employee', compare_previous: false });
    if (!params.has('after_id')) return route.fulfill({
      json: { chats: [{ chat_id: 20, contact_name: 'Виктор', account_label: 'Продажи' }], next_after_id: 20 },
    });
    expect(params.get('after_id')).toBe('20');
    if (!failed) {
      failed = true;
      return route.fulfill({ status: 503, json: { error: 'busy' } });
    }
    return route.fulfill({ json: { chats: [{ chat_id: 27, contact_name: 'Ирина', account_label: 'Продажи' }] } });
  });
  await page.goto('/metrics');
  await page.getByRole('button', { name: 'Среднее время ответа', exact: true }).click();
  await page.getByRole('button', { name: 'Рассчитать' }).click();
  await page.getByRole('button', { name: 'Сохранить', exact: true }).click();
  const card = page.getByRole('article', { name: 'Среднее время ответа' });
  await card.getByRole('button', { name: 'По сотрудникам' }).click();
  await expect(page.getByRole('button', { name: /Пётр/ })).toBeDisabled();
  await page.getByRole('button', { name: /Анна/ }).click();
  const details = page.getByRole('dialog', { name: 'Чаты в расчёте' });
  await details.getByRole('button', { name: 'Показать ещё' }).click();
  await details.getByRole('button', { name: 'Повторить' }).click();
  await expect(details.getByRole('link', { name: /Виктор/ })).toHaveCount(1);
  await details.getByRole('link', { name: /Ирина/ }).click();
  await expect(page).toHaveURL(/\/chats\?view=split&chat_id=27$/);
});

test('manager cannot load metrics by direct URL or navigation', async ({ page }) => {
  const backend = await metricsBackend(page, 'manager');
  await page.goto('/metrics');
  await expect(page).toHaveURL(/\/chats(?:\?|$)/);
  await expect(page.getByRole('banner').getByText('Менеджер', { exact: true })).toBeVisible();
  await expect(page.getByRole('link', { name: 'Метрики', exact: true })).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Уведомления по метрикам' })).toHaveCount(0);
  expect(backend.requests).toEqual([]);
});
