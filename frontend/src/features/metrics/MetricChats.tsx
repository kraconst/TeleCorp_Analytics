import { useState } from 'react';
import { useInfiniteQuery, useQuery } from '@tanstack/react-query';
import { ArrowLeft, ArrowRight } from 'lucide-react';
import { Link } from 'react-router-dom';
import { apiRequest, withCompany } from '@/api/client';
import { Button } from '@/components/ui/Button';
import { Dialog } from '@/components/ui/Dialog';
import { EmptyState, ErrorState, LoadingState } from '@/components/ui/States';
import { useDevSession } from '@/context/DevSessionContext';
import { formatDuration } from '@/lib/formatters';
import { dateRange } from './periods';
import { calculate, queryMetrics, type MetricQuery } from './widgets';

type Group = { key: string; label: string };
export interface Detail {
  query: MetricQuery;
  group?: Group;
  employees?: boolean;
}

interface ChatPage {
  chats: { chat_id: number; contact_name: string; account_label: string }[];
  next_after_id?: number;
}

function EmployeeBreakdown({ company, query, select }: {
  company: number; query: MetricQuery; select: (employee: Group) => void;
}) {
  const breakdown = useQuery({
    queryKey: ['analytics', 'metric-employees', company, query],
    queryFn: ({ signal }) => calculate(company, query, signal),
    retry: false,
    gcTime: 0,
  });
  if (breakdown.isError) return <ErrorState description={breakdown.error.message} onRetry={() => void breakdown.refetch()} />;
  if (!breakdown.data) return <LoadingState />;
  return <>
    <p className="text-xs text-stone-600">Ответ учитывается у сотрудника, за которым аккаунт был закреплён в момент ответа.</p>
    {!breakdown.data.series.length && <EmptyState title="Нет сотрудников" description="Проверьте период и фильтры." />}
    {breakdown.data.series.map((employee) => (
      <button key={employee.key} type="button" disabled={employee.value === null} onClick={() => select(employee)}
        className="flex w-full cursor-pointer items-center gap-3 rounded-lg p-3 text-left hover:bg-blue-50 disabled:cursor-default disabled:text-stone-500">
        <span className="min-w-0 flex-1">{employee.label}</span>
        {employee.value === null ? 'Нет ответов' : <>{formatDuration(employee.value)} <ArrowRight className="size-4 text-blue-600" /></>}
      </button>
    ))}
  </>;
}

function ChatList({ company, query, group }: { company: number; query: MetricQuery; group?: Group }) {
  const chats = useInfiniteQuery({
    queryKey: ['analytics', 'metric-chats', company, query, group?.key],
    initialPageParam: undefined as number | undefined,
    queryFn: ({ signal, pageParam }) => apiRequest<ChatPage>(
      withCompany('/analytics/metrics/chats', company, { group_key: group?.key, after_id: pageParam }),
      { method: 'POST', body: query, signal },
    ),
    getNextPageParam: (page) => page.next_after_id || undefined,
    retry: false,
    gcTime: 0,
  });
  if (chats.isError && !chats.isFetchNextPageError) {
    return <ErrorState description={chats.error.message} onRetry={() => void chats.refetch()} />;
  }
  if (!chats.data) return <LoadingState />;
  const items = chats.data.pages.flatMap((page) => page.chats);
  return <>
    <div className="space-y-1 text-xs text-stone-600">
      {query.formula && <p>Здесь собраны чаты всех показателей формулы без повторов.</p>}
      {queryMetrics(query).has('active_chats') && <p>Для активных чатов выбран первый день с максимальным числом диалогов.</p>}
      <p>Показаны доступные исходные данные. Если история сохранилась не полностью, часть чатов может отсутствовать.</p>
    </div>
    {!items.length && <EmptyState title="Нет доступных чатов" description="По выбранным условиям исходных событий не найдено." />}
    {items.map((chat) => (
      <Link key={chat.chat_id} to={'/chats?view=split&chat_id=' + chat.chat_id}
        className="flex items-center gap-3 rounded-lg p-3 hover:bg-blue-50">
        <span className="min-w-0 flex-1">
          <span className="block font-medium">{chat.contact_name || 'Чат №' + chat.chat_id}</span>
          <span className="block text-xs text-stone-500">{chat.account_label}</span>
        </span>
        <ArrowRight className="size-4 text-blue-600" />
      </Link>
    ))}
    {chats.isFetchNextPageError
      ? <ErrorState description={chats.error.message} onRetry={() => void chats.fetchNextPage()} />
      : chats.hasNextPage && <Button variant="secondary" disabled={chats.isFetching} onClick={() => void chats.fetchNextPage()}>
        {chats.isFetchingNextPage ? 'Загружаем…' : 'Показать ещё'}
      </Button>}
  </>;
}

export function MetricChats({ detail, close }: { detail: Detail; close: () => void }) {
  const { session } = useDevSession();
  const [employee, select] = useState<Group>();
  const { query, employees } = detail;
  const group = employee ?? detail.group;
  const choosing = employees && !employee;
  const period = query.metric === 'unanswered_chats'
    ? 'Текущий срез' + (query.filters?.alert_types?.length ? ' · Алерты за ' + dateRange(query) : '')
    : dateRange(query);
  return (
    <Dialog open side="right" title={choosing ? 'По сотрудникам' : 'Чаты в расчёте'}
      description={group ? group.label + ' · ' + period : period} onOpenChange={(open) => { if (!open) close(); }}>
      <div className="space-y-2 p-4 text-sm [overflow-wrap:anywhere]">
        {employee && <Button variant="ghost" size="sm" onClick={() => select(undefined)}><ArrowLeft className="size-4" />К сотрудникам</Button>}
        {choosing
          ? <EmployeeBreakdown company={session.companyId} query={query} select={select} />
          : <ChatList company={session.companyId} query={query} group={group} />}
      </div>
    </Dialog>
  );
}
