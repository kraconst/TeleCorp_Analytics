import { render, screen } from '@testing-library/react';
import { expect, it } from 'vitest';
import { MetricResult } from '@/features/metrics/MetricResult';
import { ratio, sampleLabel, sampleMetric, validateQuery, type MetricQuery } from '@/features/metrics/widgets';

const query: MetricQuery = {
  from: '2026-12-01', to: '2026-12-02', formula: ratio,
  threshold: { op: 'gt', value: 0.8, min_sample: 10 },
};

it.each([
  [200, '2024-07-18', true, true],
  [201, '2024-07-19', false, true],
  [366, '2024-12-31', false, true],
  [367, '2025-01-01', false, false],
] as const)('validates %i inclusive daily dates separately for preview and history', (_, to, preview, history) => {
  const daily: MetricQuery = { ...query, group_by: 'day', from: '2024-01-01', to };
  expect(!validateQuery(daily)).toBe(preview);
  expect(!validateQuery(daily, 'history')).toBe(history);
});

it('requires a valid threshold and historical metric for an independent history check', () => {
  expect(validateQuery({ ...query, threshold: undefined }, 'history')).toMatch(/порог/);
  expect(validateQuery({ ...query, threshold: { op: 'gt', value: NaN } }, 'history')).toMatch(/значение порога/);
  expect(validateQuery({ ...query, formula: undefined, metric: 'total_chats' }, 'history')).toMatch(/текущего среза/);
});

it('keeps maximum response time comparable and blocks snapshots inside formulas', () => {
  expect(sampleLabel('max_response_time')).toBe('Количество ответов');
  expect(validateQuery({ ...query, formula: undefined, metric: 'max_response_time', compare_previous: true, group_by: 'week' })).toBeUndefined();
  for (const metric of ['total_chats', 'overdue_share']) {
    const mixed: MetricQuery = { ...query, formula: { op: 'mul', left: { metric }, right: ratio } };
    expect(validateQuery({ ...mixed, group_by: 'employee' })).toBeUndefined();
    expect(validateQuery({ ...mixed, compare_previous: true })).toMatch(/текущего среза/);
    expect(validateQuery({ ...mixed, group_by: 'day' })).toMatch(/текущего среза/);
    expect(validateQuery({ ...mixed, group_by: 'week' })).toMatch(/текущего среза/);
  }
});

it('distinguishes an empty denominator from zero percent overdue', () => {
  const view = (total: number | null) => <MetricResult
    draft={{ title: 'Доля', chart_type: 'kpi', query: { ...query, metric: 'overdue_share', formula: undefined } }}
    result={{ unit: 'percent', total, series: [] }} options={{ employee_ids: [], account_ids: [] }}
  />;
  const { rerender } = render(view(null));
  expect(screen.getByText('Нет рабочих чатов для расчёта доли.')).toBeVisible();
  rerender(view(0));
  expect(screen.getByText('0 %')).toBeVisible();
  expect(screen.getByText(/Порог > 0,8 %/)).toBeVisible();
});

it('defaults to the denominator and only uses a selected sample metric still present in the formula', () => {
  expect(sampleMetric(query)).toBe('messages_in');
  expect(sampleMetric({ ...query, threshold: { ...query.threshold!, sample_metric: 'messages_out' } })).toBe('messages_out');
  expect(sampleMetric({ ...query, threshold: { ...query.threshold!, sample_metric: 'active_chats' } })).toBe('messages_in');
  for (const min_sample of [0, -1, 1.25, 1e9 + 1]) {
    expect(validateQuery({ ...query, threshold: { ...query.threshold!, min_sample } })).toMatch(/целым числом/);
  }
  expect(validateQuery({ ...query, formula: { value: 1 } })).toMatch(/добавьте показатель/);
  expect(validateQuery(query)).toBeUndefined();
});

it('explains a short sample and excludes current-only formulas from history', () => {
  render(<MetricResult
    draft={{ title: 'Доля', chart_type: 'kpi', query: {
      ...query, formula: { op: 'div', left: { metric: 'unanswered_chats' }, right: { metric: 'messages_in' } },
    } }}
    result={{ unit: 'number', total: 1, threshold_triggered: false, insufficient_sample: true, sample_size: 9, series: [] }}
    options={{ employee_ids: [], account_ids: [] }}
  />);
  expect(screen.getByText(/недостаточно данных/)).toBeVisible();
  expect(screen.getByText('Входящие · 9 (минимум 10)')).toBeVisible();
  expect(screen.queryByRole('button', { name: 'Проверить на истории' })).not.toBeInTheDocument();
});
