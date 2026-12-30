import { fireEvent, render, screen } from '@testing-library/react';
import { expect, it, vi } from 'vitest';
import { MetricResult } from '@/features/metrics/MetricResult';
import { ratio, type Preview } from '@/features/metrics/widgets';
import { downloadCsv } from '@/lib/csv';

vi.mock('@/lib/csv', () => ({ downloadCsv: vi.fn() }));

function renderComparison() {
  const measured = { messages_out: 4, messages_in: 2 };
  const zero = { messages_out: 7, messages_in: 0 };
  const result: Preview = {
    unit: 'number', total: 2, operands: measured,
    series: ['А', 'Б', 'В'].map((label) => ({ key: label, label, value: 2, operands: measured })),
    comparison: {
      from: '2026-12-01', to: '2026-12-07', total: null, operands: zero, delta: null, percent: null,
      series: [
        { key: 'В', label: 'В', value: null, operands: { messages_out: null, messages_in: 0 } },
        { key: 'А', label: 'А', value: null, operands: zero },
        { key: 'Г', label: 'Г', value: 0, operands: { messages_out: 0, messages_in: 1 } },
      ],
    },
  };
  render(<MetricResult
    draft={{ title: 'Доля', chart_type: 'table', query: {
      from: '2026-12-08', to: '2026-12-14', formula: ratio, group_by: 'tag', compare_previous: true,
    } }}
    result={result}
    options={{ employee_ids: [], account_ids: [] }}
  />);
}

it('matches previous groups by key and distinguishes missing rows, missing measurements and zero divisors', () => {
  renderComparison();
  const rows = screen.getAllByRole('row').slice(1);
  expect(rows[0].lastElementChild).toHaveTextContent('Деление на ноль.');
  expect(rows[1].lastElementChild).toHaveTextContent('Нет строки');
  expect(rows[2].lastElementChild).toHaveTextContent('Нет измерений за период.');
  expect(rows[3]).toHaveTextContent('Нет строки');
  expect(rows[3].lastElementChild).toHaveTextContent(/^0$/);
  expect(screen.getAllByText('Деление на ноль.')).toHaveLength(2);
});

it('exports previous operands for each group and total and explains absent values in CSV', () => {
  renderComparison();
  fireEvent.click(screen.getByRole('button', { name: 'CSV' }));
  const [, headers, rows] = vi.mocked(downloadCsv).mock.calls[0];
  expect(headers.slice(5, 7)).toEqual(['Исходящие', 'Входящие']);
  const prior = rows.filter((row) => row[1] === '01.12.2026 — 07.12.2026');
  expect(prior.find((row) => row[4] === 'Итого')?.slice(5, 9)).toEqual([7, 0, null, 'Деление на ноль.']);
  expect(prior.find((row) => row[4] === 'А')?.slice(5, 9)).toEqual([7, 0, null, 'Деление на ноль.']);
  expect(prior.find((row) => row[4] === 'В')?.[8]).toBe('Нет измерений за период.');
  expect(prior.find((row) => row[4] === 'Г')?.[9]).toBe('Нет строки в выбранном периоде.');
  expect(rows.find((row) => row[4] === 'Б')?.[9]).toBe('Нет строки в предыдущем периоде.');
});
