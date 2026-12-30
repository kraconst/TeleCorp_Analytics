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
  max_response_time: 'Максимальное время ответа',
  total_chats: 'Всего чатов сейчас',
  overdue_share: 'Доля просроченных чатов',
  unanswered_chats: 'Чаты без ответа сейчас (превышен порог ожидания)',
  alerts_count: 'Количество алертов',
};

export const groups = {
  none: 'Без группировки',
  day: 'По дням',
  week: 'По неделям',
  employee: 'По сотрудникам',
  account: 'По аккаунтам',
  status: 'По статусам',
  tag: 'По тегам',
  alert_type: 'По типам алертов',
};
export const groupNotes: Partial<Record<keyof typeof groups, string>> = {
  employee: 'Вклад сотрудников считается по времени назначения аккаунта.',
  week: 'Неделя начинается в понедельник. Учитываем только дни внутри периода.',
  status: 'Используется текущий статус чата, в том числе для прошлых периодов.',
  tag: 'Используются текущие теги. Чат с несколькими тегами входит в несколько строк, в общем итоге он учитывается один раз.',
};

export const charts = { kpi: 'Карточка', table: 'Таблица', bar: 'Столбцы', line: 'Линия' };
export const operators = { gt: '>', gte: '≥', lt: '<', lte: '≤' };
export interface MetricQuery {
  from: string;
  to: string;
  group_by?: keyof typeof groups;
  compare_previous?: boolean;
  metric?: string;
  formula?: FormulaNode;
  filters?: { account_ids?: number[]; employee_ids?: number[]; statuses?: string[]; tag_ids?: number[]; alert_types?: string[] };
  threshold?: { op: keyof typeof operators; value: number; min_sample?: number; sample_metric?: string; notify?: boolean };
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
  sample_size?: number;
  insufficient_sample?: boolean;
  comparison?: {
    from: string;
    to: string;
    total: number | null;
    delta: number | null;
    percent: number | null;
    operands?: Operands;
    series: Preview['series'];
  };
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
    { title: metrics.unanswered_chats, chart_type: 'kpi', query: { ...days, metric: 'unanswered_chats' } },
    { title: 'Соотношение исходящих и входящих', chart_type: 'kpi', query: { ...days, formula: ratio } },
  ];
}

export function queryMetrics(query: MetricQuery) {
  const keys = new Set<string>();
  function visit(node: FormulaNode) {
    if ('metric' in node) keys.add(node.metric);
    if ('op' in node) {
      visit(node.left);
      visit(node.right);
    }
  }
  if (query.formula) visit(query.formula);
  if (query.metric) keys.add(query.metric);
  return keys;
}

export function sampleMetric(query: MetricQuery): string | undefined {
  const formula = query.formula;
  if (!formula) return query.metric;
  const keys = queryMetrics(query);
  const chosen = query.threshold?.sample_metric;
  if (chosen && keys.has(chosen)) return chosen;
  if ('op' in formula && formula.op === 'div' && 'metric' in formula.right) return formula.right.metric;
  return keys.values().next().value;
}

export const isResponseTime = (key?: string) => key === 'avg_response_time' || key === 'max_response_time';
export const isSnapshot = (key: string) => ['unanswered_chats', 'total_chats', 'overdue_share'].includes(key);
export const hasSnapshot = (query: MetricQuery) => [...queryMetrics(query)].some(isSnapshot);
export const unitSuffix = (unit: string) => unit === 'seconds' ? ' с' : unit === 'percent' ? ' %' : '';
export const metricCaption = (key: string) =>
  metrics[key] + (isResponseTime(key) ? ' (с)' : key === 'overdue_share' ? ' (%)' : '');
export const sampleLabel = (key: string) => isResponseTime(key) ? 'Количество ответов'
  : key === 'overdue_share' ? 'Рабочие чаты' : metrics[key];

export function validateQuery(query: MetricQuery, mode: 'preview' | 'history' = 'preview'): string | undefined {
  if (mode === 'history') {
    if (!query.threshold) return 'Укажите порог для проверки на истории.';
    if (hasSnapshot(query)) return 'Для текущего среза нет истории по дням.';
  }
  if (Object.values(query.filters ?? {}).some((values) => values && values.length > 200)) {
    return 'В одной группе фильтров можно выбрать до 200 значений.';
  }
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
  const keys = queryMetrics(query);
  const min = query.threshold?.min_sample;
  if (min !== undefined) {
    if (!Number.isInteger(min) || min < 1 || min > 1e9) return 'Минимальная выборка должна быть целым числом от 1 до 1 000 000 000.';
    if (!keys.size) return 'Для минимальной выборки добавьте показатель в формулу или очистите поле выборки.';
  }
  const group = query.group_by ?? 'none';
  if (hasSnapshot(query) && (query.compare_previous || group === 'day' || group === 'week')) {
    return 'Для текущего среза недоступны сравнение и группировка по дням или неделям.';
  }
  if (keys.has('alerts_count')) {
    if (keys.size > 1) return 'Количество алертов нельзя объединять с другими показателями в одной формуле.';
    if (group !== 'none' && group !== 'alert_type') return 'Для алертов доступна только группировка по типам алертов или расчёт без группировки.';
  } else if (group === 'alert_type') {
    return 'Для группировки по типам алертов выберите показатель «Количество алертов».';
  }
  if (mode === 'preview' && group === 'day' && days >= 200) {
    return 'В предпросмотре доступно до 200 дней. Для сохранения сократите период или выберите группировку по неделям.';
  }
}
