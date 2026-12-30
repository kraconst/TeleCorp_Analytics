import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { http, HttpResponse } from 'msw';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, describe, expect, it } from 'vitest';
import { clearAuthToken } from '@/api/client';
import { DevSessionProvider, useDevSession } from '@/context/DevSessionContext';
import { AssistantPage } from '@/features/assistant/AssistantPage';
import {
  ASSISTANT_HISTORY_STORAGE_KEY,
  MAX_HISTORY_SOURCES,
  clearAssistantHistory,
  saveAssistantHistory,
} from '@/features/assistant/history';
import { chatStatusConfig } from '@/lib/statusConfig';
import type { AssistantAnswer, AssistantQueryRequest, AuthUser } from '@/types/api';
import { server } from './server';

const answer: AssistantAnswer = {
  answer: 'Нашёл <b>два</b> чата',
  chats: [
    { id: 42, contact_name: 'Марина Белова', status: 'unhappy', reason: 'Просила скидку', url: 'https://evil.invalid/' },
    { id: 43, contact_name: ' ', status: 'negotiation', reason: '', url: '/chats?view=split&chat_id=43' },
  ],
  tools_used: ['search_messages'],
  degraded: false,
  history_truncated: false,
};

const user = (id: number): AuthUser => ({
  id, company_id: 1, email: `user${id}@example.invalid`, role: 'manager', employee_id: id, created_at: '2026-12-01T00:00:00Z',
});

function SessionControls() {
  const { loginWithToken, logout, authRequired } = useDevSession();
  return (
    <>
      <button onClick={() => loginWithToken('token-1', user(1))}>login 1</button>
      <button onClick={() => loginWithToken('token-2', user(2))}>login 2</button>
      <button onClick={logout}>logout</button>
      {authRequired && <p>auth required</p>}
    </>
  );
}

function renderPage(mockChats = true) {
  if (mockChats) server.use(http.get('*/api/chats/:id', ({ params }) => HttpResponse.json({ id: Number(params.id), tags: [] })));
  return render(
    <QueryClientProvider client={new QueryClient()}>
      <DevSessionProvider>
        <MemoryRouter>
          <SessionControls />
          <AssistantPage />
        </MemoryRouter>
      </DevSessionProvider>
    </QueryClientProvider>,
  );
}

/** Answers every request and records the bodies. */
function mockAnswer(overrides: Partial<AssistantAnswer> = {}) {
  const bodies: AssistantQueryRequest[] = [];
  server.use(
    http.post('*/api/assistant/query', async ({ request }) => {
      bodies.push((await request.json()) as AssistantQueryRequest);
      return HttpResponse.json({ ...answer, ...overrides });
    }),
  );
  return bodies;
}

/** Holds the response until `release` is called. */
function mockPendingAnswer() {
  const state = { requests: 0, aborted: false, release: () => {} };
  const gate = new Promise<void>((resolve) => {
    state.release = resolve;
  });
  server.use(
    http.post('*/api/assistant/query', async ({ request }) => {
      state.requests += 1;
      request.signal.addEventListener('abort', () => {
        state.aborted = true;
      });
      await gate;
      return HttpResponse.json(answer);
    }),
  );
  return state;
}

const field = () => screen.getByRole('textbox', { name: 'Вопрос помощнику' });
const stored = () => sessionStorage.getItem(ASSISTANT_HISTORY_STORAGE_KEY);
const settle = () => act(() => new Promise((resolve) => setTimeout(resolve, 50)));

afterEach(() => clearAuthToken());

describe('AssistantPage', () => {
  it('shows the answer as plain text with cards that link to the chats by id', async () => {
    const bodies = mockAnswer();
    renderPage();
    await userEvent.type(field(), '  Где просили скидку?  {Enter}');

    expect(await screen.findByText('Нашёл <b>два</b> чата')).toBeInTheDocument();
    const log = screen.getByRole('log');
    expect(within(log).getByText('Где просили скидку?')).toBeInTheDocument();
    expect(within(log).getByText(chatStatusConfig.unhappy.label)).toBeInTheDocument();
    expect(within(log).getByText('Просила скидку')).toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'Перейти в чат: Марина Белова' })).toHaveAttribute('href', '/chats?view=split&chat_id=42');
    expect(screen.getByRole('link', { name: 'Перейти в чат: Чат #43' })).toHaveAttribute('href', '/chats?view=split&chat_id=43');
    expect(bodies).toEqual([{ question: 'Где просили скидку?', history: [] }]);
    expect(field()).toHaveValue('');
    expect(field()).toHaveFocus();
  });

  it('sends completed exchanges as history and restores them after a remount', async () => {
    const bodies = mockAnswer();
    const first = renderPage();
    await userEvent.type(field(), 'Первый{Enter}');
    await screen.findByText(answer.answer);
    first.unmount();

    renderPage();
    expect(await screen.findByText('Первый')).toBeInTheDocument();
    expect(screen.getByRole('link', { name: /Марина Белова/ })).toBeInTheDocument();
    await userEvent.type(field(), 'Второй');
    await userEvent.click(screen.getByRole('button', { name: 'Отправить' }));
    await waitFor(() => expect(screen.getAllByText(answer.answer)).toHaveLength(2));
    expect(bodies[1]).toEqual({
      question: 'Второй',
      history: [{ role: 'user', content: 'Первый' }, { role: 'assistant', content: answer.answer }],
    });
    expect(field()).toHaveFocus();
  });

  it('checks restored chats before displaying or replaying answers, including after a network error', async () => {
    const bodies = mockAnswer();
    const first = renderPage();
    await userEvent.type(field(), 'Скрытый вопрос{Enter}');
    await screen.findByText(answer.answer);
    first.unmount();

    server.use(http.get('*/api/chats/:id', () => HttpResponse.error()));
    renderPage(false);
    expect(screen.queryByText(answer.answer)).not.toBeInTheDocument();
    expect(screen.queryByRole('textbox')).not.toBeInTheDocument();
    expect(await screen.findByRole('alert')).toHaveTextContent('Не удалось проверить доступ');
    expect(screen.queryByText('Скрытый вопрос')).not.toBeInTheDocument();

    server.use(http.get('*/api/chats/:id', () => HttpResponse.json({}, { status: 403 })));
    await userEvent.click(screen.getByRole('button', { name: 'Повторить' }));
    await screen.findByRole('textbox');
    expect(screen.queryByText(answer.answer)).not.toBeInTheDocument();
    expect(stored()).not.toContain('Скрытый вопрос');
    await userEvent.type(field(), 'Новый вопрос{Enter}');
    await waitFor(() => expect(bodies[1]?.history).toEqual([]));
  });

  it('displays the 101st source once without storing, resubmitting or replaying its answer', async () => {
    const ids = Array.from({ length: MAX_HISTORY_SOURCES }, (_, i) => i + 1);
    saveAssistantHistory('dev:1', [{
      id: 0, question: 'Первый вопрос', answer: 'Прежний ответ', chats: [],
      inheritedChatIds: ids, degraded: false, history_truncated: false,
    }]);
    const bodies = mockAnswer({ chats: [{ ...answer.chats[0], id: MAX_HISTORY_SOURCES + 1 }] });
    renderPage();
    await screen.findByText('Прежний ответ');
    await userEvent.type(field(), 'Продолжение{Enter}');
    expect(await screen.findByText(answer.answer)).toBeVisible();
    expect(screen.getByRole('link', { name: /Марина Белова/ })).toBeVisible();
    expect(screen.getByRole('status')).toHaveTextContent('История очищена');
    expect(screen.queryByText('Прежний ответ')).not.toBeInTheDocument();
    expect(field()).toHaveValue('');
    expect(stored()).toBeNull();
    expect(bodies).toHaveLength(1);
    expect(bodies[0].history).toHaveLength(2);

    const next = mockAnswer({ answer: 'С чистого листа', chats: [] });
    await userEvent.type(field(), 'Новый вопрос{Enter}');
    await screen.findByText('С чистого листа');
    expect(next).toEqual([{ question: 'Новый вопрос', history: [] }]);
    expect(screen.queryByText(answer.answer)).not.toBeInTheDocument();
    expect(screen.queryByRole('status')).not.toBeInTheDocument();
    expect(stored()).not.toContain('Продолжение');
  });

  it('drops inherited history when access is revoked before the next question', async () => {
    saveAssistantHistory('dev:1', [{
      id: 0, question: 'Закрытый вопрос', answer: 'Закрытый ответ', chats: [],
      inheritedChatIds: [17], degraded: false, history_truncated: false,
    }]);
    const bodies = mockAnswer();
    renderPage();
    await screen.findByText('Закрытый ответ');
    server.use(http.get('*/api/chats/17', () => HttpResponse.json({}, { status: 403 })));
    await userEvent.type(field(), 'Рабочий вопрос{Enter}');
    await screen.findByText(answer.answer);
    expect(bodies).toEqual([{ question: 'Рабочий вопрос', history: [] }]);
    expect(screen.queryByText('Закрытый ответ')).not.toBeInTheDocument();
    expect(stored()).not.toContain('Закрытый ответ');
  });

  it('warns about fallback search and truncated history', async () => {
    mockAnswer({ degraded: true, history_truncated: true });
    renderPage();
    await userEvent.type(field(), 'Вопрос{Enter}');
    expect(await screen.findByText(/Поиск работал в резервном режиме/)).toBeInTheDocument();
    expect(screen.getByText(/Часть ранней истории не учтена/)).toBeInTheDocument();
  });

  it.each([
    [400, /Сервер не принял вопрос/],
    [502, /AI-провайдер вернул ошибку/],
    [503, /AI-помощник не настроен/],
    [504, /Помощник не успел ответить/],
  ])('explains status %i in Russian', async (status, text) => {
    server.use(http.post('*/api/assistant/query', () => HttpResponse.json({ error: 'English text' }, { status })));
    renderPage();
    await userEvent.type(field(), 'Вопрос{Enter}');
    expect(await screen.findByRole('alert')).toHaveTextContent(text);
    expect(screen.queryByText('English text')).not.toBeInTheDocument();
    expect(stored()).toBeNull();
  });

  it('keeps the failed question and repeats it without adding it to the history', async () => {
    server.use(http.post('*/api/assistant/query', () => HttpResponse.error(), { once: true }));
    renderPage();
    await userEvent.type(field(), 'Важный вопрос{Enter}');
    expect(await screen.findByRole('alert')).toHaveTextContent('Не удалось связаться с сервером');
    expect(screen.getByText('Важный вопрос')).toBeInTheDocument();

    const bodies = mockAnswer();
    await userEvent.click(screen.getByRole('button', { name: 'Повторить' }));
    expect(await screen.findByText(answer.answer)).toBeInTheDocument();
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
    expect(screen.getAllByText('Важный вопрос')).toHaveLength(1);
    expect(bodies).toEqual([{ question: 'Важный вопрос', history: [] }]);
  });

  it('does not send twice while waiting, and stops without an error', async () => {
    const pending = mockPendingAnswer();
    renderPage();
    await userEvent.type(field(), 'Долгий вопрос{Enter}');
    expect(screen.getByRole('status')).toHaveTextContent('Помощник ищет ответ');
    await waitFor(() => expect(pending.requests).toBe(1));
    await userEvent.type(field(), 'Ещё{Enter}');
    expect(field()).toHaveValue('Ещё');
    await userEvent.clear(field());

    await userEvent.click(screen.getByRole('button', { name: 'Остановить' }));
    await waitFor(() => expect(pending.aborted).toBe(true));
    pending.release();
    await settle();
    expect(pending.requests).toBe(1);
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
    expect(screen.queryByRole('status')).not.toBeInTheDocument();
    expect(screen.queryByText(answer.answer)).not.toBeInTheDocument();
    expect(field()).toHaveValue('Долгий вопрос');
    expect(field()).toHaveFocus();
    expect(stored()).toBeNull();
  });

  it('clears the dialog and its stored copy', async () => {
    const bodies = mockAnswer();
    renderPage();
    await userEvent.type(field(), 'Первый{Enter}');
    await screen.findByText(answer.answer);
    expect(stored()).not.toBeNull();
    await userEvent.click(screen.getByRole('button', { name: 'Очистить диалог' }));
    expect(screen.queryByText('Первый')).not.toBeInTheDocument();
    expect(stored()).toBeNull();
    await userEvent.type(field(), 'Второй{Enter}');
    await screen.findByText(answer.answer);
    expect(bodies[1].history).toEqual([]);
  });

  it('counts code points after trimming and allows at most 2000', async () => {
    const bodies = mockAnswer();
    renderPage();
    const send = screen.getByRole('button', { name: 'Отправить' });
    expect(send).toBeDisabled();
    fireEvent.change(field(), { target: { value: '   ' } });
    expect(send).toBeDisabled();

    fireEvent.change(field(), { target: { value: '😀'.repeat(2001) } });
    expect(send).toBeDisabled();
    expect(field()).toBeInvalid();
    expect(screen.getByText(/2001 из 2000/)).toBeInTheDocument();
    fireEvent.keyDown(field(), { key: 'Enter' });

    fireEvent.change(field(), { target: { value: ` ${'😀'.repeat(2000)} ` } });
    expect(send).toBeEnabled();
    fireEvent.keyDown(field(), { key: 'Enter' });
    await screen.findByText(answer.answer);
    expect(bodies.map(({ question }) => question)).toEqual(['😀'.repeat(2000)]);
  });

  it('does not send on Shift+Enter or while an IME composition is confirmed', async () => {
    const bodies = mockAnswer();
    renderPage();
    await userEvent.type(field(), 'Строка{Shift>}{Enter}{/Shift}вторая');
    expect(field()).toHaveValue('Строка\nвторая');
    fireEvent.keyDown(field(), { key: 'Enter', isComposing: true });
    fireEvent.keyDown(field(), { key: 'Enter', keyCode: 229 });
    await settle();
    expect(bodies).toEqual([]);
    expect(field()).toHaveValue('Строка\nвторая');
  });

  it('hides the history from the next user after logout and login', async () => {
    const bodies = mockAnswer();
    renderPage();
    await userEvent.click(screen.getByText('login 1'));
    await userEvent.type(field(), 'Секрет первого{Enter}');
    await screen.findByText(answer.answer);
    await userEvent.type(field(), 'черновик');

    await userEvent.click(screen.getByText('logout'));
    expect(screen.queryByText('Секрет первого')).not.toBeInTheDocument();
    expect(field()).toHaveValue('');
    expect(stored()).toBeNull();

    await userEvent.click(screen.getByText('login 2'));
    await userEvent.type(field(), 'Вопрос второго{Enter}');
    await screen.findByText(answer.answer);
    expect(bodies[1]).toEqual({ question: 'Вопрос второго', history: [] });
    expect(stored()).not.toContain('Секрет первого');
  });

  it.each(['logout', 'login 2'])('aborts the running request on %s and drops its late answer', async (action) => {
    const pending = mockPendingAnswer();
    renderPage();
    await userEvent.click(screen.getByText('login 1'));
    await userEvent.type(field(), 'Вопрос первого{Enter}');
    await waitFor(() => expect(pending.requests).toBe(1));

    await userEvent.click(screen.getByText(action));
    await waitFor(() => expect(pending.aborted).toBe(true));
    pending.release();
    await settle();
    expect(screen.queryByText('Вопрос первого')).not.toBeInTheDocument();
    expect(screen.queryByText(answer.answer)).not.toBeInTheDocument();
    expect(stored()).toBeNull();
  });

  it('drops an answer that arrives after the history was cleared but before the page is reset', async () => {
    const pending = mockPendingAnswer();
    renderPage();
    await userEvent.type(field(), 'Вопрос{Enter}');
    await waitFor(() => expect(pending.requests).toBe(1));
    clearAssistantHistory();
    pending.release();
    await waitFor(() => expect(screen.queryByRole('status')).not.toBeInTheDocument());
    expect(screen.queryByText(answer.answer)).not.toBeInTheDocument();
    expect(stored()).toBeNull();
  });

  it('deletes the history when the server rejects the session', async () => {
    mockAnswer();
    renderPage();
    await userEvent.click(screen.getByText('login 1'));
    await userEvent.type(field(), 'Первый{Enter}');
    await screen.findByText(answer.answer);
    server.use(http.post('*/api/assistant/query', () => HttpResponse.json({ error: 'invalid token' }, { status: 401 })));
    await userEvent.type(field(), 'Второй{Enter}');
    expect(await screen.findByText('auth required')).toBeInTheDocument();
    expect(stored()).toBeNull();
    expect(screen.queryByText('Первый')).not.toBeInTheDocument();
  });
});
