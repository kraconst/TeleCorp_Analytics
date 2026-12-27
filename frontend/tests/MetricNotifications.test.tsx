import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { expect, it, vi } from 'vitest';
import { apiRequest } from '@/api/client';
import { MetricNotifications } from '@/features/metrics/MetricNotifications';

vi.mock('@/api/client', async (original) => ({
  ...await original<typeof import('@/api/client')>(), apiRequest: vi.fn(),
}));

const notification = {
  id: 20, widget_id: 4, title: 'Скорость ответа', day: '2026-01-03', unit: 'seconds',
  value: 92, op: 'gt', threshold: 90, sample_size: 5, created_at: '2026-01-03T17:00:00Z',
};

it('pages through incidents and marks only through the newest observed notification', async () => {
  const path = '/analytics/metrics/notifications';
  let read = false;
  vi.mocked(apiRequest).mockImplementation(async (url) => {
    if (url === path + '/read?company_id=8') {
      read = true;
      return;
    }
    if (url === path + '?company_id=8&before_id=20') {
      return { items: [{ ...notification, id: 19, title: 'Вчера', read: true, resolved_at: '2026-01-03T17:40:00Z' }], unread: +!read };
    }
    if (url === path + '?company_id=8') {
      return { items: [{ ...notification, read }], unread: +!read, next_before_id: 20 };
    }
    throw new Error(url);
  });
  const client = new QueryClient();
  render(<QueryClientProvider client={client}>
    <MetricNotifications company={8} owner={4} timeZone="Europe/Moscow" />
  </QueryClientProvider>);
  const bell = screen.getByRole('button', { name: 'Уведомления по метрикам' });
  await waitFor(() => expect(bell).toHaveTextContent('Непрочитанных 1'));
  fireEvent.click(bell);
  expect(await screen.findByText('Скорость ответа')).toBeVisible();
  expect(screen.getByText('Активно')).toBeVisible();
  expect(screen.getByText('За 03.01.2026 · 92 с')).toBeVisible();
  expect(screen.getByText('Порог > 90 с · Выборка 5')).toBeVisible();
  fireEvent.click(screen.getByRole('button', { name: 'Ранее' }));
  expect(await screen.findByText('Вчера')).toBeVisible();
  expect(screen.getByText(/Закрыто/)).toHaveTextContent('20:40');
  fireEvent.click(screen.getByRole('button', { name: 'Отметить все как прочитанные' }));
  await waitFor(() => expect(screen.queryByText('Не прочитано')).not.toBeInTheDocument());
  expect(apiRequest).toHaveBeenCalledWith(path + '/read?company_id=8', { method: 'POST', body: { through_id: 20 } });
  expect(bell).not.toHaveTextContent('Непрочитанных');
  expect(screen.getByText('Скорость ответа')).toBeVisible();
});
