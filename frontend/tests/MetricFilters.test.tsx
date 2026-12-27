import { fireEvent, render, screen } from '@testing-library/react';
import { expect, it, vi } from 'vitest';
import { MetricResult } from '@/features/metrics/MetricResult';
import { validateQuery } from '@/features/metrics/widgets';
import { downloadCsv } from '@/lib/csv';

vi.mock('@/lib/csv', () => ({ downloadCsv: vi.fn() }));

const period = { from: '2026-12-01', to: '2026-12-07' };

it('retains missing filters and exports labels and alert dates for current overdue chats', () => {
  const filters = { tag_ids: [3, 6], statuses: ['new_lead'], alert_types: ['custom'] };
  render(<MetricResult
    draft={{ title: 'Без ответа', chart_type: 'kpi', query: { ...period, metric: 'unanswered_chats', filters } }}
    result={{ unit: 'count', total: 0, series: [] }}
    options={{ employee_ids: [], account_ids: [], tag_ids: [{ id: 3, label: 'Заказ' }] }}
  />);
  expect(screen.getByText(/Недоступный тег №6/)).toHaveTextContent('Теги · Заказ, Недоступный тег №6');
  fireEvent.click(screen.getByRole('button', { name: 'CSV' }));
  const [, , rows] = vi.mocked(downloadCsv).mock.calls[0];
  expect(rows[0][1]).toContain('01.12.2026 — 07.12.2026');
  expect(rows[0][2]).toBe('Статусы · Новый лид, Теги · Заказ, Недоступный тег №6, Типы алертов · Кастомный');
});

it('limits each filter list independently', () => {
  const tag_ids = Array.from({ length: 200 }, (_, index) => index + 1);
  const query = { ...period, metric: 'messages_in', filters: { tag_ids, account_ids: [1] } };
  expect(validateQuery(query)).toBeUndefined();
  expect(validateQuery({ ...query, filters: { tag_ids: [...tag_ids, 201] } })).toMatch(/200/);
});
