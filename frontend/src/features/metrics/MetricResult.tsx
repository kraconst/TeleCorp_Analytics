import { Download } from 'lucide-react';
import { Bar, CartesianGrid, ComposedChart, Line, ResponsiveContainer, Tooltip, XAxis, YAxis } from 'recharts';
import { Button } from '@/components/ui/Button';
import { downloadCsv } from '@/lib/csv';
import { formatDuration } from '@/lib/formatters';
import { formatFormula } from './FormulaEditor';
import { metrics, operators, unavailableReason, type Draft, type Preview } from './widgets';

const formatNumber = new Intl.NumberFormat('ru-RU', { maximumSignificantDigits: 15 }).format;

export interface FilterOptions {
  account_ids: { id: number; label: string }[];
  employee_ids: { id: number; label: string }[];
}

export function MetricResult({ draft, result, options }: { draft: Draft; result: Preview; options: FilterOptions }) {
  const { query, chart_type: chart } = draft;
  const { total, unit, series, operands, threshold_triggered: triggered } = result;
  const grouped = query.group_by === 'employee';
  const keys = Object.keys(operands ?? {});
  const headline = query.formula ? formatFormula(query.formula) : metrics[query.metric ?? ''];
  const dates = query.metric === 'unanswered_chats' ? 'Текущий срез' : [query.from, query.to].map((d) => d.split('-').reverse().join('.')).join(' — ');
  const value = (n: number | null) => n === null ? '—' : unit === 'seconds' ? formatDuration(n) : formatNumber(n);
  const caption = (key: string) => metrics[key] + (key === 'avg_response_time' ? ' (с)' : '');
  const filters = (['employee_ids', 'account_ids'] as const).flatMap((key) =>
    query.filters?.[key]?.map((id) => options[key].find((item) => item.id === id)?.label ?? '#' + id) ?? [],
  );
  const exportCsv = () => downloadCsv(
    'metrics-' + query.from + '-' + query.to + '.csv',
    ['Название', 'Период', 'Фильтры', 'ID сотрудника', 'Сотрудник', ...keys.map(caption), headline + (unit === 'seconds' ? ' (с)' : '')],
    [...series, { key: '', label: 'Итого', value: total, operands }].map((row) => [
      draft.title, dates, filters.join(', '), row.key, row.label, ...keys.map((key) => row.operands?.[key]), row.value,
    ]),
  );
  return (
    <div className="min-w-0 space-y-3 text-sm [overflow-wrap:anywhere]">
      <div className="flex flex-wrap items-center justify-between gap-1">
        <span className="text-xs text-stone-500">{dates}</span>
        <Button size="sm" variant="ghost" onClick={exportCsv}><Download className="size-3.5" /> CSV</Button>
      </div>
      {filters.length > 0 && <p className="text-xs text-stone-500">{filters.join(' · ')}</p>}
      <div>
        <p className="text-stone-600">{headline}</p>
        <strong className="font-display text-3xl font-medium tabular-nums text-stone-950">{value(total)}</strong>
        {total === null && <p className="text-xs text-stone-500">{unavailableReason(query.formula, operands)}</p>}
      </div>
      {keys.length > 0 && (
        <div className="flex flex-wrap gap-2">
          {keys.map((key) => <span key={key} className="rounded-md bg-stone-100 px-2 py-1 text-xs text-stone-700">
            {caption(key)} · {operands?.[key] == null ? '—' : formatNumber(operands[key])}
          </span>)}
        </div>
      )}
      {query.threshold && (
        <p className={triggered ? 'text-xs font-medium text-amber-800' : 'text-xs text-stone-600'}>
          Порог {operators[query.threshold.op]} {formatNumber(query.threshold.value)}{unit === 'seconds' && ' с'} · {total === null ? 'нет результата' : triggered ? 'условие выполнено' : 'условие не выполнено'}
        </p>
      )}
      {grouped && (!series.length ? <p className="text-xs text-stone-500">Нет назначений за период</p> : (
        <>
          {(chart === 'bar' || chart === 'line') && (
            <div className="h-48 min-w-0">
              <ResponsiveContainer width="100%" height="100%">
                <ComposedChart data={series} margin={{ left: -12, right: 16, top: 6 }}>
                  <CartesianGrid vertical={false} stroke="#e7e5e4" />
                  <XAxis dataKey="label" tick={{ fontSize: 10 }} tickFormatter={(label: string) => label.length > 13 ? label.slice(0, 12) + '…' : label} />
                  <YAxis tick={{ fontSize: 11 }} />
                  <Tooltip contentStyle={{ fontSize: 12 }} />
                  {chart === 'bar'
                    ? <Bar dataKey="value" name={unit === 'seconds' ? 'Секунды' : 'Значение'} fill="#2563eb" radius={[4, 4, 0, 0]} />
                    : <Line dataKey="value" name={unit === 'seconds' ? 'Секунды' : 'Значение'} stroke="#2563eb" strokeWidth={2} />}
                </ComposedChart>
              </ResponsiveContainer>
            </div>
          )}
          <div className="max-h-64 overflow-auto rounded-lg border border-stone-200">
            <table className="w-full text-right text-xs tabular-nums">
              <thead className="sticky top-0 bg-stone-50 text-stone-600">
                <tr><th className="p-2 text-left">Сотрудник</th>{keys.map((key) => <th key={key} className="p-2">{caption(key)}</th>)}<th className="p-2">Значение</th></tr>
              </thead>
              <tbody>{series.map((row) => (
                <tr key={row.key} className="border-t border-stone-100">
                  <td className="min-w-24 p-2 text-left">{row.label}</td>
                  {keys.map((key) => <td key={key} className="p-2">{row.operands?.[key] == null ? '—' : formatNumber(row.operands[key])}</td>)}
                  <td className="min-w-20 p-2 font-medium">{row.value === null ? unavailableReason(query.formula, row.operands) : value(row.value)}</td>
                </tr>
              ))}</tbody>
            </table>
          </div>
        </>
      ))}
    </div>
  );
}
