import { alertTypeConfig, chatStatusConfig, getStatusMeta } from '@/lib/statusConfig';
import { isSnapshot, queryMetrics, type MetricQuery, type Preview } from './widgets';

export const headings = {
  none: 'Группа', day: 'День', week: 'Неделя', employee: 'Сотрудник',
  account: 'Аккаунт', status: 'Статус', tag: 'Тег', alert_type: 'Тип алерта',
};

type Period = Pick<MetricQuery, 'from' | 'to'>;
type Point = Preview['series'][number];
const date = (iso: string) => iso.split('-').reverse().join('.');
const day = 86_400_000;
export const dateRange = (period: Period) => date(period.from) + ' — ' + date(period.to);

export function metricPeriod(query: MetricQuery) {
  const keys = [...queryMetrics(query)];
  if (!keys.some(isSnapshot)) return dateRange(query);
  if (!keys.every(isSnapshot)) return 'Текущий срез и период ' + dateRange(query);
  return 'Текущий срез' + (query.filters?.alert_types?.length ? ' · Алерты за ' + dateRange(query) : '');
}

function groupLabel(group: MetricQuery['group_by'], point: Point, period: Period) {
  const { key, label } = point;
  if (group === 'status') return getStatusMeta(chatStatusConfig, key, label).label;
  if (group === 'alert_type') return getStatusMeta(alertTypeConfig, key, label).label;
  if (group === 'day') return date(key);
  if (group === 'week') {
    const end = new Date(Date.parse(key) + 6 * day).toISOString().slice(0, 10);
    return dateRange({ from: key < period.from ? period.from : key, to: end > period.to ? period.to : end });
  }
  return label;
}

export function periodRows(query: MetricQuery, result: Preview) {
  const { group_by: group } = query;
  const previous = result.comparison;
  const calendar = group === 'day' || group === 'week';
  // Compare calendar dates by their distance from the start, independent of missing rows and DST.
  const index = (point: Point, period: Period) =>
    calendar ? Date.parse(point.key) - Date.parse(period.from) : point.key;
  const current = result.series.map((p) => ({ ...p, label: groupLabel(group, p, query) }));
  const prior = previous?.series.map((p) => ({ ...p, label: groupLabel(group, p, previous) })) ?? [];
  const unmatched = new Map(prior.map((p) => [index(p, previous ?? query), p]));
  const rows = current.map((point) => {
    const key = index(point, query);
    const priorPoint = unmatched.get(key);
    unmatched.delete(key);
    return { ...point, priorPoint, previous: priorPoint?.value ?? null, previousLabel: calendar ? priorPoint?.label : undefined, priorOnly: false };
  });
  for (const point of unmatched.values()) {
    rows.push({ key: 'previous-' + point.key, label: point.label, value: null, priorPoint: point, previous: point.value,
      previousLabel: calendar ? point.label : undefined, priorOnly: true });
  }
  // When the range length is not a multiple of seven, the boundaries differ.
  // Keep both sequences in chronological order instead of pairing partial weeks.
  if (group === 'week' && unmatched.size) rows.sort((a, b) => Number(b.priorOnly) - Number(a.priorOnly));
  return { current, prior, rows };
}
