import { expect, test, type Page } from '@playwright/test';

const owner = {
  id: 11,
  company_id: 7,
  email: 'owner@example.test',
  role: 'owner',
  employee_id: 19,
  created_at: '2026-12-14T00:00:00Z',
};

const company = {
  id: 7,
  name: 'Тестовая компания',
  timezone: 'Europe/Moscow',
  no_reply_threshold: 7_200_000_000_000,
  created_at: '2026-12-14T00:00:00Z',
};

async function mockSetup(page: Page, role = 'owner', autoOpen = false) {
  let created: Record<string, unknown> | undefined;
  let status = 'idle';
  let retries = 0;
  let manualSyncs = 0;

  await page.addInitScript(({ autoOpen }) => {
    localStorage.setItem('telecorp.auth-token.v1', 'owner-browser-test');
    if (autoOpen) localStorage.setItem('telecorp:onboarding:new:7:11', '1');
  }, { autoOpen });

  await page.route('**/api/**', async (route) => {
    const request = route.request();
    const path = new URL(request.url()).pathname;
    switch (path) {
      case '/api/me':
        return route.fulfill({ json: { user: { ...owner, role }, company } });
      case '/api/companies/7':
        return route.fulfill({ json: company });
      case '/api/employees':
        return route.fulfill({ json: [{ id: 19, company_id: 7, name: 'Владелец', position: '', is_active: true }] });
      case '/api/accounts':
        if (request.method() === 'POST') {
          const body = request.postDataJSON();
          expect(body.employee_id).toBe(19);
          created = {
            id: 23, company_id: 7, employee_id: 19, phone: body.phone, username: '',
            employee_name: 'Владелец', status: 'connecting', last_activity_at: null,
          };
          return route.fulfill({ status: 201, json: created });
        }
        return route.fulfill({ json: created ? [created] : [] });
      case '/api/accounts/23/connect/status':
        return route.fulfill({ json: { state: status } });
      case '/api/accounts/23/connect':
        expect(request.postDataJSON()).toEqual({ mode: 'phone' });
        status = 'code_required';
        return route.fulfill({ json: { state: status } });
      case '/api/accounts/23/confirm':
        expect(request.postDataJSON()).toEqual({ code: '12345' });
        status = 'active';
        if (created) created.status = status;
        return route.fulfill({ json: { state: status } });
      case '/api/accounts/23/first-import':
        if (status !== 'active') return route.fulfill({ status: 404, json: { error: 'account import not found' } });
        return retries
          ? route.fulfill({ json: { status: 'succeeded', new_chats: 3, new_messages: 16 } })
          : route.fulfill({ json: { status: 'failed', new_chats: 0, new_messages: 0 } });
      case '/api/accounts/23/first-import/retry':
        expect(request.method()).toBe('POST');
        retries++;
        return route.fulfill({ status: 202, json: { status: 'queued' } });
      case '/api/accounts/23/sync':
        manualSyncs++;
        return route.fulfill({ status: 500, json: { error: 'unexpected manual sync' } });
      case '/api/alert-rules':
        return route.fulfill({ status: 404, json: { error: 'route not found' } });
      default:
        return route.fulfill({ json: [] });
    }
  });
  return { retries: () => retries, manualSyncs: () => manualSyncs };
}

test('owner resumes setup, assigns their own account and retries first import', async ({ page }) => {
  const attempts = await mockSetup(page);
  await page.goto('/accounts');
  await page.getByRole('button', { name: 'Настроить компанию' }).click();
  const wizard = page.getByRole('dialog', { name: 'Настройка компании' });
  await wizard.getByRole('button', { name: 'Продолжить', exact: true }).click();
  await wizard.getByRole('button', { name: 'Продолжить без сотрудников' }).click();
  await wizard.getByRole('button', { name: 'Закрыть и продолжить позже' }).click();
  await page.reload();
  await page.getByRole('button', { name: 'Продолжить настройку' }).click();
  await expect(wizard.getByLabel('Ответственный')).toHaveValue('19');
  await wizard.getByLabel('Номер телефона').fill('+15550100230');
  await wizard.getByRole('button', { name: 'Создать и подключить' }).click();

  const connection = page.getByRole('dialog', { name: 'Подключение Telegram-аккаунта' });
  await connection.getByRole('button', { name: 'По телефону (код)' }).click();
  await connection.getByLabel('Код из Telegram').fill('12345');
  await connection.getByRole('button', { name: 'Подтвердить код' }).click();
  await connection.getByRole('button', { name: 'Готово' }).click();
  await wizard.getByRole('button', { name: 'Закрыть и продолжить позже' }).click();
  await page.goto('/dashboard');
  await expect(page.getByRole('link', { name: 'Статус первого импорта' })).toHaveAttribute('href', '/accounts?first_import=23');
  await page.getByRole('button', { name: 'Продолжить настройку' }).click();
  await wizard.getByRole('button', { name: 'Перейти к импорту' }).click();

  await expect(wizard.getByText('Первый импорт не завершился')).toBeVisible();
  await wizard.getByRole('button', { name: 'Повторить импорт' }).click();
  await expect(wizard.getByText('Новых чатов: 3. Новых сообщений: 16.')).toBeVisible();
  expect(attempts.retries()).toBe(1);
  expect(attempts.manualSyncs()).toBe(0);

  await wizard.getByRole('button', { name: 'Закрыть и продолжить позже' }).click();
  await page.goto('/dashboard');
  await page.getByRole('link', { name: 'Результат первого импорта' }).click();
  await expect(page).toHaveURL('/accounts?first_import=23');
  await expect(page.getByText('Новых чатов: 3. Новых сообщений: 16.')).toBeVisible();
  await page.reload();
  await expect(page.getByText('Новых чатов: 3. Новых сообщений: 16.')).toBeVisible();
  await page.getByRole('button', { name: 'Продолжить настройку' }).click();
  await wizard.getByRole('button', { name: 'Продолжить', exact: true }).click();
  await expect(wizard.getByText('Настройка правил пока недоступна на сервере.')).toBeVisible();
  await wizard.getByRole('button', { name: 'Продолжить', exact: true }).click();
  await wizard.getByRole('button', { name: 'Оставить текущие значения' }).click();
  await expect(wizard.getByText('Новых чатов: 3. Новых сообщений: 16.')).toBeVisible();
  await wizard.getByRole('button', { name: 'Открыть дашборд' }).click();
  await expect(page).toHaveURL('/dashboard');
  await expect(page.getByRole('button', { name: 'Итог настройки' })).toBeVisible();
});

test('invitation address and delivery status belong to the selected employee', async ({ page }) => {
  await mockSetup(page, 'owner', true);
  const employees = ['Владелец', 'Анна', 'Борис'].map((name, index) => ({
    id: 19 + index, company_id: 7, name, position: '', is_active: true,
  }));
  await page.route('**/api/employees?company_id=7', (route) => {
    if (route.request().method() === 'GET') return route.fulfill({ json: employees });
    const employee = { ...route.request().postDataJSON(), id: 22, is_active: true };
    employees.push(employee);
    return route.fulfill({ status: 201, json: employee });
  });
  let release!: () => void;
  const pending = new Promise<void>((resolve) => { release = resolve; });
  await page.route('**/api/users/invite', async (route) => {
    expect(route.request().postDataJSON()).toEqual({ employee_id: 20, email: 'anna@example.test' });
    await pending;
    await route.fulfill({ status: 202, json: { sent: true } });
  });

  await page.goto('/accounts');
  const wizard = page.getByRole('dialog', { name: 'Настройка компании' });
  await wizard.getByRole('button', { name: 'Продолжить', exact: true }).click();
  const employee = wizard.getByLabel('Сотрудник для приглашения');
  const email = wizard.getByLabel('Email сотрудника');
  const send = wizard.getByRole('button', { name: 'Отправить приглашение' });
  const add = wizard.getByRole('button', { name: 'Добавить сотрудника' });
  const sent = wizard.getByText('Приглашение отправлено');
  await employee.selectOption('21');
  await email.fill('boris@example.test');
  await employee.selectOption('20');
  await expect(email).toHaveValue('');
  await expect(send).toBeDisabled();
  await wizard.getByLabel('Имя сотрудника').fill('Вера');
  await email.fill('anna@example.test');
  await send.click();
  await expect(employee).toBeDisabled();
  await expect(add).toBeDisabled();
  await expect(email).toBeDisabled();
  release();
  await expect(sent).toBeVisible();
  await email.fill('anna@example.test');
  await expect(sent).toHaveCount(0);
  await send.click();
  await expect(sent).toBeVisible();
  await add.click();
  await expect(employee).toHaveValue('22');
  await expect(sent).toHaveCount(0);
  await expect(email).toHaveValue('');
});

test('Telegram setup remembers an active assignee but not the phone, and rejects a stale choice', async ({ page }) => {
  await mockSetup(page);
  let active = true;
  await page.route('**/api/employees?company_id=7', (route) => route.fulfill({ json: [
    { id: 19, company_id: 7, name: 'Владелец', position: '', is_active: true },
    { id: 20, company_id: 7, name: 'Анна', position: '', is_active: active },
  ] }));
  await page.goto('/accounts');
  await page.getByRole('button', { name: 'Настроить компанию' }).click();
  const wizard = page.getByRole('dialog', { name: 'Настройка компании' });
  const next = wizard.getByRole('button', { name: 'Продолжить', exact: true });
  await next.click();
  await expect(wizard.getByLabel('Имя сотрудника')).toBeVisible();
  await next.click();
  const assignee = wizard.getByLabel('Ответственный');
  await assignee.selectOption('20');
  await wizard.getByLabel('Номер телефона').fill('+15550100230');
  const resume = async () => {
    await wizard.getByRole('button', { name: 'Закрыть и продолжить позже' }).click();
    await page.reload();
    await page.getByRole('button', { name: 'Продолжить настройку' }).click();
  };
  await resume();
  await expect(assignee).toHaveValue('20');
  await expect(wizard.getByLabel('Номер телефона')).toHaveValue('');
  active = false;
  await resume();
  await expect(assignee).toHaveValue('');
  await expect(wizard.getByRole('button', { name: 'Создать и подключить' })).toBeDisabled();
});

test('back after postponing Telegram returns to account setup', async ({ page }) => {
  await mockSetup(page, 'owner', true);
  await page.goto('/accounts');
  const wizard = page.getByRole('dialog', { name: 'Настройка компании' });
  await wizard.getByRole('button', { name: 'Продолжить', exact: true }).click();
  await wizard.getByRole('button', { name: 'Продолжить без сотрудников' }).click();
  await wizard.getByRole('button', { name: 'Подключить Telegram позже' }).click();
  await expect(wizard.getByText('Шаг 5 из 7. Теги и алерты')).toBeVisible();
  await wizard.getByRole('button', { name: 'Назад' }).click();
  await expect(wizard.getByLabel('Номер телефона')).toBeVisible();
});

test('setup cannot finish with missing import and unknown account status', async ({ page }) => {
  await mockSetup(page, 'owner', true);
  await page.addInitScript(() => localStorage.setItem('telecorp:onboarding:7:11', JSON.stringify({
    step: 6, accountId: 23, complete: false,
  })));
  let fail = true;
  await page.route('**/api/accounts?company_id=7', (route) => fail
    ? route.fulfill({ status: 400, json: { error: 'Нет списка аккаунтов' } })
    : route.fulfill({ json: [] }));
  await page.goto('/accounts');
  const wizard = page.getByRole('dialog', { name: 'Настройка компании' });
  await expect(wizard.getByText('Не удалось проверить аккаунт')).toBeVisible();
  await expect(wizard.getByRole('button', { name: 'Открыть дашборд' })).toHaveCount(0);
  fail = false;
  await wizard.getByRole('button', { name: 'Повторить', exact: true }).click();
  await wizard.getByRole('button', { name: 'Выбрать другой аккаунт' }).click();
  await expect(wizard.getByLabel('Номер телефона')).toBeVisible();
});

test('owner can add custom alert rules and retry the remaining rules in a starter set', async ({ page }) => {
  await mockSetup(page);
  await page.addInitScript(() => localStorage.setItem('telecorp:onboarding:7:11', JSON.stringify({
    step: 4, accountId: null, complete: false,
  })));
  const saved: Array<{ id: number; name: string; condition: string; is_active: boolean }> = [];
  let rejectSecondRule = true;
  let rejectRefresh = false;
  await page.route('**/api/alert-rules?company_id=7', async (route) => {
    const request = route.request();
    expect(request.headers().authorization).toBe('Bearer owner-browser-test');
    if (request.method() === 'GET') {
      return rejectRefresh
        ? route.fulfill({ status: 503, json: { error: 'Список правил временно недоступен' } })
        : route.fulfill({ json: saved });
    }
    expect(request.method()).toBe('POST');
    const rule = request.postDataJSON();
    expect(rule.is_active).toBe(true);
    expect(saved.map((item) => item.name)).not.toContain(rule.name);
    if (rule.name === 'Жалоба руководителю' && rejectSecondRule) {
      rejectSecondRule = false;
      rejectRefresh = true;
      return route.fulfill({ status: 503, json: { error: 'Сервис временно недоступен' } });
    }
    const created = { ...rule, id: saved.length + 1 };
    saved.push(created);
    return route.fulfill({ status: 201, json: created });
  });

  await page.goto('/dashboard');
  await page.getByRole('button', { name: 'Продолжить настройку' }).click();
  const wizard = page.getByRole('dialog', { name: 'Настройка компании' });
  await wizard.getByRole('button', { name: 'Добавить готовые правила' }).click();
  await expect(wizard.getByText('Сервис временно недоступен', { exact: true })).toBeVisible();
  await expect(wizard.getByText('Список правил временно недоступен', { exact: true })).toBeVisible();
  await expect(wizard.getByRole('status')).toContainText('Правил из набора добавлено: 1');
  await expect(wizard.getByRole('button', { name: 'Добавить готовые правила' })).toBeDisabled();
  rejectRefresh = false;
  await wizard.getByRole('button', { name: 'Повторить', exact: true }).click();
  await expect(wizard.getByText('Запрос возврата', { exact: true })).toBeVisible();
  await wizard.getByRole('button', { name: 'Добавить готовые правила' }).click();
  await expect(wizard.getByRole('button', { name: 'Готовые правила добавлены' })).toBeDisabled();

  await wizard.getByLabel('Название правила').fill('Вопрос о гарантии');
  await wizard.getByLabel('Когда создавать алерт').fill('Клиент просит разъяснить условия гарантии.');
  await wizard.getByRole('button', { name: 'Создать правило' }).click();
  await expect(wizard.getByText('Вопрос о гарантии', { exact: true })).toBeVisible();
  expect(saved).toHaveLength(3);
});

test('new owner automatically sees the setup wizard', async ({ page }) => {
  await mockSetup(page, 'owner', true);
  await page.goto('/accounts');
  await expect(page.getByRole('dialog', { name: 'Настройка компании' })).toBeVisible();
});

test('manager cannot open the setup wizard', async ({ page }) => {
  await mockSetup(page, 'manager', true);
  await page.goto('/accounts');
  await expect(page.getByRole('heading', { level: 1, name: 'Telegram-аккаунты' })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Настроить компанию' })).toHaveCount(0);
  await expect(page.getByRole('dialog', { name: 'Настройка компании' })).toHaveCount(0);
});
