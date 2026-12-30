import { useMutation, useQueryClient } from '@tanstack/react-query';
import {
  ArrowRight,
  BarChart3,
  Clock3,
  Link2,
  Plus,
  RefreshCw,
  Unplug,
  UserRoundCog,
  WalletCards,
} from 'lucide-react';
import { useEffect, useState } from 'react';
import { Link, useSearchParams } from 'react-router-dom';
import { syncAccount } from '@/api/accounts';
import { ApiError } from '@/api/client';
import { useAccounts, useEmployees } from '@/api/hooks';
import { queryKeys } from '@/api/queryKeys';
import { useToast } from '@/components/feedback/ToastProvider';
import { Badge } from '@/components/ui/Badge';
import { Button } from '@/components/ui/Button';
import { EmptyState, ErrorState, Skeleton } from '@/components/ui/States';
import { useDevSession } from '@/context/DevSessionContext';
import { FirstImportStep, firstImportQuery, useFirstImport } from '@/features/onboarding/firstImport';
import { displayUsername, formatRelativeTime } from '@/lib/formatters';
import { accountStatusConfig, getStatusMeta } from '@/lib/statusConfig';
import type { Account, SyncResult } from '@/types/api';
import { AccountConnectDialog } from './AccountConnectDialog';
import { AccountMetricsDialog } from './AccountMetricsDialog';
import { CreateAccountDialog } from './CreateAccountDialog';
import { ReassignDialog } from './ReassignDialog';
import { DisconnectDialog } from './DisconnectDialog';

export function AccountsPage() {
  const { session, isAuthenticated } = useDevSession();
  const [searchParams, setSearchParams] = useSearchParams();
  const queryClient = useQueryClient();
  const { showToast } = useToast();
  const accountsQuery = useAccounts(session.companyId);
  const employeesEnabled = !isAuthenticated || session.role === 'owner';
  const employeesQuery = useEmployees(session.companyId, employeesEnabled);

  const [createOpen, setCreateOpen] = useState(false);
  const [connecting, setConnecting] = useState<Account | undefined>();
  const [disconnecting, setDisconnecting] = useState<Account | undefined>();
  const [metricsAccount, setMetricsAccount] = useState<Account | undefined>();
  const [reassign, setReassign] = useState<Account | undefined>();
  const [syncingId, setSyncingId] = useState<number | undefined>();
  const showFirstImport = isAuthenticated && session.role === 'owner';
  const requestedAccountId = Number(searchParams.get('first_import'));
  const firstImportAccountId = showFirstImport && accountsQuery.data?.some((account) => account.id === requestedAccountId)
    ? requestedAccountId
    : null;
  const firstImport = useFirstImport(session.companyId, firstImportAccountId);

  useEffect(() => {
    if (firstImportAccountId !== null) {
      document.getElementById(`first-import-${firstImportAccountId}`)?.scrollIntoView({ block: 'nearest' });
    }
  }, [firstImportAccountId]);

  function selectFirstImport(accountId: number | null) {
    const next = new URLSearchParams(searchParams);
    if (accountId === null) next.delete('first_import');
    else next.set('first_import', String(accountId));
    setSearchParams(next, { replace: true });
  }

  const syncMutation = useMutation({
    mutationFn: async (account: Account) => {
      if (showFirstImport) {
        const first = await queryClient.fetchQuery(firstImportQuery(session.companyId, account.id));
        if (first?.status === 'queued' || first?.status === 'running' || first?.status === 'failed') {
          selectFirstImport(account.id);
          return;
        }
      }
      return syncAccount(session.companyId, account.id);
    },
    onMutate: (account) => setSyncingId(account.id),
    onSettled: () => setSyncingId(undefined),
    onSuccess: async (result) => {
      if (!result) return;
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: queryKeys.accounts(session.companyId) }),
        queryClient.invalidateQueries({ queryKey: queryKeys.chatLists(session.companyId) }),
        queryClient.invalidateQueries({ queryKey: queryKeys.contacts(session.companyId) }),
        queryClient.invalidateQueries({ queryKey: queryKeys.alertsAll(session.companyId) }),
        queryClient.invalidateQueries({ queryKey: ['analytics'] }),
      ]);
      const droppedNote = result.notifications_dropped
        ? ` (пропущено уведомлений: ${result.notifications_dropped})`
        : '';
      showToast(
        `Синхронизация завершена: ${result.chats_processed} диалогов, ${result.new_messages} новых сообщений${droppedNote}`,
      );
    },
    onError: (error) => {
      const partial =
        error instanceof ApiError &&
        error.payload &&
        typeof error.payload === 'object' &&
        'result' in error.payload
          ? (error.payload as { result?: SyncResult }).result
          : undefined;
      const partialText =
        partial && partial.chats_processed > 0
          ? ` (успело сохраниться: ${partial.chats_processed} диалогов, ${partial.new_messages} сообщений)`
          : '';
      showToast(`${error.message}${partialText}`, 'error');
      void queryClient.invalidateQueries({ queryKey: queryKeys.accounts(session.companyId) });
      void queryClient.invalidateQueries({ queryKey: queryKeys.chatLists(session.companyId) });
    },
  });

  const accounts = (accountsQuery.data ?? []).filter(
    (account) => session.role === 'owner' || account.employee_id === session.employeeId,
  );

  return (
    <div className="mx-auto max-w-6xl space-y-5 p-4 sm:p-6">
      <section className="flex flex-col justify-between gap-4 sm:flex-row sm:items-end">
        <div>
          <p className="text-xs font-medium text-blue-600">Источники данных</p>
          <h2 className="mt-1 font-display text-3xl font-medium text-stone-950">
            {session.role === 'manager' ? 'Мои Telegram-аккаунты' : 'Telegram-аккаунты'}
          </h2>
          <p className="mt-1 text-sm text-stone-500">
            Подключение сессий, синхронизация переписок и ответственные сотрудники
          </p>
        </div>
        {session.role === 'owner' && (
          <Button onClick={() => setCreateOpen(true)}>
            <Plus className="size-4" /> Добавить аккаунт
          </Button>
        )}
      </section>
      {accountsQuery.isError ? (
        <ErrorState
          description={accountsQuery.error.message}
          onRetry={() => void accountsQuery.refetch()}
        />
      ) : accountsQuery.isLoading ? (
        <div className="space-y-3">
          <Skeleton className="h-20" />
          <Skeleton className="h-20" />
        </div>
      ) : accounts.length === 0 ? (
        <EmptyState
          icon={WalletCards}
          title="Аккаунтов пока нет"
          description={
            session.role === 'owner'
              ? 'Добавьте первую запись и назначьте ответственного'
              : 'За выбранным сотрудником не закреплено аккаунтов'
          }
          action={
            session.role === 'owner' ? (
              <Button onClick={() => setCreateOpen(true)}>Добавить аккаунт</Button>
            ) : undefined
          }
        />
      ) : (
        <div className="overflow-hidden rounded-xl border border-stone-200 bg-white">
          <div className="hidden grid-cols-[minmax(180px,1.1fr)_minmax(150px,0.9fr)_130px_130px_auto] gap-4 border-b border-stone-200 bg-stone-50 px-5 py-3 text-xs font-medium text-stone-500 lg:grid">
            <span>Аккаунт</span>
            <span>Ответственный</span>
            <span>Статус</span>
            <span>Активность</span>
            <span>Действия</span>
          </div>
          <ul className="divide-y divide-stone-100">
            {accounts.map((account) => (
              <li
                key={account.id}
                className="grid gap-4 p-4 lg:grid-cols-[minmax(180px,1.1fr)_minmax(150px,0.9fr)_130px_130px_auto] lg:items-center lg:px-5"
              >
                <div>
                  <p className="font-medium text-stone-900">{displayUsername(account.username)}</p>
                  <p className="mt-1 text-xs tabular-nums text-stone-500">{account.phone}</p>
                </div>
                <div>
                  <p className="text-sm text-stone-700">
                    {account.employee_name ||
                      employeesQuery.data?.find((employee) => employee.id === account.employee_id)
                        ?.name ||
                      'Сотрудник не найден'}
                  </p>
                  <p className="mt-1 text-xs text-stone-500">ID {account.employee_id}</p>
                </div>
                <div>
                  <Badge
                    className={
                      getStatusMeta(accountStatusConfig, account.status, 'Неизвестный статус')
                        .className
                    }
                  >
                    {
                      getStatusMeta(accountStatusConfig, account.status, 'Неизвестный статус')
                        .label
                    }
                  </Badge>
                </div>
                <p className="flex items-center gap-2 text-xs text-stone-500">
                  <Clock3 className="size-4" /> {formatRelativeTime(account.last_activity_at)}
                </p>
                <div className="flex flex-wrap gap-2">
                  {session.role === 'owner' && account.status !== 'active' && (
                    <Button
                      variant="primary"
                      size="sm"
                      onClick={() => setConnecting(account)}
                    >
                      <Link2 className="size-4" /> Подключить
                    </Button>
                  )}
                  {session.role === 'owner' && account.status === 'active' && (
                    <Button
                      variant="secondary"
                      size="sm"
                      disabled={syncMutation.isPending && syncingId === account.id}
                      onClick={() => syncMutation.mutate(account)}
                    >
                      <RefreshCw
                        className={`size-4 ${syncMutation.isPending && syncingId === account.id ? 'animate-spin' : ''}`}
                      />
                      {syncMutation.isPending && syncingId === account.id
                        ? 'Импортируем…'
                        : 'Импортировать'}
                    </Button>
                  )}
                  {showFirstImport && (account.status === 'active' || account.status === 'disconnected') && (
                    <Button
                      variant="ghost"
                      size="sm"
                      aria-expanded={firstImportAccountId === account.id}
                      aria-controls={firstImportAccountId === account.id ? `first-import-${account.id}` : undefined}
                      onClick={() => selectFirstImport(firstImportAccountId === account.id ? null : account.id)}
                    >
                      Первый импорт
                    </Button>
                  )}
                  <Button
                    variant="ghost"
                    size="sm"
                    onClick={() => setMetricsAccount(account)}
                  >
                    <BarChart3 className="size-4" /> Метрики
                  </Button>
                  {session.role === 'owner' && (
                    <Button variant="ghost" size="sm" onClick={() => setReassign(account)}>
                      <UserRoundCog className="size-4" /> Передать
                    </Button>
                  )}
                  {session.role === 'owner' &&
                    (account.status === 'active' || account.status === 'connecting') && (
                      <Button
                        variant="ghost"
                        size="sm"
                        className="text-red-600 hover:bg-red-50 hover:text-red-700"
                        onClick={() => setDisconnecting(account)}
                      >
                        <Unplug className="size-4" /> Отключить
                      </Button>
                    )}
                  <Button asChild variant="secondary" size="sm">
                    <Link to={`/chats?account_id=${account.id}`}>
                      Чаты <ArrowRight className="size-4" />
                    </Link>
                  </Button>
                </div>
                {showFirstImport && firstImportAccountId === account.id && (
                  <section id={`first-import-${account.id}`} className="rounded-lg border border-stone-200 bg-stone-50 p-4 lg:col-span-5">
                    <FirstImportStep companyId={session.companyId} accountId={account.id} query={firstImport}
                      accountActive={account.status === 'active'} onReconnect={() => setConnecting(account)} />
                  </section>
                )}
              </li>
            ))}
          </ul>
        </div>
      )}
      <CreateAccountDialog
        key={`${session.companyId}-${createOpen}`}
        companyId={session.companyId}
        employees={employeesQuery.data ?? []}
        open={createOpen}
        onOpenChange={setCreateOpen}
        onCreated={(created) => setConnecting(created)}
      />
      <AccountConnectDialog
        key={`connect-${connecting?.id ?? 'closed'}`}
        companyId={session.companyId}
        account={connecting}
        onClose={() => {
          setConnecting(undefined);
          void queryClient.invalidateQueries({ queryKey: queryKeys.firstImports(session.companyId) });
        }}
        onViewImport={showFirstImport ? (account) => selectFirstImport(account.id) : undefined}
      />
      <DisconnectDialog
        key={`disconnect-${disconnecting?.id ?? 'closed'}`}
        companyId={session.companyId}
        account={disconnecting}
        onClose={() => setDisconnecting(undefined)}
      />
      <AccountMetricsDialog
        key={`metrics-${metricsAccount?.id ?? 'closed'}`}
        companyId={session.companyId}
        canViewAssignments={session.role === 'owner'}
        account={metricsAccount}
        onClose={() => setMetricsAccount(undefined)}
      />
      <ReassignDialog
        key={`reassign-${reassign?.id ?? 'closed'}`}
        companyId={session.companyId}
        account={reassign}
        employees={employeesQuery.data ?? []}
        onClose={() => setReassign(undefined)}
      />
    </div>
  );
}
