import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { http, HttpResponse } from 'msw';
import { expect, it, vi } from 'vitest';
import { ChatTagEditor } from '@/features/chats/ChatTags';
import { MetricsBuilderPage } from '@/features/metrics/MetricsBuilderPage';
import { templates, widgetsKey } from '@/features/metrics/widgets';
import { server } from './server';

vi.mock('@/context/DevSessionContext', () => ({
  useDevSession: () => ({ authUser: null, session: { companyId: 1 } }),
}));
vi.mock('@/components/feedback/ToastProvider', () => ({ useToast: () => ({ showToast: vi.fn() }) }));

it('invalidates widget and assignment results only for the company confirming the personal tag', async () => {
  const client = new QueryClient();
  const keys = ['widget', 'assignments'].map((kind) => ['analytics', kind, 1, {}]);
  const other = ['analytics', 'widget', 2, {}];
  for (const key of [...keys, other]) client.setQueryData(key, {});
  server.use(http.put('*/api/chats/7/tags/3', () => HttpResponse.json({ status: 'attached' })));
  render(<QueryClientProvider client={client}>
    <ChatTagEditor companyId={1} chatId={7} assigned={[{
      id: 3, company_id: 1, name: 'Личный чат', slug: 'личный-чат', color: 'blue', created_at: '', state: 'suggested',
    }]} />
  </QueryClientProvider>);
  fireEvent.click(screen.getByRole('button', { name: /Подтвердить тег/ }));
  await waitFor(() => {
    for (const key of keys) expect(client.getQueryState(key)?.isInvalidated).toBe(true);
  });
  expect(client.getQueryState(other)?.isInvalidated).toBe(false);
});

it('recalculates fresh cached widgets on opening and withholds CSV until the response arrives', async () => {
  const client = new QueryClient({ defaultOptions: { queries: { staleTime: 15_000 } } });
  const draft = templates().find(({ query }) => query.metric === 'unanswered_chats')!;
  expect(draft.title).toMatch(/превышен порог/);
  client.setQueryData(widgetsKey(1), [{ ...draft, id: 1 }]);
  for (const key of ['accounts', 'employees', 'tags']) client.setQueryData([key, 1], []);
  const cached = { total: 73, series: [], unit: 'count' };
  client.setQueryData(['analytics', 'widget', 1, draft.query], cached);
  let release!: () => void;
  const response = new Promise<void>((resolve) => { release = resolve; });
  server.use(http.post('*/api/analytics/metrics/query', async () => {
    await response;
    return HttpResponse.json({ ...cached, total: 19 });
  }));
  render(<QueryClientProvider client={client}><MetricsBuilderPage /></QueryClientProvider>);
  expect(screen.queryByText('73')).toBeNull();
  expect(screen.queryByRole('button', { name: 'CSV' })).toBeNull();
  release();
  expect(await screen.findByText('19')).toBeVisible();
  expect(screen.getByRole('button', { name: 'CSV' })).toBeEnabled();
  fireEvent.click(screen.getByRole('button', { name: 'Изменить' }));
  expect(await screen.findByText(/время ожидания ответа превысило порог компании/)).toBeVisible();
});
