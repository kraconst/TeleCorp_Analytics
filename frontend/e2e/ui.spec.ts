import { expect, test, type Page, type Route } from '@playwright/test';

function fulfill(route: Route, data: unknown, status = 200) {
  return route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(data) });
}

test('failed session storage after invite prevents switching users until successful login', async ({ page }) => {
  await mockBackend(page);
  const user = { id: 2, company_id: 1, role: 'manager', employee_id: 2, email: 'invitee@example.invalid' };
  await page.route('**/api/auth/invite/accept', (route) => fulfill(route, { user, token: 'invite-session' }));
  await page.route('**/api/auth/login', (route) => fulfill(route, { user, token: 'retry-session' }));
  await page.addInitScript(() => {
    const key = 'telecorp.auth-token.v1';
    localStorage.setItem(key, 'previous-session');
    const write = Storage.prototype.setItem;
    Storage.prototype.setItem = function (name, value) {
      if (name === key) {
        Storage.prototype.setItem = write;
        throw new DOMException('Storage denied', 'QuotaExceededError');
      }
      write.call(this, name, value);
    };
  });
  await page.goto('/chats#invite=synthetic');
  await page.getByLabel(/Новый пароль/).fill('test-invite-password');
  await page.getByRole('button', { name: 'Принять приглашение' }).click();
  await expect(page.getByText('Не удалось сохранить сессию')).toBeVisible();
  await expect(page.getByRole('banner')).toHaveCount(0);
  expect(await page.evaluate(() => localStorage.getItem('telecorp.auth-token.v1'))).toBeNull();

  await page.getByLabel('Email', { exact: true }).fill(user.email);
  await page.getByLabel('Пароль', { exact: true }).fill('test-invite-password');
  await page.getByRole('button', { name: 'Войти', exact: true }).click();
  await expect(page.getByRole('banner').getByText(user.email)).toBeVisible();
  expect(await page.evaluate(() => localStorage.getItem('telecorp.auth-token.v1'))).toBe('retry-session');
});

async function mockBackend(page: Page, options: {
  secondAlert?: boolean;
  unknownChatStatus?: boolean;
  connectingAccount?: boolean;
  longSummary?: boolean;
  handoverConflict?: boolean;
  closeReplyWaitOnGenerate?: boolean;
} = {}) {
  const requestedMessageOffsets: number[] = [];
  const accountRequests: number[] = [];
  const employeeRequests: number[] = [];
  const accountAssignments: number[] = [];
  const deactivationRequests: { transfers: { account_id: number; employee_id: number }[] }[] = [];
  const accounts = [
    { id: 1, company_id: 1, employee_id: 1, phone: '+79991112233', username: '@sales_anna', employee_name: 'Анна Ковалёва', telegram_user_id: 11, status: 'active', last_activity_at: '2026-11-25T10:00:00Z', created_at: '2026-09-01T10:00:00Z' },
    { id: 2, company_id: 1, employee_id: 2, phone: '+79994445566', username: '@support_oleg', employee_name: 'Олег Соколов', telegram_user_id: 12, status: 'active', last_activity_at: null, created_at: '2026-09-02T10:00:00Z' },
  ];
  if (options.connectingAccount) accounts[0].status = 'connecting';
  const employees = [
    { id: 1, company_id: 1, name: 'Анна Ковалёва', position: 'Старший менеджер', is_active: true },
    { id: 2, company_id: 1, name: 'Олег Соколов', position: 'Менеджер поддержки', is_active: true },
    { id: 3, company_id: 1, name: 'Наталья Волкова', position: 'Владелец', is_active: true },
  ];
  const contacts = [
    { id: 1, company_id: 1, telegram_user_id: 101, name: 'Алексей Смирнов', username: 'asmirnov' },
    { id: 2, company_id: 1, telegram_user_id: 102, name: 'Марина Белова', username: 'marina_b' },
  ];
  const chats = [
    { id: 1, account_id: 1, contact_id: 1, status: 'action_required', status_source: 'auto', priority: 'high', last_message_at: '2026-11-25T14:02:00Z', awaiting_reply_since: new Date(Date.now() - 3 * 3600_000).toISOString(), unread_count: 3 },
    { id: 2, account_id: 2, contact_id: 2, status: 'negotiation', status_source: 'manual', priority: 'normal', last_message_at: '2026-11-25T12:45:00Z', awaiting_reply_since: null, unread_count: 0 },
  ];
  const summary = { chat_id: 1, topic: 'КП и счёт с НДС на 15 лицензий', agreements: 'Согласована скидка 10% при оплате до пятницы', next_step: 'Выставить счёт и отправить PDF в чат', open_questions: 'Проверить реквизиты юридического лица', risk: 'high', last_message_id: 120, generated_at: '2026-11-25T14:05:00Z' };
  if (options.longSummary) summary.topic = 'ДлинныйИдентификатор'.repeat(20);
  if (options.unknownChatStatus) chats[0].status = 'unexpected-db-value';
  const messages = Array.from({ length: 120 }, (_, index) => {
    const id = index + 1;
    return { id, chat_id: 1, telegram_message_id: id, direction: id % 2 ? 'in' : 'out', text: id === 120 ? 'Когда пришлёте счёт с НДС?' : `Сообщение ${id}`, media_type: null, sent_at: new Date(Date.UTC(2026, 10, 20, 9) + id * 60_000).toISOString() };
  });
  let alertResolvedAt: string | null = null;
  let accountConnectStarted = false;
  let accountConnectPolls = 0;

  await page.route('**/api/**', async (route) => {
    const request = route.request();
    const url = new URL(request.url());
    const path = url.pathname.replace(/^\/api/, '');
    if (path === '/accounts' && request.method() === 'GET') {
      accountRequests.push(Date.now());
      return fulfill(route, accounts);
    }
    if (path === '/accounts' && request.method() === 'POST') {
      const body = request.postDataJSON() as { employee_id: number; phone: string; username?: string };
      const employee = employees.find((item) => item.id === body.employee_id)!;
      const account = { id: 3, company_id: 1, employee_id: body.employee_id, phone: body.phone, username: body.username ?? '', employee_name: employee.name, telegram_user_id: 0, status: 'connecting', last_activity_at: null, created_at: new Date().toISOString() };
      accounts.push(account);
      return fulfill(route, account, 201);
    }
    if (path === '/accounts/3/connect' && request.method() === 'POST') {
      expect(request.postDataJSON()).toEqual({ mode: 'qr' });
      accountConnectStarted = true;
      return fulfill(route, { state: 'waiting_qr', qr_url: 'tg://login?token=test' });
    }
    if (path === '/accounts/3/connect/status' && request.method() === 'GET') {
      if (!accountConnectStarted) return fulfill(route, { state: 'idle' });
      accountConnectPolls += 1;
      if (accountConnectPolls === 1) {
        return fulfill(route, { state: 'waiting_qr', qr_url: 'tg://login?token=test' });
      }
      const account = accounts.find((item) => item.id === 3)!;
      account.status = 'active';
      return fulfill(route, { state: 'active' });
    }
    const assignMatch = path.match(/^\/accounts\/(\d+)\/assign$/);
    if (assignMatch && request.method() === 'POST') {
      const account = accounts.find((item) => item.id === Number(assignMatch[1]))!;
      accountAssignments.push(account.id);
      const body = request.postDataJSON() as { employee_id: number };
      account.employee_id = body.employee_id;
      account.employee_name = employees.find((item) => item.id === body.employee_id)!.name;
      return fulfill(route, { status: 'assigned' });
    }
    if (path === '/employees/1/deactivate' && request.method() === 'POST') {
      const body = request.postDataJSON() as (typeof deactivationRequests)[number];
      deactivationRequests.push(body);
      if (options.handoverConflict) return fulfill(route, { error: 'Список аккаунтов изменился' }, 409);
      for (const transfer of body.transfers) {
        const account = accounts.find((item) => item.id === transfer.account_id)!;
        account.employee_id = transfer.employee_id;
        account.employee_name = employees.find((item) => item.id === transfer.employee_id)!.name;
      }
      employees[0].is_active = false;
      return fulfill(route, { status: 'deactivated' });
    }
    if (path === '/employees') {
      employeeRequests.push(Date.now());
      return fulfill(route, employees);
    }
    if (path === '/contacts') return fulfill(route, contacts);
    if (path === '/companies/1') return fulfill(route, { id: 1, name: 'ООО «Север»', timezone: 'Europe/Moscow', no_reply_threshold: 7_200_000_000_000, created_at: '2026-09-01T00:00:00Z' });
    if (path === '/analytics/dashboard') return fulfill(route, {
      messages_in: 1420, messages_out: 1180, active_chats: 85, new_contacts: 34,
      avg_response_time: 240_000_000_000,
      unanswered_chats: chats.filter((chat) => chat.awaiting_reply_since !== null).length,
    });
    if (path === '/analytics/accounts') return fulfill(route, [{ account_id: 1, username: '@sales_anna', employee_name: accounts[0].employee_name, messages_in: 850, messages_out: 720, total_messages: 1570, active_chats: 52, new_contacts: 21, avg_response_time: 180_000_000_000 }]);
    if (path === '/alerts') {
      const alerts = [{ id: 1, company_id: 1, chat_id: 1, type: 'no_reply', created_at: '2026-11-25T14:10:00Z', resolved_at: alertResolvedAt }];
      if (options.secondAlert) alerts.push({ id: 2, company_id: 1, chat_id: 2, type: 'complaint', created_at: '2026-11-25T14:12:00Z', resolved_at: null });
      const resolved = url.searchParams.get('resolved') ?? 'false';
      // Like GET /alerts, scope the manager fixture by account before pagination of /chats.
      const scoped = request.headers().authorization === 'Bearer manager-token'
        ? alerts.filter((alert) => alert.chat_id === 2)
        : alerts;
      return fulfill(route, scoped.filter((alert) => resolved === 'all' || (resolved === 'true') === Boolean(alert.resolved_at)));
    }
    if (path === '/alerts/1/resolve' && request.method() === 'POST') {
      alertResolvedAt = new Date().toISOString();
      return fulfill(route, { status: 'resolved' });
    }
    if (path === '/chats/1/status' && request.method() === 'POST') {
      const body = request.postDataJSON() as { status: string };
      chats[0].status = body.status;
      chats[0].status_source = 'manual';
      return fulfill(route, { status: 'updated' });
    }
    if (options.closeReplyWaitOnGenerate && path === '/chats/1/summary/generate' && request.method() === 'POST') {
      chats[0].awaiting_reply_since = null;
      alertResolvedAt = new Date().toISOString();
      return fulfill(route, summary);
    }
    if (path === '/chats/1/messages') {
      const offset = Number(url.searchParams.get('offset') ?? 0);
      const limit = Number(url.searchParams.get('limit') ?? 50);
      requestedMessageOffsets.push(offset);
      return fulfill(route, messages.slice(offset, offset + limit));
    }
    if (path === '/chats/1/analytics') return fulfill(route, { chat_id: 1, total_messages: messages.length, messages_in: 60, messages_out: 60, media_messages: 0, response_count: 60, avg_response_seconds: 185.5, max_response_seconds: 2280, unanswered_messages: 1, awaiting_reply_since: chats[0].awaiting_reply_since, first_message_at: messages[0].sent_at, last_message_at: messages[messages.length - 1].sent_at, daily_activity: [{ day: '2026-11-20', messages_in: 60, messages_out: 60 }] });
    if (path === '/chats/2/analytics') return fulfill(route, { chat_id: 2, total_messages: 0, messages_in: 0, messages_out: 0, media_messages: 0, response_count: 0, avg_response_seconds: null, max_response_seconds: null, unanswered_messages: 0, awaiting_reply_since: null, first_message_at: null, last_message_at: null, daily_activity: [] });
    if (path === '/chats/1') return fulfill(route, { ...chats[0], contact: contacts[0], summary });
    if (path === '/chats/2') return fulfill(route, { ...chats[1], contact: contacts[1] });
    if (path === '/chats') {
      const status = url.searchParams.get('status');
      const employeeId = Number(url.searchParams.get('employee_id') ?? 0);
      const unanswered = url.searchParams.get('unanswered') === 'true';
      const filtered = chats.filter((chat) => (!unanswered || chat.awaiting_reply_since) && (!status || chat.status === status) && (!employeeId || accounts.find((account) => account.id === chat.account_id)?.employee_id === employeeId));
      return fulfill(route, filtered);
    }
    return fulfill(route, { error: `Not mocked: ${request.method()} ${path}` }, 404);
  });
  return { messages, requestedMessageOffsets, chats, summary, accountRequests, employeeRequests, accounts, accountAssignments, deactivationRequests };
}

test('scheduled refresh picks up new messages once without navigation', async ({ page }) => {
  await page.clock.install();
  const { messages, chats, requestedMessageOffsets } = await mockBackend(page);
  await page.goto('/chats?view=split&chat_id=1');
  await expect(page.getByText('Когда пришлёте счёт с НДС?', { exact: true })).toBeVisible();
  messages.push({ ...messages[119], id: 121, telegram_message_id: 121, direction: 'in',
    text: 'Фоновое сообщение', sent_at: new Date().toISOString() });
  chats[0].last_message_at = messages[120].sent_at;
  chats[0].unread_count = 37;
  await page.clock.fastForward(31_000);
  const incoming = page.getByText('Фоновое сообщение', { exact: true });
  await expect(incoming).toBeInViewport();
  await expect(page.getByRole('button', { name: /Алексей Смирнов/ }).filter({ hasText: '37' })).toBeVisible();
  const next = page.waitForResponse(response => response.url().includes('/chats/1/analytics'));
  await page.clock.fastForward(31_000);
  await next;
  await expect(incoming).toHaveCount(1);
  expect(requestedMessageOffsets).toEqual([70, 120]);
});

test('deep link loads latest history and persists manual status after reload', async ({ page }, testInfo) => {
  const backend = await mockBackend(page);
  await page.goto('/chats?view=split&status=action_required&chat_id=1');
  await expect(page.getByRole('heading', { name: 'Алексей Смирнов', exact: true })).toBeVisible();
  await expect(page.getByText('Когда пришлёте счёт с НДС?', { exact: true })).toBeVisible();
  await expect(page.getByText('КП и счёт с НДС на 15 лицензий', { exact: true })).toBeVisible();
  expect(backend.requestedMessageOffsets[0]).toBe(70);
  await page.screenshot({ path: testInfo.outputPath('chats-desktop.png'), fullPage: true });
  await page.getByLabel('Изменить статус чата').selectOption('interested');
  await expect(page.getByText('Статус чата обновлён', { exact: true })).toBeVisible();
  await page.reload();
  await expect(page.getByLabel('Изменить статус чата')).toHaveValue('interested');
  await expect(page.getByText('Вне фильтра', { exact: true })).toBeVisible();
});

test('manager waiting badge disappears from the chat list after a status change', async ({ page }) => {
  const backend = await mockBackend(page);
  backend.chats[0].status = 'waiting_reply';

  await page.goto('/chats?view=split&chat_id=1');
  const chatRow = page.getByRole('region', { name: 'Список чатов' })
    .getByRole('button', { name: /Алексей Смирнов/ });
  const waitingBadge = chatRow.getByText('Менеджер ждёт ответа', { exact: true });
  const clientTimer = chatRow.getByText('Клиент ждёт ответа');
  await expect(waitingBadge).toBeVisible();
  await expect(clientTimer).toBeVisible();

  await page.getByLabel('Изменить статус чата').selectOption('negotiation');
  await expect(page.getByText('Статус чата обновлён', { exact: true })).toBeVisible();
  await expect(chatRow.getByText('Переговоры', { exact: true })).toBeVisible();
  await expect(waitingBadge).toHaveCount(0);
  await expect(clientTimer).toBeVisible();
});

test('closing client waiting refreshes the chat list, dashboard and alerts', async ({ page }) => {
  await mockBackend(page, { closeReplyWaitOnGenerate: true });
  await page.goto('/dashboard');
  const dashboard = page.getByRole('link', { name: /Чаты без ответа/ });
  await expect(dashboard).toContainText('1');
  const navigation = page.getByRole('navigation');
  await navigation.getByRole('link', { name: 'Чаты', exact: true }).click();

  const chatList = page.getByRole('region', { name: 'Список чатов' });
  const timer = chatList.getByText('Клиент ждёт ответа');
  await expect(timer).toBeVisible();
  await page.getByRole('button', { name: 'Обновить саммари', exact: true }).click();
  await expect(page.getByText('Саммари обновлено', { exact: true })).toBeVisible();
  await expect(timer).toHaveCount(0);

  await navigation.getByRole('link', { name: 'Дашборд', exact: true }).click();
  await expect(dashboard).toContainText('0');
  await dashboard.click();
  await expect(page).toHaveURL(/unanswered=true/);
  await expect(chatList.getByText('Чаты не найдены', { exact: true })).toBeVisible();

  await navigation.getByRole('link', { name: /Алерты/ }).click();
  await expect(page.getByRole('heading', { name: 'Активных алертов нет' })).toBeVisible();
  await page.getByRole('button', { name: /Архив\s+1/ }).click();
  await expect(page.getByText('Обработан', { exact: true })).toBeVisible();
});

test('a stale summary edit keeps the draft and reloads the latest version', async ({ page }) => {
  const backend = await mockBackend(page);
  let chatFetchUnavailable = false;
  await page.route(/\/api\/chats\/1(?:\?|$)/, (route) => chatFetchUnavailable
    ? fulfill(route, { error: 'Временный сбой загрузки чата' }, 503)
    : route.fallback());
  const edits: { topic: string; base_generated_at: string }[] = [];
  await page.route(/\/api\/chats\/1\/summary(?:\?|$)/, (route) => {
    if (route.request().method() !== 'POST') return route.fallback();
    const edit = route.request().postDataJSON() as (typeof edits)[number];
    edits.push(edit);
    if (edit.base_generated_at !== backend.summary.generated_at) {
      return fulfill(route, { error: 'resource conflict' }, 409);
    }
    backend.summary.topic = edit.topic;
    return fulfill(route, { status: 'saved' });
  });

  await page.goto('/chats?view=split&chat_id=1');
  await page.getByRole('button', { name: 'Изменить', exact: true }).click();
  const topic = page.getByRole('textbox', { name: 'Тема', exact: true });
  await topic.fill('Ручная тема');
  backend.summary.topic = 'Клиент выбрал товар';
  backend.summary.generated_at = '2026-11-25T14:10:00Z';
  chatFetchUnavailable = true;

  await page.getByRole('button', { name: 'Сохранить', exact: true }).click();
  await expect(page.getByText(/Саммари уже обновилось/)).toBeVisible();
  expect(edits).toEqual([expect.objectContaining({
    topic: 'Ручная тема',
    base_generated_at: '2026-11-25T14:05:00Z',
  })]);
  await expect(topic).toHaveValue('Ручная тема');
  const refetchError = page.getByRole('alert').filter({ hasText: 'Не удалось обновить данные чата' });
  await expect(refetchError).toBeVisible();
  chatFetchUnavailable = false;
  await refetchError.getByRole('button', { name: 'Повторить' }).click();
  await expect(refetchError).not.toBeVisible();
  await expect(topic).toHaveValue('Ручная тема');
  await page.getByRole('button', { name: 'Отмена', exact: true }).click();
  await page.getByRole('button', { name: 'Изменить', exact: true }).click();
  await expect(topic).toHaveValue('Клиент выбрал товар');
  await topic.fill('Ручная тема');
  await page.getByRole('button', { name: 'Сохранить', exact: true }).click();
  await expect(page.getByText('Резюме сохранено', { exact: true })).toBeVisible();
  expect(edits[1]).toMatchObject({
    topic: 'Ручная тема',
    base_generated_at: '2026-11-25T14:10:00Z',
  });
});

test('older history decreases offset and keeps existing messages', async ({ page }) => {
  await page.clock.install();
  const backend = await mockBackend(page);
  await page.goto('/chats?view=split&chat_id=1');
  await expect(page.getByText('Когда пришлёте счёт с НДС?', { exact: true })).toBeVisible();
  await page.getByRole('button', { name: 'Более ранние сообщения' }).click();
  await expect(page.getByText('Сообщение 21', { exact: true })).toBeVisible();
  await expect(page.getByText('Когда пришлёте счёт с НДС?', { exact: true })).toBeVisible();
  expect(backend.requestedMessageOffsets.slice(0, 2)).toEqual([70, 20]);
  const reading = page.getByText('Сообщение 21', { exact: true });
  await reading.scrollIntoViewIfNeeded();
  const top = await reading.evaluate((el) => el.getBoundingClientRect().top);
  backend.messages.push({ ...backend.messages[119], id: 121, telegram_message_id: 121, text: 'Новый ответ' });
  await page.clock.fastForward(31_000);
  await expect(page.getByText('Новый ответ', { exact: true })).toHaveCount(1);
  await expect(reading).toBeInViewport();
  expect(await reading.evaluate((el) => el.getBoundingClientRect().top)).toBeCloseTo(top, 0);
  expect(backend.requestedMessageOffsets).toEqual([70, 20, 120]);
});

test('alert resolution updates the active queue and persists in the server archive', async ({ page }) => {
  await mockBackend(page);
  await page.goto('/alerts');
  await expect(page.getByRole('heading', { name: 'Алексей Смирнов', exact: true })).toBeVisible();
  await page.getByRole('button', { name: 'Обработано' }).click();
  await expect(page.getByRole('heading', { name: 'Активных алертов нет' })).toBeVisible();
  await page.getByRole('button', { name: /Архив\s+1/ }).click();
  await page.reload();
  await expect(page.getByRole('heading', { name: 'Алексей Смирнов', exact: true })).toBeVisible();
  await expect(page.getByText('Обработан', { exact: true })).toBeVisible();
});

test('dashboard distinguishes two custom alerts for the same client', async ({ page }) => {
  await mockBackend(page);
  const rules = ['Возврат', 'Конкурент'];
  await page.route('**/api/alerts?*', (route) => fulfill(route, rules.map((name, index) => ({
    id: index + 1, company_id: 1, chat_id: 1, type: 'custom', rule_id: index + 1,
    rule_name: name, created_at: '2026-11-25T14:10:00Z', resolved_at: null,
  }))));
  await page.goto('/dashboard');
  for (const rule of rules) {
    const link = page.getByRole('link').filter({ hasText: rule });
    await expect(link).toContainText('Алексей Смирнов');
    await expect(link).toHaveAttribute('href', '/chats?view=split&chat_id=1');
  }
});

test('overdue filter trusts the server even if the browser clock is behind', async ({ page }) => {
  const { chats } = await mockBackend(page);
  chats[0].awaiting_reply_since = new Date(Date.now() + 300_000).toISOString();
  await page.route('**/api/companies/1*', (route) => fulfill(route, { error: 'unavailable' }, 404));
  await page.goto('/chats?unanswered=true');
  const list = page.getByRole('region', { name: 'Список чатов' });
  await expect(list.getByText('Алексей Смирнов', { exact: true })).toBeVisible();
  await expect(list.getByText('Марина Белова', { exact: true })).toHaveCount(0);
  await expect(list.getByText(/Клиент ждёт ответа/)).toHaveClass(/text-red-700/);
  await expect(list.getByText(/фильтр применится/)).toHaveCount(0);
});

test('personal chat details load the full directory only on explicit request', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  const { chats } = await mockBackend(page);
  Object.assign(chats[0], { tags: [{ id: 5, name: 'Личный чат', slug: 'личный-чат', source: 'manual', state: 'active', color: 'red' }] });
  const rows = Array.from({ length: 101 }, (_, i) => ({ ...(i === 0 || i === 100 ? chats[0] : chats[1]), id: i + 1 }));
  const offsets: number[] = [];
  await page.route('**/api/chats?*', (route) => {
    const offset = Number(new URL(route.request().url()).searchParams.get('offset'));
    offsets.push(offset);
    return fulfill(route, rows.slice(offset, offset + 100));
  });
  await page.goto('/chats?chat_id=1');
  const related = page.getByRole('button', { name: 'Другие чаты этого клиента' });
  await expect(related).toBeVisible();
  await expect(page.getByRole('button', { name: 'Показать ещё', exact: true })).toBeVisible();
  expect(offsets).toEqual([0]);
  await related.click();
  await expect(page.getByRole('link', { name: /Чат #101/ })).toBeVisible();
  expect(offsets).toContain(100);
});

test('list, kanban and dashboard include chats beyond the first hundred', async ({ page }) => {
  const { chats } = await mockBackend(page);
  const rows = Array.from({ length: 101 }, (_, i) => ({
    ...(i === 100 ? chats[1] : chats[0]), id: i + 1,
  }));
  const offsets: number[] = [];
  await page.route('**/api/chats?*', (route) => {
    const params = new URL(route.request().url()).searchParams;
    const offset = Number(params.get('offset') ?? 0);
    offsets.push(offset);
    return fulfill(route, rows.slice(offset, offset + Number(params.get('limit') ?? 50)));
  });
  await page.goto('/chats');
  const more = page.getByRole('button', { name: 'Показать ещё', exact: true });
  await expect(more).toBeVisible();
  expect(offsets).toEqual([0]);
  const download = page.waitForEvent('download');
  await page.getByRole('button', { name: 'CSV', exact: true }).click();
  const csv = await (await download).createReadStream();
  let contents = '';
  for await (const chunk of csv) contents += chunk.toString();
  expect(contents).toContain('Марина Белова');
  await more.click();
  await expect(page.getByText('101 чат', { exact: true })).toBeVisible();
  await expect(more).toHaveCount(0);
  await page.getByRole('button', { name: 'Канбан', exact: true }).click();
  await expect(page.getByRole('button', { name: 'Открыть чат с Марина Белова' })).toBeVisible();
  await page.goto('/dashboard');
  await expect(page.locator('a[href="/chats?status=negotiation"]')).toHaveText(/1$/);
  await expect(page.locator('a[href="/chats?status=action_required"]')).toHaveText(/100$/);
});

test('dashboard status counts exclude confirmed personal chats but keep suggestions', async ({ page }) => {
  const { chats } = await mockBackend(page);
  Object.assign(chats[0], { tags: [{ slug: 'личный-чат', source: 'manual', state: 'active' }] });
  Object.assign(chats[1], { tags: [{ slug: 'личный-чат', source: 'ai', state: 'suggested' }] });
  await page.goto('/dashboard');
  await expect(page.locator('a[href="/chats?status=negotiation"]')).toHaveText(/1$/);
  await expect(page.locator('a[href="/chats?status=action_required"]')).toHaveText(/0$/);
});

test('dashboard overdue KPI opens the matching chat filter', async ({ page }) => {
  await mockBackend(page);
  await page.goto('/dashboard?from=2026-11-01&to=2026-11-25');
  await expect(page.getByRole('heading', { name: 'Состояние отдела', exact: true, level: 2 })).toBeVisible();
  await page.getByRole('link', { name: /Чаты без ответа/ }).click();
  await expect(page).toHaveURL(/\/chats\?unanswered=true/);
  await expect(page.getByRole('heading', { name: 'Алексей Смирнов', exact: true })).toBeVisible();
});

for (const width of [390, 768, 1440]) {
  test(`owner navigation and alert cards fit at ${width}px`, async ({ page }) => {
    await page.setViewportSize({ width, height: 844 });
    await page.addInitScript(() => localStorage.setItem('telecorp.auth-token.v1', 'owner-token'));
    await mockBackend(page);
    await page.route('**/api/me', (route) => fulfill(route, {
      user: { id: 3, company_id: 1, role: 'owner', employee_id: 3, email: 'department.owner@example.invalid' },
      company: { id: 1, name: 'ООО «Север»', timezone: 'Europe/Moscow', no_reply_threshold: 7_200_000_000_000 },
    }));
    const name = 'Контакт'.repeat(10);
    await page.route('**/api/contacts?*', (route) => fulfill(route, [
      { id: 1, company_id: 1, telegram_user_id: 101, name, username: 'client' },
    ]));
    await page.goto('/chats');
    const title = page.getByRole('heading', { name: 'Рабочая зона чатов' });
    await expect(title).toBeVisible();
    await page.evaluate(() => document.fonts.ready);
    expect(await title.evaluate(e => e.scrollWidth <= e.clientWidth)).toBe(true);
    if (width < 1024) await page.getByRole('button', { name: 'Открыть меню' }).click();
    await page.getByRole('link', { name: /Алерты/ }).click();
    const card = page.getByRole('article').filter({ hasText: name });
    await expect(card).toBeVisible();
    await expect(page.getByRole('button', { name: 'Закрыть меню' })).toBeHidden();
    expect(await card.evaluate(e => e.scrollWidth <= e.clientWidth)).toBe(true);
    const icon = card.locator('span').filter({ has: page.locator('svg.lucide-triangle-alert') });
    expect(await icon.evaluate(e => e.clientWidth === e.clientHeight)).toBe(true);

    if (width < 1024) await page.getByRole('button', { name: 'Открыть меню' }).click();
    await page.getByRole('link', { name: 'Сотрудники' }).click();
    for (const text of ['Анна Ковалёва', 'Старший менеджер', 'Олег Соколов', 'Менеджер поддержки']) {
      const field = page.getByText(text, { exact: true });
      await expect(field).toBeVisible();
      expect(await field.evaluate(e => e.scrollWidth <= e.clientWidth)).toBe(true);
    }
  });
}

test('mobile keeps list, message stream and details drawer usable', async ({ page }, testInfo) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await mockBackend(page);
  await page.goto('/chats');
  await expect(page.getByPlaceholder('Поиск по клиенту')).toBeVisible();
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
  await page.screenshot({ path: testInfo.outputPath('chats-mobile-list.png'), fullPage: true });
  await page.getByRole('button', { name: /Алексей Смирнов/ }).first().click();
  await expect(page.getByText('Когда пришлёте счёт с НДС?', { exact: true })).toBeVisible();
  await page.getByRole('button', { name: 'Открыть детали чата' }).click();
  await expect(page.getByRole('dialog')).toBeVisible();
  await expect(page.getByRole('dialog').getByText('КП и счёт с НДС на 15 лицензий', { exact: true })).toBeVisible();
});


test('kanban fits desktop columns and scrolls within the board on mobile', async ({ page }) => {
  await page.setViewportSize({ width: 1500, height: 900 });
  await mockBackend(page);
  await page.goto('/chats?view=kanban');
  const board = page.getByRole('region', { name: 'Канбан чатов', exact: true });
  const lastColumn = board.getByRole('region', { name: 'Потерян', exact: true });
  await expect(lastColumn).toBeInViewport();
  await expect.poll(() => board.evaluate((element) => element.scrollWidth - element.clientWidth)).toBeLessThanOrEqual(1);

  await page.setViewportSize({ width: 390, height: 844 });
  await expect.poll(() => board.evaluate((element) => element.scrollWidth - element.clientWidth)).toBeGreaterThan(0);
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
  await lastColumn.scrollIntoViewIfNeeded();
  await expect(lastColumn).toBeInViewport();
});

test('dashboard date controls fit on mobile and retain the quick ranges', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await mockBackend(page);
  await page.goto('/dashboard');
  const period = page.getByRole('group', { name: 'Период дашборда' });
  const preset = period.getByRole('button', { name: '7 дней', exact: true });
  await preset.click();
  const from = period.getByLabel('С', { exact: true });
  const to = period.getByLabel('По', { exact: true });
  const [presetBox, fromBox, toBox] = await Promise.all([preset.boundingBox(), from.boundingBox(), to.boundingBox()]);
  expect(fromBox!.y).toBeGreaterThanOrEqual(presetBox!.y + presetBox!.height);
  expect(fromBox!.y).toBe(toBox!.y);
  expect(await period.evaluate((element) => element.scrollWidth <= element.clientWidth)).toBe(true);
  const diff = Date.parse(await to.inputValue()) - Date.parse(await from.inputValue());
  expect(diff).toBe(6 * 86_400_000);
});

test('chat list remains navigable on tablet and long summaries fit on desktop', async ({ page }) => {
  await page.setViewportSize({ width: 820, height: 900 });
  await mockBackend(page, { longSummary: true });
  await page.goto('/chats');
  const chat = page.getByRole('button', { name: /Алексей Смирнов/ }).first();
  await expect(chat).toBeVisible();
  await chat.click();
  await expect(page.getByRole('region', { name: 'Переписка с Алексей Смирнов' })).toBeVisible();
  await page.getByRole('button', { name: 'Вернуться к списку' }).click();
  await expect(chat).toBeVisible();
  await chat.click();

  await page.setViewportSize({ width: 1500, height: 900 });
  const details = page.getByRole('complementary', { name: 'Детали выбранного чата' });
  const topic = details.getByText(/^ДлинныйИдентификатор/);
  await expect(topic).toBeVisible();
  expect(await topic.evaluate((element) => element.scrollWidth <= element.clientWidth)).toBe(true);
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
});

test('kanban drag and drop moves a card to the exact target status', async ({ page }) => {
  await page.setViewportSize({ width: 1600, height: 900 });
  const backend = await mockBackend(page);
  await page.goto('/chats?view=kanban');
  const handle = page.getByRole('button', { name: 'Перетащить чат с Алексей Смирнов' });
  const targetColumn = page.getByRole('region', { name: 'Ждём клиента', exact: true });
  await expect(handle).toBeVisible();
  const source = await handle.boundingBox();
  const target = await targetColumn.getByText('Перетащите карточку сюда').boundingBox();
  expect(source).not.toBeNull();
  expect(target).not.toBeNull();
  await page.mouse.move(source!.x + source!.width / 2, source!.y + source!.height / 2);
  await page.mouse.down();
  await page.mouse.move(target!.x + target!.width / 2, target!.y + target!.height / 2, { steps: 20 });
  await page.mouse.up();
  await expect(page.getByText('Статус чата обновлён', { exact: true })).toBeVisible();
  expect(backend.chats[0].status).toBe('waiting_reply');
  await expect(targetColumn.getByText('Алексей Смирнов', { exact: true })).toBeVisible();
});

test('account creation opens QR enrollment and polls until the server reports active', async ({ page }) => {
  await mockBackend(page);
  await page.goto('/accounts');
  await page.getByRole('button', { name: 'Добавить аккаунт' }).click();
  await page.getByLabel('Номер телефона').fill('+79990001122');
  await page.getByLabel(/Username/).fill('@sales_new');
  await page.getByLabel('Ответственный').selectOption('2');
  await page.getByRole('button', { name: 'Создать и подключить' }).click();
  const connect = page.getByRole('dialog', { name: 'Подключение Telegram-аккаунта' });
  await connect.getByRole('button', { name: /QR/ }).click();
  await expect(connect.getByText('Отсканируйте QR-код в Telegram', { exact: true })).toBeVisible();
  await expect(connect.getByRole('heading', { name: 'Аккаунт успешно подключён' })).toBeVisible({ timeout: 10_000 });
});

test('QR expiry counts down every second between status polls', async ({ page }) => {
  const now = new Date('2026-12-13T12:00:00Z');
  await page.clock.install({ time: now });
  await mockBackend(page, { connectingAccount: true });
  await page.route('**/api/accounts/1/connect/status?*', (route) =>
    fulfill(route, {
      state: 'waiting_qr',
      qr_url: 'tg://login?token=countdown-test',
      expires_at: new Date(now.getTime() + 40_000).toISOString(),
    }),
  );
  await page.goto('/accounts');
  await page.getByRole('button', { name: 'Подключить', exact: true }).click();
  const connect = page.getByRole('dialog', { name: 'Подключение Telegram-аккаунта' });
  const countdown = connect.getByText(/^\d+ сек$/);
  const seconds = async () => Number.parseInt(await countdown.innerText(), 10);
  await expect(countdown).toBeVisible();
  const initialSeconds = await seconds();
  expect(initialSeconds).toBeGreaterThan(0);
  await page.clock.runFor(1000);
  await expect.poll(seconds).toBeLessThan(initialSeconds);
  await page.clock.fastForward(40_000);
  await expect(countdown).toHaveText('0 сек');
});

test('Telegram 2FA password can be shown and hidden without submitting', async ({ page }) => {
  await mockBackend(page, { connectingAccount: true });
  await page.route('**/api/accounts/1/connect/status?*', (route) =>
    fulfill(route, { state: '2fa_required' }),
  );
  const submissions: unknown[] = [];
  await page.route('**/api/accounts/1/confirm?*', (route) => {
    submissions.push(route.request().postDataJSON());
    return fulfill(route, { error: 'invalid password' }, 400);
  });
  await page.goto('/accounts');
  await page.getByRole('button', { name: 'Подключить', exact: true }).click();
  const connect = page.getByRole('dialog', { name: 'Подключение Telegram-аккаунта' });
  const password = connect.getByLabel('Облачный пароль (2FA)');
  await password.fill('dummy-2fa-password');
  await expect(password).toHaveAttribute('type', 'password');
  await connect.getByRole('button', { name: 'Показать пароль' }).click();
  await expect(password).toHaveAttribute('type', 'text');
  await connect.getByRole('button', { name: 'Скрыть пароль' }).click();
  await expect(password).toHaveAttribute('type', 'password');
  expect(submissions).toHaveLength(0);
  await connect.getByRole('button', { name: 'Показать пароль' }).click();
  await connect.getByRole('button', { name: 'Подтвердить 2FA' }).click();
  await expect.poll(() => submissions).toEqual([{ password: 'dummy-2fa-password' }]);
  await expect(password).toHaveAttribute('type', 'password');
});

test('account metrics distinguish separate assignments, missing replies and instant replies', async ({ page }) => {
  await page.clock.setFixedTime(new Date('2026-11-25T12:00:00Z'));
  const backend = await mockBackend(page);
  const common = { account_id: 1, active_chats: 1, new_contacts: 0, messages_out: 1, response_count: 1, avg_response_seconds: 0 };
  const assignments = [
    { ...common, employee_id: 1, employee_name: 'Анна Ковалёва', from_time: '2026-11-24T09:15:00Z', to_time: null, messages_in: 17 },
    { ...common, employee_id: 2, employee_name: 'Олег Соколов', from_time: '2026-11-24T08:00:00Z', to_time: '2026-11-24T09:15:00Z', messages_in: 23, response_count: 0 },
    { ...common, employee_id: 1, employee_name: 'Анна Ковалёва', from_time: '2026-11-20T08:00:00Z', to_time: '2026-11-24T08:00:00Z', messages_in: 38, avg_response_seconds: 71 },
  ];
  await page.route('**/api/accounts/1?*', (route) => fulfill(route, {
    ...backend.accounts[0], metrics: { ...common, messages_in: 78, avg_response_time: 35_500_000_000 },
  }));
  await page.route('**/api/analytics/metrics/query?*', (route) => {
    const body = route.request().postDataJSON();
    expect(route.request().method()).toBe('POST');
    expect(new URL(route.request().url()).searchParams.get('company_id')).toBe('1');
    expect(body).toMatchObject({ group_by: 'employee', metric: 'total_messages', filters: { account_ids: [1] } });
    return fulfill(route, { assignments: body.to === '2026-11-19' ? [] : assignments });
  });
  await page.goto('/accounts');
  await page.locator('li').filter({ hasText: '@sales_anna' }).getByRole('button', { name: 'Метрики', exact: true }).click();
  const dialog = page.getByRole('dialog', { name: 'Метрики аккаунта' });
  await expect(dialog.getByText('78', { exact: true })).toBeVisible();
  await dialog.getByRole('button', { name: 'По сотрудникам' }).click();
  await expect(dialog.getByText('17', { exact: true })).toBeVisible();
  await expect(dialog.getByText('0 сек', { exact: true })).toBeVisible();
  const previous = dialog.getByRole('button', { name: 'Предыдущий сотрудник' });
  await previous.click();
  await expect(dialog.locator('[aria-live="polite"]')).toContainText(/Олег Соколов.*11:00:00.*12:15:00/);
  await expect(dialog.getByText('23', { exact: true })).toBeVisible();
  await expect(dialog.getByText('Средний ответ', { exact: true }).locator('..')).toContainText('—');
  await previous.click();
  await expect(dialog.getByText('38', { exact: true })).toBeVisible();
  await expect(dialog.getByText('1 мин 11 сек', { exact: true })).toBeVisible();
  await expect(previous).toHaveCount(0);
  await dialog.getByLabel('Конец периода метрик').fill('2026-11-19');
  await expect(dialog.getByText('В выбранном периоде нет назначений')).toBeVisible();
  await dialog.getByRole('button', { name: '30 дней' }).click();
  await expect(dialog.getByText('17', { exact: true })).toBeVisible();
  await dialog.getByRole('button', { name: 'Весь аккаунт' }).click();
  await expect(dialog.getByText('78', { exact: true })).toBeVisible();
});

test('account metrics refresh immediately after transfer and fit long names on mobile', async ({ page }) => {
  await page.clock.setFixedTime(new Date('2026-11-25T12:00:00Z'));
  const backend = await mockBackend(page);
  const account = backend.accounts[0];
  const common = { account_id: 1, messages_in: 3, messages_out: 1, active_chats: 1, new_contacts: 0, response_count: 1, avg_response_seconds: 11 };
  const original = { ...common, employee_id: 1, employee_name: account.employee_name, from_time: '2026-11-20T08:00:00Z', to_time: null };
  const transfer = '2026-11-25T11:59:59Z';
  const longName = 'Сотрудник'.repeat(15);
  await page.route('**/api/accounts/1?*', (route) => fulfill(route, { ...account, metrics: { ...common, avg_response_time: 11_000_000_000 } }));
  await page.route('**/api/analytics/metrics/query?*', (route) => fulfill(route, {
    assignments: account.employee_id === 1 ? [original] : [
      { ...common, employee_id: 2, employee_name: longName, from_time: transfer, to_time: null },
      { ...original, to_time: transfer },
    ],
  }));
  await page.goto('/accounts');
  const row = page.locator('li').filter({ hasText: '@sales_anna' });
  const dialog = page.getByRole('dialog', { name: 'Метрики аккаунта' });
  const openHistory = async () => {
    await row.getByRole('button', { name: 'Метрики', exact: true }).click();
    await dialog.getByRole('button', { name: 'По сотрудникам' }).click();
  };
  await openHistory();
  await expect(dialog.locator('[aria-live="polite"]')).toContainText('Анна Ковалёва');
  await dialog.getByRole('button', { name: 'Закрыть' }).click();
  await row.getByRole('button', { name: 'Передать', exact: true }).click();
  await page.getByLabel('Новый ответственный').selectOption('2');
  await page.getByRole('button', { name: 'Подтвердить передачу' }).click();
  await expect(row).toContainText('Олег Соколов');
  await page.setViewportSize({ width: 360, height: 760 });
  await openHistory();
  await expect(dialog.locator('[aria-live="polite"]')).toContainText(longName);
  await expect(dialog.getByRole('button', { name: 'Предыдущий сотрудник' })).toBeVisible();
  expect(await dialog.evaluate((element) =>
    Array.from(element.querySelectorAll('div, p')).every((child) => child.scrollWidth <= child.clientWidth + 1)
  )).toBe(true);
});

test('manager account metrics never request assignment history', async ({ page }) => {
  await page.addInitScript(() => localStorage.setItem('telecorp.auth-token.v1', 'manager-token'));
  const backend = await mockBackend(page);
  await page.route('**/api/me', (route) => fulfill(route, {
    user: { id: 2, company_id: 1, role: 'manager', employee_id: 2, email: 'manager@example.invalid' },
    company: { id: 1, name: 'ООО «Север»', timezone: 'Europe/Moscow', no_reply_threshold: 7_200_000_000_000 },
  }));
  let historyRequests = 0;
  await page.route('**/api/analytics/metrics/query?*', (route) => {
    historyRequests += 1;
    return fulfill(route, {}, 403);
  });
  await page.route('**/api/accounts/2?*', (route) => fulfill(route, {
    ...backend.accounts[1],
    metrics: { messages_in: 63, messages_out: 50, active_chats: 1, new_contacts: 0, avg_response_time: 0 },
  }));
  await page.goto('/accounts');
  await page.getByRole('button', { name: 'Метрики', exact: true }).click();
  const dialog = page.getByRole('dialog', { name: 'Метрики аккаунта' });
  await expect(dialog.getByText('63', { exact: true })).toBeVisible();
  await expect(dialog.getByRole('button', { name: 'По сотрудникам' })).toHaveCount(0);
  expect(historyRequests).toBe(0);
});

test('employee deactivation transfers linked accounts in one request', async ({ page }) => {
  const backend = await mockBackend(page);
  await page.goto('/employees');
  const row = page.locator('li').filter({ hasText: 'Анна Ковалёва' });
  await expect(row).toBeVisible();
  const initialAccountRequests = backend.accountRequests.length;
  const initialEmployeeRequests = backend.employeeRequests.length;
  await row.getByRole('button', { name: 'Деактивировать' }).click();
  await expect(page.getByRole('dialog')).toBeVisible();
  expect(backend.accountRequests.length).toBeGreaterThan(initialAccountRequests);
  expect(backend.employeeRequests.length).toBeGreaterThan(initialEmployeeRequests);
  const submit = page.getByRole('button', { name: 'Передать и деактивировать' });
  await expect(submit).toBeDisabled();
  await page.getByLabel('Ответственный за @sales_anna', { exact: true }).selectOption('2');
  await submit.click();
  await expect(page.getByText('Сотрудник деактивирован. История сохранена', { exact: true })).toBeVisible();
  await expect(page.getByRole('dialog')).not.toBeVisible();
  await expect(page.locator('li').filter({ hasText: 'Анна Ковалёва' })).toHaveCount(0);
  expect(backend.deactivationRequests).toEqual([{ transfers: [{ account_id: 1, employee_id: 2 }] }]);
  expect(backend.accountAssignments).toEqual([]);
  expect(backend.accounts[0]).toMatchObject({ employee_id: 2, status: 'active' });

  await page.getByRole('link', { name: 'Дашборд', exact: true }).click();
  const rating = page.getByRole('row').filter({ hasText: '@sales_anna' });
  await expect(rating).toContainText('Сейчас отвечает Олег Соколов');
  await expect(rating).toContainText(/1\s?570/);
  await expect(page.getByText(/включая работу предыдущих сотрудников/)).toBeVisible();
});

test('inactive transfer recipient leaves the employee active and shows recovery instructions', async ({ page }) => {
  await mockBackend(page);
  await page.route('**/api/employees/1/deactivate?*', (route) =>
    fulfill(route, { error: 'validation error: destination employee is inactive' }, 400));
  await page.goto('/employees');
  const employee = page.locator('li').filter({ hasText: 'Анна Ковалёва' });
  await expect(employee.getByText('1 аккаунт', { exact: true })).toBeVisible();
  await employee.getByRole('button', { name: 'Деактивировать' }).click();
  const dialog = page.getByRole('dialog');
  await dialog.getByLabel('Ответственный за @sales_anna').selectOption('2');
  await dialog.getByRole('button', { name: 'Передать и деактивировать' }).click();
  await expect(dialog.getByRole('alert')).toContainText('выберите активного сотрудника');
  await expect(employee.getByText('Активен', { exact: true })).toBeVisible();
});

test('owner can choose temporary assignment and a conflict leaves the dialog open', async ({ page }) => {
  await page.addInitScript(() => localStorage.setItem('telecorp.auth-token.v1', 'owner-token'));
  const backend = await mockBackend(page, { handoverConflict: true });
  await page.route('**/api/me', (route) => fulfill(route, {
    user: { id: 3, company_id: 1, role: 'owner', employee_id: 3, email: 'owner@example.invalid' },
    company: { id: 1, name: 'ООО «Север»', timezone: 'Europe/Moscow', no_reply_threshold: 7_200_000_000_000 },
  }));
  await page.goto('/employees');
  const row = page.locator('li').filter({ hasText: 'Анна Ковалёва' });
  const ownerRow = page.locator('li').filter({ hasText: 'Наталья Волкова' });
  await expect(ownerRow).toBeVisible();
  await expect(ownerRow.getByRole('button', { name: 'Деактивировать' })).toHaveCount(0);
  await row.getByRole('button', { name: 'Деактивировать' }).click();
  const dialog = page.getByRole('dialog');
  await dialog.getByLabel('Ответственный за @sales_anna', { exact: true })
    .selectOption({ label: 'Временно на себя — Наталья Волкова' });
  await dialog.getByRole('button', { name: 'Передать и деактивировать' }).click();
  await expect(dialog.getByText('Откройте форму заново, чтобы обновить список аккаунтов и ответственных.', { exact: true })).toBeVisible();
  await expect(row.getByText('Активен', { exact: true })).toBeVisible();
  expect(backend.deactivationRequests).toEqual([{ transfers: [{ account_id: 1, employee_id: 3 }] }]);
  expect(backend.accountAssignments).toEqual([]);
  expect(backend.accounts[0]).toMatchObject({ employee_id: 1, status: 'active' });
});

test('manager deep link to dashboard returns to own chats', async ({ page }) => {
  await page.addInitScript(() => localStorage.setItem('telecorp.auth-token.v1', 'manager-token'));
  await mockBackend(page, { secondAlert: true });
  await page.route('**/api/me', (route) =>
    fulfill(route, {
      user: { id: 2, company_id: 1, role: 'manager', employee_id: 2, email: 'manager@example.invalid' },
      company: { id: 1, name: 'ООО «Север»', timezone: 'Europe/Moscow', no_reply_threshold: 7_200_000_000_000 },
    }),
  );
  await page.goto('/dashboard');
  await expect(page).toHaveURL(/\/chats(?:\?|$)/);
  await expect(page.getByRole('banner').getByText('Менеджер', { exact: true })).toBeVisible();
  await expect(page.getByRole('link', { name: 'Дашборд' })).toHaveCount(0);
  await expect(page.getByRole('heading', { name: 'Марина Белова', exact: true })).toBeVisible();
  await expect(page.getByRole('button', { name: /Алексей Смирнов/ })).toHaveCount(0);
  await expect(page.getByLabel('Фильтр по аккаунту').locator('option')).toHaveText(['Все аккаунты', '@support_oleg']);
  const alertNavigation = page.getByRole('link', { name: /Алерты/ });
  await expect(alertNavigation).toContainText('1');
  await alertNavigation.click();
  await expect(page.getByRole('button', { name: /Активные\s+1/ })).toBeVisible();
  await expect(page.getByRole('heading', { name: 'Марина Белова', exact: true })).toBeVisible();
  await expect(page.getByRole('heading', { name: 'Алексей Смирнов', exact: true })).toHaveCount(0);
});

test('session check preserves the token on 503 and network failure, then restores manager access', async ({ page }) => {
  const tokenKey = 'telecorp.auth-token.v1';
  await page.addInitScript(({ key }) => localStorage.setItem(key, 'manager-token'), { key: tokenKey });
  const backend = await mockBackend(page);
  let checks = 0;
  await page.route('**/api/me', async (route) => {
    checks += 1;
    expect(route.request().headers().authorization).toBe('Bearer manager-token');
    if (checks === 1) return fulfill(route, { error: 'Сервер временно недоступен' }, 503);
    if (checks === 2) return route.abort('failed');
    return fulfill(route, {
      user: { id: 2, company_id: 1, role: 'manager', employee_id: 2, email: 'manager@example.invalid' },
      company: { id: 1, name: 'ООО «Север»', timezone: 'Europe/Moscow', no_reply_threshold: 7_200_000_000_000 },
    });
  });

  await page.goto('/dashboard');
  await expect(page.getByRole('alert')).toContainText('Сервер временно недоступен');
  expect(await page.evaluate((key) => localStorage.getItem(key), tokenKey)).toBe('manager-token');
  expect(backend.accountRequests).toHaveLength(0);
  await expect(page.getByRole('navigation')).toHaveCount(0);

  await page.getByRole('button', { name: 'Повторить' }).click();
  await expect(page.getByRole('alert')).toContainText('Не удалось связаться с сервером');
  expect(await page.evaluate((key) => localStorage.getItem(key), tokenKey)).toBe('manager-token');
  expect(backend.accountRequests).toHaveLength(0);

  await page.getByRole('button', { name: 'Повторить' }).click();
  await expect(page).toHaveURL(/\/chats$/);
  await expect(page.getByText('manager@example.invalid', { exact: true })).toBeVisible();
  await expect(page.getByRole('heading', { name: 'Марина Белова', exact: true })).toBeVisible();
  await expect(page.getByRole('button', { name: /Алексей Смирнов/ })).toHaveCount(0);
});

test('session check with 401 removes the token and requires sign-in', async ({ page }) => {
  const tokenKey = 'telecorp.auth-token.v1';
  await page.addInitScript(({ key }) => localStorage.setItem(key, 'expired-token'), { key: tokenKey });
  const backend = await mockBackend(page);
  await page.route('**/api/me', (route) => fulfill(route, { error: 'Требуется авторизация' }, 401));

  await page.goto('/chats');
  await expect(page.getByText('Сервер требует авторизацию по JWT')).toBeVisible();
  await expect(page.getByText(/Dev Session/)).toHaveCount(0);
  expect(await page.evaluate((key) => localStorage.getItem(key), tokenKey)).toBeNull();
  expect(backend.accountRequests).toHaveLength(0);
});

test('registration verifies a corrected email before issuing a session', async ({ page }) => {
  await mockBackend(page);
  const challenge = {
    verification_token: 'browser-verification',
    masked_email: 'o***@example.invalid',
    expires_at: new Date(Date.now() + 600_000).toISOString(),
    resend_at: new Date(Date.now() - 1_000).toISOString(),
  };
  await page.route('**/api/auth/register', (route) => {
    expect(route.request().postDataJSON()).toEqual({
      company_name: 'Тестовая компания',
      owner_name: 'Тестовый владелец',
      email: 'owner@example.invalid',
      password: 'registration-test-password',
      timezone: 'Asia/Kabul',
    });
    return fulfill(route, challenge, 202);
  });
  await page.route('**/api/auth/register/resend', (route) => {
    expect(route.request().postDataJSON()).toEqual({
      verification_token: challenge.verification_token, email: 'corrected@example.invalid',
    });
    return fulfill(route, { ...challenge, masked_email: 'c***@example.invalid' }, 202);
  });
  await page.route('**/api/auth/register/confirm', (route) => {
    expect(route.request().postDataJSON()).toEqual({
      verification_token: challenge.verification_token, code: '012345',
    });
    return fulfill(route, {
      token: 'owner-token',
      user: { id: 1, company_id: 1, role: 'owner', employee_id: 1, email: 'corrected@example.invalid' },
      company: { id: 1, name: 'Тестовая компания', timezone: 'Asia/Kabul', no_reply_threshold: 7_200_000_000_000 },
    }, 201);
  });

  await page.goto('/chats');
  await expect(page.getByRole('banner').getByText('Dev Session', { exact: true })).toHaveCount(0);
  await page.getByRole('button', { name: 'Войти', exact: true }).click();
  const auth = page.getByRole('dialog', { name: 'Авторизация' });
  await auth.getByRole('tab', { name: 'Регистрация компании' }).click();
  await expect(auth.getByLabel(/Порог/)).toHaveCount(0);
  await auth.getByLabel('Название компании').fill('Тестовая компания');
  await auth.getByLabel('Имя владельца').fill('Тестовый владелец');
  await auth.getByLabel('Email владельца').fill('owner@example.invalid');
  await auth.getByLabel(/Пароль/).fill('registration-test-password');
  const timezone = auth.getByRole('combobox', { name: 'Часовой пояс' });
  await expect(timezone).toHaveValue('Europe/Moscow');
  await expect(timezone.getByRole('option', { name: 'Europe/Moscow (UTC+03:00)' })).toHaveCount(1);
  await timezone.selectOption({ label: 'UTC (UTC+00:00)' });
  await expect(timezone).toHaveValue('UTC');
  await timezone.selectOption({ label: 'Asia/Kabul (UTC+04:30)' });
  await auth.getByRole('button', { name: 'Получить код' }).click();
  await expect(auth.getByText(/o\*\*\*@example\.invalid/)).toBeVisible();
  expect(await page.evaluate(() => localStorage.getItem('telecorp.auth-token.v1'))).toBeNull();
  await auth.getByRole('button', { name: 'Исправить email' }).click();
  await auth.getByLabel('Новый email').fill('corrected@example.invalid');
  await auth.getByRole('button', { name: 'Отправить на новый email' }).click();
  await expect(auth.getByText(/c\*\*\*@example\.invalid/)).toBeVisible();
  await page.reload();
  await page.getByRole('button', { name: 'Войти', exact: true }).click();
  await expect(auth.getByText(/c\*\*\*@example\.invalid/)).toBeVisible();
  await auth.getByLabel('Код из письма').fill('012345');
  await auth.getByRole('button', { name: 'Подтвердить email' }).click();
  const wizard = page.getByRole('dialog', { name: 'Настройка компании' });
  await expect(wizard).toBeVisible();
  expect(await page.evaluate(() => sessionStorage.getItem('telecorp.pending-registration.v1'))).toBeNull();
  await wizard.getByRole('button', { name: 'Закрыть и продолжить позже' }).click();
  await expect(page.getByRole('banner').getByText('corrected@example.invalid', { exact: true })).toBeVisible();
});

test('invite link is cleared and a manager chooses their own password', async ({ page }) => {
  await mockBackend(page);
  await page.route('**/api/auth/invite/accept', (route) => {
    expect(route.request().headers().authorization).toBeUndefined();
    expect(route.request().postDataJSON()).toEqual({ token: 'one-time-invite', password: 'manager-test-password' });
    return fulfill(route, {
      token: 'manager-token',
      user: { id: 5, company_id: 1, role: 'manager', employee_id: 2, email: 'manager@example.invalid' },
    });
  });
  await page.goto('/accounts#invite=one-time-invite');
  await expect(page).toHaveURL(/\/accounts$/);
  await expect(page.getByRole('heading', { name: 'Приглашение в TeleCorp Analytics' })).toBeVisible();
  expect(await page.evaluate(() => localStorage.getItem('telecorp.auth-token.v1'))).toBeNull();
  await page.getByLabel(/Новый пароль/).fill('manager-test-password');
  await page.getByRole('button', { name: 'Принять приглашение' }).click();
  await expect(page.getByRole('banner').getByText('manager@example.invalid', { exact: true })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Настроить компанию' })).toHaveCount(0);
});

test('debounced search keeps keyboard focus and updates the URL', async ({ page }) => {
  await mockBackend(page);
  await page.goto('/chats');
  const search = page.getByPlaceholder('Поиск по клиенту');
  await search.focus();
  await search.fill('ива');
  await page.waitForTimeout(350);
  await expect(search).toBeFocused();
  await search.type('н');
  await page.waitForTimeout(350);
  await expect(search).toBeFocused();
  await expect(search).toHaveValue('иван');
  await expect(page).toHaveURL(/q=%D0%B8%D0%B2%D0%B0%D0%BD/);
});

test('unknown enum values render neutral labels without crashing the workspace', async ({ page }) => {
  await mockBackend(page, { unknownChatStatus: true });
  await page.goto('/chats');
  await expect(page.getByText('Неизвестный статус', { exact: true }).first()).toBeVisible();
  await expect(page.getByRole('heading', { name: 'Алексей Смирнов', exact: true })).toBeVisible();
  await expect(page.getByText('Когда пришлёте счёт с НДС?', { exact: true })).toBeVisible();
});
