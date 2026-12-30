import { useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { apiRequest, withCompany } from '@/api/client';
import { Button } from '@/components/ui/Button';
import { Dialog } from '@/components/ui/Dialog';
import { ErrorState, LoadingState } from '@/components/ui/States';
import { useDevSession } from '@/context/DevSessionContext';
import { dateRange } from './periods';
import { isResponseTime, operators, sampleLabel, sampleMetric, type Draft } from './widgets';

const statuses = {
  triggered: 'Сработал', not_triggered: 'Не сработал', insufficient: 'Мало данных', missing: 'Нет результата',
};
interface History {
  triggered_days: number;
  evaluated_days: number;
  insufficient_days: number;
  missing_days: number;
  days: { day: string; value: number | null; sample_size?: number; status: keyof typeof statuses }[];
}
const number = new Intl.NumberFormat('ru-RU', { maximumSignificantDigits: 15 }).format;

export function ThresholdHistoryButton({ draft }: { draft: Draft }) {
  const [open, setOpen] = useState(false);
  return <>
    <Button size="sm" variant="secondary" onClick={() => setOpen(true)}>Проверить на истории</Button>
    {open && <ThresholdHistory draft={draft} close={() => setOpen(false)} />}
  </>;
}

function ThresholdHistory({ draft: { query, title }, close }: { draft: Draft; close: () => void }) {
  const { session } = useDevSession();
  const company = session.companyId;
  const threshold = query.threshold!;
  const unit = isResponseTime(query.metric) ? ' с' : '';
  const { data, error, refetch, isFetching } = useQuery({
    queryKey: ['analytics', 'threshold-history', company, query],
    queryFn: ({ signal }) => apiRequest<History>(withCompany('/analytics/metrics/history', company), {
      method: 'POST', body: { ...query, compare_previous: false }, signal,
    }),
    retry: false,
    gcTime: 0,
  });
  return (
    <Dialog open title="Проверка порога по дням" description={title + ' · ' + dateRange(query)}
      className="max-w-2xl" onOpenChange={(open) => { if (!open) close(); }}>
      <div className="space-y-4 p-4 text-sm">
        <div>
          <p className="font-medium">Итог за день {operators[threshold.op]} {number(threshold.value)}{unit}</p>
          {threshold.min_sample !== undefined && <p>{sampleLabel(sampleMetric(query)!)} ≥ {number(threshold.min_sample)}</p>}
          <p className="mt-1 text-xs text-stone-500">Каждый день проверяется отдельно в часовом поясе компании. Уведомления не отправляются.</p>
        </div>
        {isFetching ? <LoadingState /> : error ? <ErrorState description={error.message} onRetry={() => void refetch()} /> : data && <>
          <div className="grid grid-cols-2 gap-2 sm:grid-cols-4">
            {([['Срабатываний', data.triggered_days], ['Проверено дней', data.evaluated_days],
              ['Мало данных', data.insufficient_days], ['Нет результата', data.missing_days]] as const).map(([label, count]) => (
              <div key={label} className="rounded-xl bg-blue-50 p-3 text-xs text-blue-900">
                {label}<strong className="block text-xl tabular-nums">{count}</strong>
              </div>
            ))}
          </div>
          <div className="max-h-[45dvh] overflow-auto">
            <table className="w-full text-left text-xs tabular-nums">
              <thead className="sticky top-0 bg-white text-stone-500">
                <tr><th className="p-2">Дата</th><th>Итог</th>{threshold.min_sample !== undefined && <th>Выборка</th>}<th>Порог</th></tr>
              </thead>
              <tbody>{data.days.map((row) => (
                <tr key={row.day} className={row.status === 'triggered' ? 'bg-amber-50 font-medium text-amber-900' : 'border-t border-stone-100'}>
                  <td className="p-2">{row.day.split('-').reverse().join('.')}</td>
                  <td>{row.value === null ? '—' : number(row.value) + unit}</td>
                  {threshold.min_sample !== undefined && <td>{row.sample_size ?? '—'}</td>}
                  <td>{statuses[row.status]}</td>
                </tr>
              ))}</tbody>
            </table>
          </div>
        </>}
      </div>
    </Dialog>
  );
}
