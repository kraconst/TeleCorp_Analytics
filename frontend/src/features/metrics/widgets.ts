import { apiRequest, withCompany } from '@/api/client';
import { getDateRange } from '@/lib/formatters';
import type { FormulaNode } from './FormulaEditor';

export const metrics: Record<string, string> = {
  messages_in: 'Входящие',
  messages_out: 'Исходящие',
  total_messages: 'Всего сообщений',
  active_chats: 'Активные чаты',
  new_contacts: 'Новые контакты',
  avg_response_time: 'Среднее время ответа',
  unanswered_chats: 'Чаты без ответа сейчас',
};

export const charts = { kpi: 'Карточка', table: 'Таблица', bar: 'Столбцы', line: 'Линия' };
export const operators = { gt: '>', gte: '≥', lt: '<', lte: '≤' };
export interface MetricQuery {
  from: string;
  to: string;
  group_by?: 'employee' | 'none';
  metric?: string;
  formula?: FormulaNode;
  filters?: { account_ids?: number[]; employee_ids?: number[] };
  threshold?: { op: keyof typeof operators; value: number };
}
export interface Draft {
  title: string;
  chart_type: keyof typeof charts;
  query: MetricQuery;
}
export type Widget = Draft & { id: number; position: number };
type Operands = Record<string, number | null>;

// Diagnose missing results only. Displayed totals always come from the server.
export function unavailableReason(formula?: FormulaNode, operands?: Operands): string {
  const missing = 'Нет измерений за период.';
  const overflow = 'Результат выходит за допустимый диапазон.';
  function inspect(node: FormulaNode): number | string {
    if ('value' in node) return node.value;
    if ('metric' in node) return operands?.[node.metric] ?? missing;
    const a = inspect(node.left);
    const b = inspect(node.right);
    if (typeof a === 'string') return a;
    if (typeof b === 'string') return b;
    if (node.op === 'div' && b === 0) return 'Деление на ноль.';
    const result = node.op === 'div' ? a / b : node.op === 'mul' ? a * b : node.op === 'add' ? a + b : a - b;
    return Number.isFinite(result) ? result : overflow;
  }
  if (!formula) return missing;
  const reason = inspect(formula);
  return typeof reason === 'string' ? reason : 'Нет результата.';
}
export interface Preview {
  total: number | null;
  unit: string;
  series: { key: string; label: string; value: number | null; operands?: Operands }[];
  operands?: Operands;
  threshold_triggered?: boolean;
}

const base = '/analytics/metrics/widgets';
export const widgetsKey = (company: number) => ['metrics-widgets', company] as const;

export const listWidgets = (company: number, signal: AbortSignal) =>
  apiRequest<Widget[]>(withCompany(base, company), { signal });

export const saveWidget = (company: number, draft: Draft, id?: number) =>
  apiRequest<Widget>(withCompany(id ? base + '/' + id : base, company), {
    method: id ? 'PATCH' : 'POST',
    body: { title: draft.title.trim(), chart_type: draft.chart_type, query: draft.query },
  });

export const removeWidget = (company: number, id: number) =>
  apiRequest<void>(withCompany(base + '/' + id, company), { method: 'DELETE' });

export const calculate = (company: number, query: MetricQuery, signal: AbortSignal) =>
  apiRequest<Preview>(withCompany('/analytics/metrics/query', company), { method: 'POST', body: query, signal });

export const ratio: FormulaNode = { op: 'div', left: { metric: 'messages_out' }, right: { metric: 'messages_in' } };

export function templates(): Draft[] {
  const days = getDateRange(30);
  return [
    { title: 'Среднее время ответа', chart_type: 'kpi', query: { ...days, metric: 'avg_response_time' } },
    { title: 'Входящие и исходящие по сотрудникам', chart_type: 'table', query: {
      ...days, group_by: 'employee', formula: { op: 'add', left: { metric: 'messages_in' }, right: { metric: 'messages_out' } },
    } },
    { title: 'Чаты без ответа сейчас', chart_type: 'kpi', query: { ...days, metric: 'unanswered_chats' } },
    { title: 'Соотношение исходящих и входящих', chart_type: 'kpi', query: { ...days, formula: ratio } },
  ];
}

export function validateQuery(query: MetricQuery): string | undefined {
  const days = (Date.parse(query.to) - Date.parse(query.from)) / 86_400_000;
  if (!Number.isFinite(days) || days < 0 || days >= 366) return 'Выберите период от 1 до 366 дней.';
  if (query.threshold && !Number.isFinite(query.threshold.value)) return 'Введите значение порога.';
  if (query.formula) {
    let count = 0;
    function valid(node: FormulaNode, depth = 1): boolean {
      if (++count > 31 || depth > 8) return false;
      if ('op' in node) return valid(node.left, depth + 1) && valid(node.right, depth + 1);
      return 'value' in node ? Number.isFinite(node.value) : Boolean(metrics[node.metric]);
    }
    if (!valid(query.formula)) return 'Проверьте числа в формуле. Допустимо до 8 уровней и 31 элемента.';
  }
}
