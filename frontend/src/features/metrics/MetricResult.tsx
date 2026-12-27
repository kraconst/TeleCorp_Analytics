import { useState } from 'react';
import { Download, MessagesSquare, Users } from 'lucide-react';
import { Bar, CartesianGrid, ComposedChart, Line, ResponsiveContainer, Tooltip, XAxis, YAxis } from 'recharts';
import { Button } from '@/components/ui/Button';
import { downloadCsv } from '@/lib/csv';
import { formatDuration } from '@/lib/formatters';
import { formatFormula } from './FormulaEditor';
import { filterGroups, type FilterOptions } from './filters';
import { MetricChats, type Detail } from './MetricChats';
import { dateRange, headings, metricPeriod, periodRows } from './periods';
import { groupNotes, hasSnapshot, isResponseTime, metricCaption, metrics, operators, sampleLabel, sampleMetric, unitSuffix, unavailableReason, type Draft, type Preview } from './widgets';
import { ThresholdHistory } from './ThresholdHistory';

const formatNumber = new Intl.NumberFormat('ru-RU', { maximumSignificantDigits: 15 }).format;
const signed = new Intl.NumberFormat('ru-RU', { maximumSignificantDigits: 8, signDisplay: 'exceptZero' }).format;
const percent = new Intl.NumberFormat('ru-RU', { maximumFractionDigits: 2, signDisplay: 'exceptZero' }).format;
const share = new Intl.NumberFormat('ru-RU', { maximumFractionDigits: 2 }).format;

export type { FilterOptions } from './filters';

export function MetricResult({ draft, result, options }: { draft: Draft; result: Preview; options: FilterOptions }) {
  const { query, chart_type: chart } = draft;
  const { total, unit, comparison, operands, threshold_triggered: triggered } = result;
  const group = query.group_by ?? 'none';
  const [detail, setDetail] = useState<Detail>();
  const [history, setHistory] = useState(false);
  const { current, prior, rows } = periodRows(query, result);
  const heading = headings[group];
  const keys = Object.keys({ ...operands, ...comparison?.operands });
  const headline = query.formula ? formatFormula(query.formula) : metrics[query.metric ?? ''];
  const dates = metricPeriod(query);
  const suffix = unitSuffix(unit);
  const unitLabel = suffix ? ' (' + suffix.trim() + ')' : '';
  const value = (n: number | null) => n === null ? '—' : unit === 'seconds' ? formatDuration(n) : unit === 'percent' ? share(n) + suffix : formatNumber(n);
  const missing = (values?: Preview['operands']) => query.metric === 'overdue_share'
    ? 'Нет рабочих чатов для расчёта доли.' : unavailableReason(query.formula, values);
  const filters = filterGroups(options, query.filters).filter(({ selected }) => selected.length)
    .map(({ title, selected, choices }) => title + ' · ' + selected.map((id) => choices.get(id)).join(', '));
  function open(previous: boolean, point?: Detail['group'], employees = false) {
    const { from, to } = previous && comparison ? comparison : query;
    setDetail({
      query: { ...query, from, to, compare_previous: false, group_by: employees ? 'employee' : group },
      group: point, employees,
    });
  }
  function actions(previous: boolean) {
    const suffix = previous ? ' за предыдущий период' : '';
    return (
      <div className="mt-1 flex flex-wrap gap-1">
        <Button size="sm" variant="ghost" className="text-blue-700" aria-label={'Чаты' + suffix} onClick={() => open(previous)}>
          <MessagesSquare className="size-3.5" />Чаты
        </Button>
        {isResponseTime(query.metric) && group !== 'employee' &&
          <Button size="sm" variant="ghost" className="text-blue-700" aria-label={'По сотрудникам' + suffix} onClick={() => open(previous, undefined, true)}>
            <Users className="size-3.5" />По сотрудникам
          </Button>}
      </div>
    );
  }
  function pointValue(point: Preview['series'][number], previous: boolean) {
    return (
      <button type="button" className="cursor-pointer py-1 text-right text-blue-700 underline decoration-blue-300 underline-offset-2 hover:text-blue-900"
        title={'Чаты в расчёте · ' + point.label + (previous ? ' · предыдущий период' : '')} onClick={() => open(previous, point)}>
        {point.value === null ? missing(point.operands) : value(point.value)}
      </button>
    );
  }
  function exportCsv() {
    const missingCurrent = new Set(rows.filter((row) => row.priorOnly).map((row) => row.priorPoint?.key));
    const missingPrior = new Set(rows.filter((row) => !row.priorPoint).map((row) => row.key));
    const csvRows = (period: string, points: Preview['series'], sum: number | null, previous: boolean) =>
      [...points, { key: '', label: 'Итого', value: sum, operands: previous ? comparison?.operands : operands }].map((row) => [
        draft.title, period, filters.join(', '), row.key, row.label, ...keys.map((key) => row.operands?.[key]), row.value,
        row.value === null ? missing(row.operands) : '',
        ...(comparison ? [previous
          ? missingCurrent.has(row.key) ? 'Нет строки в выбранном периоде.' : ''
          : missingPrior.has(row.key) ? 'Нет строки в предыдущем периоде.' : ''] : []),
        ...(!comparison ? [] : row.key || previous ? [null, null] : [comparison.delta, comparison.percent]),
      ]);
    downloadCsv(
      'metrics-' + query.from + '-' + query.to + '.csv',
      ['Название', 'Период', 'Фильтры', group === 'employee' ? 'ID сотрудника' : 'Ключ', heading, ...keys.map(metricCaption), headline + unitLabel,
        'Причина отсутствия значения', ...(comparison ? ['Сопоставление', 'Изменение итога' + unitLabel, 'Изменение итога (%)'] : [])],
      [...csvRows(dates, current, total, false), ...(comparison ? csvRows(dateRange(comparison), prior, comparison.total, true) : [])],
    );
  }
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
        {total === null && <p className="text-xs text-stone-500">{missing(operands)}</p>}
        {actions(false)}
      </div>
      {comparison && (
        <div className="space-y-1 rounded-lg bg-blue-50 p-3 tabular-nums">
          <p className="text-xs text-stone-600">Предыдущий период · {dateRange(comparison)}</p>
          <p className="font-medium">{value(comparison.total)}</p>
          {comparison.total === null && <p className="text-xs">{missing(comparison.operands)}</p>}
          <p>Изменение {comparison.delta === null ? '—' : signed(comparison.delta) + suffix}
            {comparison.percent !== null && ' (' + percent(comparison.percent) + ' %)'}</p>
          {comparison.total === 0 && <p className="text-xs">При нулевой базе процент не рассчитывается.</p>}
          {actions(true)}
        </div>
      )}
      {keys.length > 0 && (
        <div className="flex flex-wrap gap-2">
          {keys.map((key) => <span key={key} className="rounded-md bg-stone-100 px-2 py-1 text-xs text-stone-700">
            {metricCaption(key)} · {operands?.[key] == null ? '—' : formatNumber(operands[key])}
          </span>)}
        </div>
      )}
      {query.threshold && (
        <div className="space-y-1 rounded-xl bg-stone-50 p-3 text-xs text-stone-600">
          <p className={triggered ? 'font-medium text-amber-800' : undefined}>
            Порог {operators[query.threshold.op]} {formatNumber(query.threshold.value)}{suffix} · {total === null ? 'нет результата' : result.insufficient_sample ? 'недостаточно данных' : triggered ? 'условие выполнено' : 'условие не выполнено'}
          </p>
          {query.threshold.min_sample !== undefined && <p>{sampleLabel(sampleMetric(query)!)} · {result.sample_size ?? '—'} (минимум {query.threshold.min_sample})</p>}
          {hasSnapshot(query)
            ? <p>Для текущего среза нет истории по дням.</p>
            : <>
              <Button size="sm" variant="secondary" onClick={() => setHistory(true)}>Проверить на истории</Button>
              {history && <ThresholdHistory draft={draft} close={() => setHistory(false)} />}
            </>}
        </div>
      )}
      {groupNotes[group] && <p className="text-xs text-stone-500">{groupNotes[group]}</p>}
      {group === 'week' && rows.some((row) => row.priorOnly) &&
        <p className="text-xs text-stone-500">Границы недель в двух периодах различаются. Недели показаны отдельно.</p>}
      {group !== 'none' && (!rows.length ? <p className="text-xs text-stone-500">Нет данных для группировки</p> : (
        <>
          {comparison && (chart === 'bar' || chart === 'line') && (
            <div className="flex flex-wrap gap-x-3 text-xs">
              <span className="text-blue-700">● Выбранный период</span>
              <span className="text-stone-600">● Предыдущий период</span>
            </div>
          )}
          {(chart === 'bar' || chart === 'line') && (
            <div className="h-48 min-w-0">
              <ResponsiveContainer width="100%" height="100%">
                <ComposedChart data={rows} margin={{ left: -12, right: 16, top: 6 }}>
                  <CartesianGrid vertical={false} stroke="#e7e5e4" />
                  <XAxis dataKey="label" tick={{ fontSize: 10 }} tickFormatter={(label: string) => label.length > 13 ? label.slice(0, 12) + '…' : label} />
                  <YAxis tick={{ fontSize: 11 }} />
                  <Tooltip contentStyle={{ fontSize: 12 }} labelFormatter={(label, payload) => {
                    const point = payload[0]?.payload;
                    return point?.previousLabel && !point.priorOnly ? label + ' / ' + point.previousLabel : label;
                  }} />
                  {chart === 'bar' ? <>
                    <Bar dataKey="value" name={'Значение' + unitLabel} fill="#2563eb" radius={[4, 4, 0, 0]} />
                    {comparison && <Bar dataKey="previous" name={'Предыдущий период' + unitLabel} fill="#78716c" radius={[4, 4, 0, 0]} />}
                  </> : <>
                    <Line dataKey="value" name={'Значение' + unitLabel} stroke="#2563eb" strokeWidth={2} />
                    {comparison && <Line dataKey="previous" name={'Предыдущий период' + unitLabel} stroke="#78716c" strokeDasharray="4 4" />}
                  </>}
                </ComposedChart>
              </ResponsiveContainer>
            </div>
          )}
          <div className="max-h-64 overflow-auto rounded-lg border border-stone-200">
            <table className="w-full text-right text-xs tabular-nums">
              <thead className="sticky top-0 bg-stone-50 text-stone-600">
                <tr><th className="p-2 text-left">{heading}</th>{keys.map((key) => <th key={key} className="p-2">{metricCaption(key)}</th>)}<th className="p-2">Значение</th>
                  {comparison && <th className="min-w-24 p-2">Предыдущий период</th>}</tr>
              </thead>
              <tbody>{rows.map((row) => (
                <tr key={row.key} className="border-t border-stone-100">
                  <td className="min-w-24 p-2 text-left">{row.label}</td>
                  {keys.map((key) => <td key={key} className="p-2">{row.operands?.[key] == null ? '—' : formatNumber(row.operands[key])}</td>)}
                  <td className="min-w-20 p-2 font-medium">{row.priorOnly ? 'Нет строки' : pointValue(row, false)}</td>
                  {comparison && <td className="p-2">{row.priorPoint ? pointValue(row.priorPoint, true) : 'Нет строки'}
                    {row.previousLabel && !row.priorOnly && <span className="block text-stone-500">{row.previousLabel}</span>}
                  </td>}
                </tr>
              ))}</tbody>
            </table>
          </div>
        </>
      ))}
      {detail && <MetricChats detail={detail} close={() => setDetail(undefined)} />}
    </div>
  );
}
