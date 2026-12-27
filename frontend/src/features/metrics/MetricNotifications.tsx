import { useState } from 'react';
import { useInfiniteQuery, useMutation, useQueryClient } from '@tanstack/react-query';
import { Bell } from 'lucide-react';
import { apiRequest, withCompany } from '@/api/client';
import { Button } from '@/components/ui/Button';
import { Dialog } from '@/components/ui/Dialog';
import { ErrorState, LoadingState } from '@/components/ui/States';
import { formatDateTime } from '@/lib/formatters';
import { operators } from './widgets';

interface Notification {
  id: number;
  widget_id: number;
  title: string;
  day: string;
  unit: string;
  op: keyof typeof operators;
  threshold: number;
  value: number;
  sample_size?: number | null;
  created_at: string;
  resolved_at?: string | null;
  read: boolean;
}
interface Page {
  items: Notification[];
  unread: number;
  next_before_id?: number;
}

const path = '/analytics/metrics/notifications';
const title = 'Уведомления по метрикам';
const number = new Intl.NumberFormat('ru-RU', { maximumSignificantDigits: 15 }).format;

function Entry({ item, timeZone }: { item: Notification; timeZone?: string }) {
  const unit = item.unit === 'seconds' ? ' с' : '';
  return (
    <li className="space-y-1 border-b border-stone-200 py-4">
      <div className="flex flex-wrap gap-2 text-xs font-medium">
        {item.resolved_at
          ? <span className="text-stone-600">Закрыто · {formatDateTime(item.resolved_at, timeZone)}</span>
          : <span className="text-amber-800">Активно</span>}
        {!item.read && <span className="text-blue-700">Не прочитано</span>}
      </div>
      <h3 className="font-medium [overflow-wrap:anywhere]">{item.title}</h3>
      <p>За {item.day.split('-').reverse().join('.')} · {number(item.value)}{unit}</p>
      <p>Порог {operators[item.op]} {number(item.threshold)}{unit}
        {item.sample_size != null && <> · Выборка {number(item.sample_size)}</>}
      </p>
      <p className="text-xs text-stone-500">Сработало {formatDateTime(item.created_at, timeZone)}</p>
    </li>
  );
}

export function MetricNotifications({ company, owner, timeZone }: {
  company: number; owner?: number; timeZone?: string;
}) {
  const [open, setOpen] = useState(false);
  const client = useQueryClient();
  // Closing returns to polling just the latest page, regardless of scroll depth.
  const scope = ['metric-notifications', company, owner ?? 'dev'];
  const history = useInfiniteQuery({
    queryKey: [...scope, open],
    initialPageParam: undefined as number | undefined,
    queryFn: ({ signal, pageParam }) => apiRequest<Page>(withCompany(path, company, { before_id: pageParam }), { signal }),
    getNextPageParam: (page) => page.next_before_id || undefined,
    refetchInterval: 60_000,
    gcTime: 0,
    retry: false,
  });
  const read = useMutation({
    mutationFn: (id: number) => apiRequest<void>(withCompany(path + '/read', company), {
      method: 'POST', body: { through_id: id },
    }),
    onSuccess: () => client.invalidateQueries({ queryKey: scope }),
  });
  const first = history.data?.pages[0];
  const unread = first?.unread ?? 0;
  const newest = first?.items?.[0]?.id;
  return (
    <>
      <Button size="icon" variant="ghost" className="relative" aria-label={title} aria-haspopup="dialog"
        title={title} onClick={() => setOpen(true)}>
        <Bell className="size-[18px]" aria-hidden="true" />
        {unread > 0 && (
          <span aria-live="polite" className="absolute -right-1 -top-1 min-w-4 rounded-full bg-blue-600 px-1 text-[11px] text-white">
            <span className="sr-only">Непрочитанных </span>{unread}
          </span>
        )}
      </Button>
      <Dialog side="right" title={title} open={open} onOpenChange={setOpen}
        description="Срабатывания сохранённых порогов. Значения указаны на момент проверки.">
        <div className="p-5 text-sm">
          {history.isPending && <LoadingState />}
          {history.isError && <ErrorState description={history.error.message} onRetry={() => void history.refetch()} />}
          {first && !newest && <p>Уведомлений пока нет.</p>}
          {newest && (
            <>
              {unread > 0 && <Button variant="secondary" size="sm" disabled={read.isPending || history.isFetching}
                onClick={() => read.mutate(newest)}>Отметить все как прочитанные</Button>}
              {read.isError && <p className="mt-2 text-red-700" role="alert">{read.error.message}</p>}
              <ul>
                {history.data?.pages.map((page) => page.items.map((item) => (
                  <Entry item={item} timeZone={timeZone} key={item.id} />
                )))}
              </ul>
              {history.hasNextPage && <Button className="mt-3 w-full" size="sm" variant="secondary"
                disabled={history.isFetching || read.isPending} onClick={() => void history.fetchNextPage()}>Ранее</Button>}
            </>
          )}
        </div>
      </Dialog>
    </>
  );
}
