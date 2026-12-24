import { http, HttpResponse } from 'msw';
import { describe, expect, it, vi } from 'vitest';
import { queryAssistant } from '@/api/assistant';
import { setAuthToken } from '@/api/client';
import type { AssistantAnswer, AssistantQueryRequest } from '@/types/api';
import { server } from './server';

const answer: AssistantAnswer = {
  answer: 'Нашёл один чат',
  chats: [{ id: 42, contact_name: 'Марина', status: 'unhappy', reason: 'Просила скидку', url: '/chats?view=split&chat_id=42' }],
  tools_used: ['search_messages'],
  degraded: false,
  history_truncated: false,
};

describe('assistant API contract', () => {
  it('posts the question and history for the company and returns the answer', async () => {
    setAuthToken('manager-token');
    const query: AssistantQueryRequest = {
      question: 'Где просили скидку?',
      history: [{ role: 'user', content: 'Привет' }, { role: 'assistant', content: 'Здравствуйте' }],
    };
    server.use(
      http.post('*/api/assistant/query', async ({ request }) => {
        expect(new URL(request.url).search).toBe('?company_id=5');
        expect(request.headers.get('authorization')).toBe('Bearer manager-token');
        expect(await request.json()).toEqual(query);
        return HttpResponse.json(answer);
      }),
    );
    await expect(queryAssistant(5, query)).resolves.toEqual(answer);
  });

  it('waits longer than the maximum ASSISTANT_TIMEOUT of 5 minutes', async () => {
    const setTimeoutSpy = vi.spyOn(window, 'setTimeout');
    server.use(http.post('*/api/assistant/query', () => HttpResponse.json(answer)));
    await queryAssistant(1, { question: 'Вопрос' });
    const delays = setTimeoutSpy.mock.calls.map(([, delay]) => delay);
    expect(delays).toContain(315_000);
    expect(delays).not.toContain(15_000);
  });

  it('keeps the HTTP status of errors and reports a cancelled request with status 0', async () => {
    server.use(http.post('*/api/assistant/query', () => HttpResponse.json({ error: 'AI assistant is not configured' }, { status: 503 })));
    await expect(queryAssistant(1, { question: 'Вопрос' })).rejects.toMatchObject({ status: 503, isTimeout: false });

    const controller = new AbortController();
    const cancelled = queryAssistant(1, { question: 'Вопрос' }, controller.signal);
    controller.abort();
    await expect(cancelled).rejects.toMatchObject({ status: 0 });
  });
});
