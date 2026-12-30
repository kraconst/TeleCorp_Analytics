import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { http, HttpResponse } from 'msw';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { clearAuthToken, setAuthToken } from '@/api/client';
import { App } from '@/App';
import { ToastProvider } from '@/components/feedback/ToastProvider';
import { DevSessionProvider } from '@/context/DevSessionContext';
import { ResolvedAlertsProvider } from '@/context/ResolvedAlertsContext';
import type { ActiveUserRole, ApiToken, AuthUser } from '@/types/api';
import { server } from './server';

const SECRET = 'tca_one-time-secret';
const DAY = 86_400_000;
const fromNow = (days: number) => new Date(Date.now() + days * DAY).toISOString();
const company = { id: 1, name: 'Север', timezone: 'Europe/Moscow', no_reply_threshold: 0, created_at: '2026-09-01T00:00:00Z' };

const makeToken = (overrides: Partial<ApiToken>): ApiToken => ({
  id: 1, name: 'Cursor', user_id: 5, expires_at: fromNow(30), last_used_at: null, revoked_at: null, created_at: fromNow(-1), ...overrides,
});

/** A small /tokens backend with the list in memory. */
function mockTokens(initial: ApiToken[] = []) {
  const state = { tokens: initial, lists: 0, created: [] as unknown[], revoked: [] as number[] };
  server.use(
    http.get('*/api/tokens', () => {
      state.lists += 1;
      return HttpResponse.json(state.tokens);
    }),
    http.post('*/api/tokens', async ({ request }) => {
      const body = (await request.json()) as { name: string; expires_in_days: number };
      state.created.push(body);
      const token = makeToken({ id: 100 + state.created.length, name: body.name, expires_at: fromNow(body.expires_in_days) });
      state.tokens = [token, ...state.tokens];
      return HttpResponse.json(
        { id: token.id, name: token.name, token: SECRET, expires_at: token.expires_at, created_at: token.created_at },
        { status: 201 },
      );
    }),
    http.delete('*/api/tokens/:id', ({ params }) => {
      const id = Number(params.id);
      state.revoked.push(id);
      state.tokens = state.tokens.map((token) => (token.id === id ? { ...token, revoked_at: fromNow(0) } : token));
      return new HttpResponse(null, { status: 204 });
    }),
  );
  return state;
}

function renderApp(role: ActiveUserRole | null) {
  if (role) {
    const user: AuthUser = {
      id: 5, company_id: 1, email: 'me@example.invalid', role, employee_id: role === 'manager' ? 2 : null, created_at: '2026-12-01T00:00:00Z',
    };
    setAuthToken('session-jwt');
    server.use(http.get('*/api/me', () => HttpResponse.json({ user, company })));
  }
  const queryClient = new QueryClient();
  render(
    <QueryClientProvider client={queryClient}>
      <DevSessionProvider>
        <ResolvedAlertsProvider>
          <ToastProvider>
            <MemoryRouter initialEntries={['/tokens']}><App /></MemoryRouter>
          </ToastProvider>
        </ResolvedAlertsProvider>
      </DevSessionProvider>
    </QueryClientProvider>,
  );
  return queryClient;
}

/** Everything that outlives the dialog: query and mutation caches, browser storage, the address. */
function persisted(queryClient: QueryClient) {
  return JSON.stringify([
    queryClient.getQueryCache().getAll().map(({ queryKey, state }) => [queryKey, state]),
    queryClient.getMutationCache().getAll().map(({ state }) => state),
    { ...localStorage },
    { ...sessionStorage },
    window.location.href,
    window.history.state,
  ]);
}

const row = async (name: string) => (await screen.findByText(name)).closest('li')!;
const openForm = async (user: ReturnType<typeof userEvent.setup>) => {
  await user.click(await screen.findByRole('button', { name: 'Создать токен' }, { timeout: 5000 }));
  return screen.getByRole('dialog', { name: 'Создать API-токен' });
};

beforeEach(() => {
  server.use(
    http.get('*/api/accounts', () => HttpResponse.json([])),
    http.get('*/api/analytics/metrics/notifications', () => HttpResponse.json({ items: [], unread: 0 })),
    http.get('*/api/alerts', () => HttpResponse.json([])),
    http.get('*/api/chats', () => HttpResponse.json([])),
    http.get('*/api/companies/1', () => HttpResponse.json(company)),
    http.get('*/api/users', () => HttpResponse.json({ error: 'forbidden' }, { status: 403 })),
  );
});
afterEach(() => clearAuthToken());

describe('TokensPage', () => {
  it('asks to sign in and does not call the API without a JWT session', async () => {
    const api = mockTokens();
    renderApp(null);
    await userEvent.click(await screen.findByRole('button', { name: 'Войти в аккаунт' }, { timeout: 5000 }));
    expect(screen.getByRole('dialog')).toBeInTheDocument();
    expect(api.lists).toBe(0);
  });

  it('shows an owner the tokens of the company with their state and user', async () => {
    mockTokens([
      makeToken({ id: 1, name: 'Мой', last_used_at: '2026-11-03T10:00:00Z' }),
      makeToken({ id: 2, name: 'Чужой', user_id: 9 }),
      makeToken({ id: 3, name: 'Старый', expires_at: fromNow(-1) }),
      makeToken({ id: 4, name: 'Отключённый', revoked_at: fromNow(-1) }),
    ]);
    renderApp('owner');
    const own = within(await row('Мой'));
    expect(own.getByText('Активен')).toBeInTheDocument();
    expect(own.getByText(/вы \(me@example\.invalid\)/)).toBeInTheDocument();
    expect(own.getByText(/3 нояб\. 2026/)).toBeInTheDocument();
    const other = within(await row('Чужой'));
    expect(other.getByText(/пользователь #9/)).toBeInTheDocument();
    expect(other.getByText('Не использовался')).toBeInTheDocument();
    expect(other.getByRole('button', { name: 'Отозвать токен «Чужой»' })).toBeInTheDocument();
    for (const [name, state] of [['Старый', 'Истёк'], ['Отключённый', 'Отозван']]) {
      const inactive = within(await row(name));
      expect(inactive.getByText(state)).toBeInTheDocument();
      expect(inactive.queryByRole('button')).not.toBeInTheDocument();
    }
  });

  it('names the holders of other tokens for an owner', async () => {
    server.use(http.get('*/api/users', () => HttpResponse.json([{ id: 9, company_id: 1, email: 'ivan@example.invalid', role: 'manager', employee_id: 2 }])));
    mockTokens([makeToken({ id: 2, name: 'Чужой', user_id: 9 }), makeToken({ id: 3, name: 'Неизвестный', user_id: 10 })]);
    renderApp('owner');
    expect(await within(await row('Чужой')).findByText(/ivan@example\.invalid/)).toBeInTheDocument();
    expect(within(await row('Неизвестный')).getByText(/пользователь #10/)).toBeInTheDocument();
  });

  it('gives a manager the menu item and their own tokens without user ids', async () => {
    let userLists = 0;
    server.use(http.get('*/api/users', () => { userLists += 1; return HttpResponse.json([]); }));
    mockTokens([makeToken({ name: 'Мой' })]);
    renderApp('manager');
    expect(within(await row('Мой')).getByText('Активен')).toBeInTheDocument();
    expect(screen.queryByText(/Владелец токена/)).not.toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'API-токены' })).toHaveAttribute('href', '/tokens');
    expect(screen.getByRole('heading', { name: 'API-токены', level: 1 })).toBeInTheDocument();
    expect(screen.queryByRole('link', { name: 'Сотрудники' })).not.toBeInTheDocument();
    expect(userLists).toBe(0);
  });

  it('shows the loading and empty states', async () => {
    let release = () => {};
    const gate = new Promise<void>((resolve) => { release = resolve; });
    server.use(http.get('*/api/tokens', async () => {
      await gate;
      return HttpResponse.json([]);
    }));
    renderApp('owner');
    expect(await screen.findByText('Загружаем токены…', {}, { timeout: 5000 })).toBeInTheDocument();
    release();
    expect(await screen.findByText('Токенов пока нет')).toBeInTheDocument();
  });

  it('explains a list error and loads the list again', async () => {
    server.use(http.get('*/api/tokens', () => HttpResponse.json({ error: 'service unavailable' }, { status: 503 })));
    renderApp('owner');
    expect(await screen.findByRole('alert', {}, { timeout: 5000 })).toHaveTextContent('API-токены не подключены на сервере');
    mockTokens([makeToken({ name: 'Мой' })]);
    await userEvent.click(screen.getByRole('button', { name: 'Повторить' }));
    expect(await row('Мой')).toBeInTheDocument();
  });

  it('shows the secret once and leaves no trace of it after closing', async () => {
    const user = userEvent.setup();
    const write = vi.spyOn(navigator.clipboard, 'writeText').mockResolvedValue();
    const logs = (['log', 'info', 'warn', 'error', 'debug'] as const).map((method) => vi.spyOn(console, method));
    const api = mockTokens();
    const queryClient = renderApp('manager');
    const form = within(await openForm(user));
    expect(form.getByLabelText('Срок действия, дней')).toHaveValue(30);
    await user.type(form.getByLabelText('Название'), '  Cursor  {Enter}');

    const dialog = within(await screen.findByRole('dialog', { name: 'Токен создан' }));
    expect(dialog.getByText(SECRET)).toBeInTheDocument();
    expect(dialog.getByText(/посмотреть его снова нельзя/)).toBeInTheDocument();
    expect(api.created).toEqual([{ name: 'Cursor', expires_in_days: 30 }]);
    await user.click(dialog.getByRole('button', { name: 'Скопировать токен' }));
    expect(write).toHaveBeenCalledWith(SECRET);
    expect(await screen.findByText('Токен скопирован')).toBeInTheDocument();
    expect(persisted(queryClient)).not.toContain(SECRET);

    await user.click(dialog.getByRole('button', { name: 'Готово' }));
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    expect(await row('Cursor')).toBeInTheDocument();
    expect(document.documentElement.outerHTML).not.toContain(SECRET);
    expect(persisted(queryClient)).not.toContain(SECRET);
    expect(JSON.stringify(logs.flatMap((log) => log.mock.calls.map((call) => call.map(String))))).not.toContain(SECRET);

    const reopened = within(await openForm(user));
    expect(reopened.getByLabelText('Название')).toHaveValue('');
    expect(screen.queryByText(SECRET)).not.toBeInTheDocument();
  });

  it.each(['Готово', 'Закрыть'])('keeps the secret after Escape and a click outside, and closes with «%s»', async (button) => {
    const user = userEvent.setup({ pointerEventsCheck: 0 });
    mockTokens();
    renderApp('owner');
    await user.type(within(await openForm(user)).getByLabelText('Название'), 'Cursor{Enter}');
    expect(await screen.findByText(SECRET)).toBeInTheDocument();
    await user.keyboard('{Escape}');
    await user.click(document.querySelector<HTMLElement>('.fixed.inset-0')!);
    expect(screen.getByText(SECRET)).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: button }));
    expect(screen.queryByText(SECRET)).not.toBeInTheDocument();
  });

  it('closes the form with Escape before a token exists', async () => {
    const user = userEvent.setup();
    mockTokens();
    renderApp('owner');
    await openForm(user);
    await user.keyboard('{Escape}');
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
  });

  it('reports a failed copy and keeps the secret on the screen', async () => {
    const user = userEvent.setup();
    vi.spyOn(navigator.clipboard, 'writeText').mockRejectedValue(new Error('denied'));
    mockTokens();
    renderApp('owner');
    await user.type(within(await openForm(user)).getByLabelText('Название'), 'Cursor{Enter}');
    await user.click(await screen.findByRole('button', { name: 'Скопировать токен' }));
    expect(await screen.findByRole('alert')).toHaveTextContent('Не удалось скопировать');
    expect(screen.getByText(SECRET)).toBeInTheDocument();
    expect(screen.queryByText('Токен скопирован')).not.toBeInTheDocument();
  });

  it('removes the secret when the server ends the session', async () => {
    const user = userEvent.setup();
    mockTokens();
    const queryClient = renderApp('owner');
    await user.type(within(await openForm(user)).getByLabelText('Название'), 'Cursor{Enter}');
    expect(await screen.findByText(SECRET)).toBeInTheDocument();
    server.use(http.get('*/api/tokens', () => HttpResponse.json({ error: 'invalid token' }, { status: 401 })));
    await act(() => queryClient.invalidateQueries({ queryKey: ['tokens'] }));
    await waitFor(() => expect(screen.queryByText(SECRET)).not.toBeInTheDocument());
    expect(screen.queryByRole('heading', { name: 'API-токены' })).not.toBeInTheDocument();
    expect(persisted(queryClient)).not.toContain(SECRET);
  });

  it('checks the name and the lifetime before sending', async () => {
    const user = userEvent.setup();
    const api = mockTokens();
    renderApp('owner');
    const form = within(await openForm(user));
    const name = form.getByLabelText(/^Название/);
    const days = form.getByLabelText(/^Срок действия/);
    const submit = form.getByRole('button', { name: 'Создать' });

    fireEvent.change(name, { target: { value: '   ' } });
    await user.click(submit);
    expect(await form.findByText('Введите название токена')).toBeInTheDocument();
    fireEvent.change(name, { target: { value: '😀'.repeat(129) } });
    expect(await form.findByText('Не больше 128 символов')).toBeInTheDocument();

    // Counted in code points, like on the server: this is 256 UTF-16 units.
    fireEvent.change(name, { target: { value: ` ${'😀'.repeat(128)} ` } });
    await waitFor(() => expect(form.queryByText('Не больше 128 символов')).not.toBeInTheDocument());
    for (const value of ['', '0', '-1', '1.5']) {
      fireEvent.change(days, { target: { value } });
      await user.click(submit);
      expect(await form.findByText('Укажите целое число дней, не меньше 1')).toBeInTheDocument();
      expect(days).toBeInvalid();
    }
    expect(api.created).toEqual([]);

    fireEvent.change(days, { target: { value: '1' } });
    await user.click(submit);
    expect(await screen.findByText(SECRET)).toBeInTheDocument();
    expect(api.created).toEqual([{ name: '😀'.repeat(128), expires_in_days: 1 }]);
  });

  it.each([
    [400, 'validation error: expires_in_days must be between 1 and 90', /от 1 до 90 дн/],
    [400, 'invalid JSON body', /не принял название или срок/],
    [409, 'active API token limit (10) reached; revoke an existing token first', /10 активных токенов/],
    [503, 'service unavailable', /не подключены на сервере/],
  ])('explains creation error %i (%s) and keeps the form', async (status, error, text) => {
    const user = userEvent.setup();
    mockTokens();
    server.use(http.post('*/api/tokens', () => HttpResponse.json({ error }, { status })));
    renderApp('owner');
    const form = within(await openForm(user));
    await user.type(form.getByLabelText('Название'), 'Cursor{Enter}');
    const alert = await form.findByRole('alert');
    expect(alert).toHaveTextContent(text);
    expect(alert).not.toHaveTextContent(error);
    expect(form.getByLabelText('Название')).toHaveValue('Cursor');
  });

  it('warns that the token may exist when the response is lost, and reloads the list', async () => {
    const user = userEvent.setup();
    const api = mockTokens();
    server.use(http.post('*/api/tokens', () => {
      api.tokens = [makeToken({ name: 'Cursor' })];
      return HttpResponse.error();
    }));
    renderApp('owner');
    await user.type(within(await openForm(user)).getByLabelText('Название'), 'Cursor{Enter}');
    expect(await screen.findByRole('alert')).toHaveTextContent('токен мог быть создан');
    await user.click(screen.getByRole('button', { name: 'Отмена' }));
    expect(await row('Cursor')).toBeInTheDocument();
  });

  it('cannot be closed or sent again while the token is being created', async () => {
    const user = userEvent.setup();
    mockTokens();
    let release = () => {};
    let requests = 0;
    const gate = new Promise<void>((resolve) => { release = resolve; });
    server.use(http.post('*/api/tokens', async () => {
      requests += 1;
      await gate;
      return HttpResponse.json({ id: 1, name: 'Cursor', token: SECRET, expires_at: fromNow(30), created_at: fromNow(0) }, { status: 201 });
    }));
    renderApp('owner');
    await user.type(within(await openForm(user)).getByLabelText('Название'), 'Cursor{Enter}');
    expect(await screen.findByRole('button', { name: 'Создаём…' })).toBeDisabled();
    await user.keyboard('{Enter}{Escape}');
    await user.click(screen.getByRole('button', { name: 'Закрыть' }));
    expect(screen.getByRole('dialog')).toBeInTheDocument();
    release();
    expect(await screen.findByText(SECRET)).toBeInTheDocument();
    expect(requests).toBe(1);
  });

  it('revokes a token only after confirmation and reloads the list', async () => {
    const api = mockTokens([makeToken({ id: 2, name: 'Чужой', user_id: 9 })]);
    renderApp('owner');
    const item = within(await row('Чужой'));
    await userEvent.click(item.getByRole('button', { name: 'Отозвать токен «Чужой»' }));
    expect(item.getByText(/сразу потеряют доступ/)).toBeInTheDocument();
    await userEvent.click(item.getByRole('button', { name: 'Отмена' }));
    expect(api.revoked).toEqual([]);

    await userEvent.click(item.getByRole('button', { name: 'Отозвать токен «Чужой»' }));
    await userEvent.click(item.getByRole('button', { name: 'Отозвать токен' }));
    expect(await item.findByText('Отозван')).toBeInTheDocument();
    expect(api.revoked).toEqual([2]);
    expect(item.queryByRole('button')).not.toBeInTheDocument();
  });

  it('keeps the confirmation after a failed revocation, and reloads the list after 404', async () => {
    const api = mockTokens([makeToken({ id: 2, name: 'Мой' })]);
    server.use(http.delete('*/api/tokens/2', () => HttpResponse.json({ error: 'internal server error' }, { status: 500 })));
    renderApp('manager');
    const item = within(await row('Мой'));
    await userEvent.click(item.getByRole('button', { name: 'Отозвать токен «Мой»' }));
    await userEvent.click(item.getByRole('button', { name: 'Отозвать токен' }));
    expect(await item.findByRole('alert')).toHaveTextContent('Токен не отозван');
    expect(item.getByText('Активен')).toBeInTheDocument();

    api.tokens = [];
    server.use(http.delete('*/api/tokens/2', () => HttpResponse.json({ error: 'API token not found' }, { status: 404 })));
    await userEvent.click(item.getByRole('button', { name: 'Отозвать токен' }));
    expect(await screen.findByText('Токен не найден. Список обновлён')).toBeInTheDocument();
    expect(await screen.findByText('Токенов пока нет')).toBeInTheDocument();
  });
});
