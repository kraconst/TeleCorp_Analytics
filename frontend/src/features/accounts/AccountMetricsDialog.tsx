import { useMemo, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { getAssignmentMetrics, type AssignmentMetrics } from '@/api/analytics';
import { useAccountDetails, useCompany } from '@/api/hooks';
import { Button } from '@/components/ui/Button';
import { Dialog } from '@/components/ui/Dialog';
import { Input } from '@/components/ui/Input';
import { Select } from '@/components/ui/Select';
import { ErrorState, LoadingState } from '@/components/ui/States';
import { displayUsername, formatDuration, formatNumber, getDateRange } from '@/lib/formatters';
import type { Account } from '@/types/api';

function validDate(value: string): boolean {
  return /^\d{4}-\d{2}-\d{2}$/.test(value) && !Number.isNaN(new Date(`${value}T00:00:00`).getTime());
}

function assignmentLabel(row: AssignmentMetrics, formatter: Intl.DateTimeFormat) {
  const start = formatter.format(new Date(row.from_time));
  const end = row.to_time ? formatter.format(new Date(row.to_time)) : 'сейчас';
  return `${row.employee_name} · ${start} — ${end}`;
}

export function AccountMetricsDialog({
  companyId,
  canViewAssignments,
  account,
  onClose,
}: {
  companyId: number;
  canViewAssignments: boolean;
  account?: Account;
  onClose: () => void;
}) {
  const defaults = useMemo(() => getDateRange(30), []);
  const [from, setFrom] = useState(defaults.from);
  const [to, setTo] = useState(defaults.to);
  const [byEmployee, setByEmployee] = useState(false);
  const [selectedStart, setSelectedStart] = useState('');
  const showAssignments = canViewAssignments && byEmployee;
  const validRange = validDate(from) && validDate(to) && from <= to;
  const detailsQuery = useAccountDetails(
    companyId,
    account?.id,
    { from, to },
    Boolean(account) && validRange && !showAssignments,
  );
  const enabled = showAssignments && Boolean(account) && validRange;
  const company = useCompany(companyId, enabled);
  const timeZone = company.data?.timezone || 'UTC';
  const formatter = useMemo(() => {
    const options = { dateStyle: 'short', timeStyle: 'medium' } as const;
    try {
      return new Intl.DateTimeFormat('ru-RU', { ...options, timeZone });
    } catch {
      // A legacy company zone may not be available in the browser. Label the fallback explicitly.
      return new Intl.DateTimeFormat('ru-RU', { ...options, timeZone: 'UTC' });
    }
  }, [timeZone]);
  const history = useQuery({
    queryKey: ['analytics', 'assignments', companyId, account?.id, from, to],
    queryFn: ({ signal }) => getAssignmentMetrics(companyId, account?.id ?? 0, { from, to }, signal),
    enabled,
    staleTime: 0,
    retry: false,
  });
  const periods = history.data ?? [];
  const index = Math.max(0, periods.findIndex((row) => row.from_time === selectedStart));
  const selected = periods[index];
  const previous = periods[index + 1];
  const query = showAssignments ? history : detailsQuery;
  const metrics = showAssignments
    ? selected && { ...selected, avgResponseSeconds: selected.response_count ? selected.avg_response_seconds : null }
    : detailsQuery.data?.metrics;

  return (
    <Dialog
      open={Boolean(account)}
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
      title="Метрики аккаунта"
      className="[overflow-wrap:anywhere]"
      description={
        account
          ? `${displayUsername(account.username)} · ${account.employee_name ? `Сейчас отвечает ${account.employee_name}` : account.phone}`
          : undefined
      }
    >
      <div className="space-y-4 p-5">
        <div className="flex flex-wrap items-center gap-2 rounded-xl border border-stone-200 bg-stone-50 p-3 text-xs">
          <Input
            type="date"
            aria-label="Начало периода метрик"
            className="h-8 w-auto bg-white tabular-nums"
            value={from}
            onChange={(event) => { setFrom(event.target.value); setSelectedStart(''); }}
          />
          <span className="text-stone-500">—</span>
          <Input
            type="date"
            aria-label="Конец периода метрик"
            className="h-8 w-auto bg-white tabular-nums"
            value={to}
            onChange={(event) => { setTo(event.target.value); setSelectedStart(''); }}
          />
          <Button
            variant="ghost"
            size="sm"
            className="ml-auto"
            onClick={() => {
              setFrom(defaults.from);
              setTo(defaults.to);
              setSelectedStart('');
            }}
          >
            30 дней
          </Button>
        </div>

        {canViewAssignments && (
          <div className="flex flex-wrap gap-2" role="group" aria-label="Разрез метрик">
            <Button size="sm" aria-pressed={!showAssignments} variant={showAssignments ? 'ghost' : 'primary'} onClick={() => setByEmployee(false)}>
              Весь аккаунт
            </Button>
            <Button size="sm" aria-pressed={showAssignments} variant={showAssignments ? 'primary' : 'ghost'} onClick={() => setByEmployee(true)}>
              По сотрудникам
            </Button>
          </div>
        )}

        {!validRange ? (
          <ErrorState description="Укажите корректный период: дата начала не должна быть позже даты окончания." />
        ) : query.fetchStatus !== 'idle' || (showAssignments && company.isLoading) ? (
          <LoadingState label="Загружаем метрики аккаунта…" />
        ) : showAssignments && company.isError ? (
          <ErrorState description={company.error.message} onRetry={() => void company.refetch()} />
        ) : query.isError ? (
          <ErrorState
            description={query.error.message}
            onRetry={() => void query.refetch()}
          />
        ) : metrics ? (
          <div className="space-y-3">
            {showAssignments && selected && (
              <div className="flex flex-col gap-2">
                <label className="text-xs text-stone-600" htmlFor="metric-assignment">Период ответственности · {formatter.resolvedOptions().timeZone}</label>
                <Select id="metric-assignment" value={selected.from_time} onChange={(event) => setSelectedStart(event.target.value)}>
                  {periods.map((row) => (
                    <option key={row.from_time} value={row.from_time}>{row.employee_name} · с {formatter.format(new Date(row.from_time))}</option>
                  ))}
                </Select>
                <p className="break-words text-xs text-stone-600" aria-live="polite">{assignmentLabel(selected, formatter)}</p>
                {previous && (
                  <Button variant="secondary" size="sm" className="self-start" onClick={() => setSelectedStart(previous.from_time)}>
                    Предыдущий сотрудник
                  </Button>
                )}
              </div>
            )}
            <div className="grid grid-cols-2 gap-3 sm:grid-cols-3">
              {[
                ['Входящие', formatNumber(metrics.messages_in)],
                ['Исходящие', formatNumber(metrics.messages_out)],
                ['Активные чаты', formatNumber(metrics.active_chats)],
                ['Новые контакты', formatNumber(metrics.new_contacts)],
                ['Средний ответ', formatDuration(metrics.avgResponseSeconds)],
              ].map(([label, value]) => (
                <div
                  key={label}
                  className="rounded-xl border border-stone-200 bg-white p-3"
                >
                  <p className="text-xs text-stone-500">{label}</p>
                  <p className="mt-1 font-display text-lg font-medium tabular-nums text-stone-900">
                    {value}
                  </p>
                </div>
              ))}
            </div>
            <p className="text-xs leading-5 text-stone-500">
              {showAssignments
                ? 'Учтены только события в выбранных датах во время этого назначения. Ответ учитывается в момент его отправки.'
                : 'Показатели включают работу всех ответственных за выбранный период. Даты указаны в часовом поясе компании.'}
            </p>
          </div>
        ) : (
          <p className="rounded-lg bg-stone-50 p-4 text-center text-xs text-stone-500">
            {showAssignments ? 'В выбранном периоде нет назначений' : 'Нет данных за выбранный период'}
          </p>
        )}
      </div>
    </Dialog>
  );
}
