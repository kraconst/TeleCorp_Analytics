import { useState } from 'react';
import { fireEvent, render, screen } from '@testing-library/react';
import { describe, expect, it } from 'vitest';
import { FormulaEditor, formatFormula, type FormulaNode } from '@/features/metrics/FormulaEditor';
import { unavailableReason } from '@/features/metrics/widgets';
import { MetricResult } from '@/features/metrics/MetricResult';

const ratio: FormulaNode = {
  op: 'div',
  left: { metric: 'messages_out' },
  right: { metric: 'messages_in' },
};

function Editor({ initial }: { initial: FormulaNode }) {
  const [value, setValue] = useState(initial);
  return <FormulaEditor value={value} onChange={setValue} />;
}

it('retains small ratios and the difference between the result and its threshold', () => {
  render(<MetricResult
    draft={{
      title: 'Доля', chart_type: 'table',
      query: { from: '2026-12-01', to: '2026-12-02', formula: ratio, group_by: 'employee', threshold: { op: 'gt', value: 0.8 } },
    }}
    result={{
      unit: 'number', total: 0.8001, threshold_triggered: true,
      operands: { messages_in: 10000, messages_out: 8001 },
      series: [{ key: '1', label: 'Иван', value: 0.0001, operands: { messages_in: 10000, messages_out: 1 } }],
    }}
    options={{ employee_ids: [], account_ids: [] }}
  />);
  expect(screen.getByText('0,8001')).toBeVisible();
  expect(screen.getByText('Порог > 0,8 · условие выполнено')).toBeVisible();
  expect(screen.getByRole('cell', { name: '0,0001' })).toBeVisible();
});

describe('FormulaEditor', () => {
  it('distinguishes missing observations, division by a calculated zero and overflow', () => {
    expect(unavailableReason(ratio, { messages_in: null, messages_out: 0 })).toBe('Нет измерений за период.');
    expect(unavailableReason({
      op: 'div', left: { value: 10 }, right: { op: 'sub', left: ratio, right: { value: 0.8 } },
    }, { messages_in: 50, messages_out: 40 })).toBe('Деление на ноль.');
    expect(unavailableReason({ op: 'mul', left: { value: 1e300 }, right: { value: 1e300 } }))
      .toBe('Результат выходит за допустимый диапазон.');
  });

  it('formats nested binary operations without losing parentheses or units', () => {
    expect(formatFormula({
      op: 'sub',
      left: { metric: 'avg_response_time' },
      right: { op: 'mul', left: ratio, right: { value: -1.25 } },
    })).toBe('Среднее время ответа (с) − ((Исходящие ÷ Входящие) × (-1,25))');
  });

  it('wraps a ratio, edits decimal constants and collapses the new operation', () => {
    render(<Editor initial={ratio} />);
    expect(screen.getByText('Исходящие ÷ Входящие')).toBeVisible();
    fireEvent.click(screen.getByRole('button', { name: 'Добавить операцию 1' }));
    fireEvent.change(screen.getByLabelText('Действие 1'), { target: { value: 'mul' } });
    const number = screen.getByLabelText('Число 1.2');
    fireEvent.change(number, { target: { value: '-1,5' } });
    expect(screen.getByText('(Исходящие ÷ Входящие) × (-1,5)')).toBeVisible();
    fireEvent.change(number, { target: { value: '1e999' } });
    expect(number).toBeInvalid();
    fireEvent.blur(number);
    expect(number).toHaveValue('1e999');
    expect(screen.getByText('(Исходящие ÷ Входящие) × …')).toBeVisible();
    fireEvent.click(screen.getByRole('button', { name: 'Удалить операцию 1, оставить левую часть' }));
    expect(screen.getByText('Исходящие ÷ Входящие')).toBeVisible();
  });

  it('updates a single branch and keeps zero as a valid operand', () => {
    render(<Editor initial={ratio} />);
    fireEvent.click(screen.getByRole('button', { name: 'Добавить операцию 1.2' }));
    fireEvent.change(screen.getByLabelText('Показатель 1.2.1'), { target: { value: 'new_contacts' } });
    fireEvent.change(screen.getByLabelText('Число 1.2.2'), { target: { value: '0' } });
    expect(screen.getByText('Исходящие ÷ (Новые контакты + 0)')).toBeVisible();
  });

  it('enforces server depth and size constraints when adding operations', () => {
    let deep: FormulaNode = { value: 1 };
    for (let i = 0; i < 7; i++) deep = { op: 'add', left: deep, right: { value: 1 } };
    const { unmount } = render(<Editor initial={deep} />);
    expect(screen.getByLabelText('Добавить операцию 1')).toBeDisabled();
    expect(screen.getByLabelText('Добавить операцию 1.1.1.1.1.1.1.1')).toBeDisabled();
    expect(screen.getByLabelText('Добавить операцию 1.2')).toBeEnabled();
    unmount();
    let full: FormulaNode = { metric: 'active_chats' };
    for (let i = 0; i < 4; i++) full = { op: 'add', left: full, right: full };
    render(<Editor initial={full} />);
    for (const add of screen.getAllByLabelText(/^Добавить операцию /)) expect(add).toBeDisabled();
  });
});
