import { useMemo, useState } from 'react';
import { useAccountDetails } from '@/api/hooks';
import { Button } from '@/components/ui/Button';
import { Dialog } from '@/components/ui/Dialog';
import { Input } from '@/components/ui/Input';
import { ErrorState, LoadingState } from '@/components/ui/States';
import { displayUsername, formatDuration, formatNumber, getDateRange } from '@/lib/formatters';
import type { Account } from '@/types/api';

function validDate(value: string): boolean {
  return /^\d{4}-\d{2}-\d{2}$/.test(value) && !Number.isNaN(new Date(`${value}T00:00:00`).getTime());
}

export function AccountMetricsDialog({
  companyId,
  account,
  onClose,
}: {
  companyId: number;
  account?: Account;
  onClose: () => void;
}) {
  const defaults = useMemo(() => getDateRange(30), []);
  const [from, setFrom] = useState(defaults.from);
  const [to, setTo] = useState(defaults.to);
  const validRange = validDate(from) && validDate(to) && from <= to;
  const detailsQuery = useAccountDetails(
    companyId,
    account?.id,
    { from, to },
    Boolean(account) && validRange,
  );
  const metrics = detailsQuery.data?.metrics;

  return (
    <Dialog
      open={Boolean(account)}
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
      title="Метрики аккаунта"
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
            onChange={(event) => setFrom(event.target.value)}
          />
          <span className="text-stone-500">—</span>
          <Input
            type="date"
            aria-label="Конец периода метрик"
            className="h-8 w-auto bg-white tabular-nums"
            value={to}
            onChange={(event) => setTo(event.target.value)}
          />
          <Button
            variant="ghost"
            size="sm"
            className="ml-auto"
            onClick={() => {
              setFrom(defaults.from);
              setTo(defaults.to);
            }}
          >
            30 дней
          </Button>
        </div>

        {!validRange ? (
          <ErrorState description="Укажите корректный период: дата начала не должна быть позже даты окончания." />
        ) : detailsQuery.isLoading ? (
          <LoadingState label="Загружаем метрики аккаунта…" />
        ) : detailsQuery.isError ? (
          <ErrorState
            description={detailsQuery.error.message}
            onRetry={() => void detailsQuery.refetch()}
          />
        ) : metrics ? (
          <div className="space-y-3">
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
              Показатели включают работу всех ответственных за выбранный период. Даты указаны в часовом поясе компании.
            </p>
          </div>
        ) : (
          <p className="rounded-lg bg-stone-50 p-4 text-center text-xs text-stone-500">
            Нет данных за выбранный период
          </p>
        )}
      </div>
    </Dialog>
  );
}
