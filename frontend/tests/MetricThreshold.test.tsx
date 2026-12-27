import { render, screen } from '@testing-library/react';
import { expect, it } from 'vitest';
import { MetricResult } from '@/features/metrics/MetricResult';
import { ratio, sampleMetric, validateQuery, type MetricQuery } from '@/features/metrics/widgets';

const query: MetricQuery = {
  from: '2026-12-01', to: '2026-12-02', formula: ratio,
  threshold: { op: 'gt', value: 0.8, min_sample: 10 },
};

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
