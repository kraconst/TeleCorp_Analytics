import { zodResolver } from '@hookform/resolvers/zod';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import {
  ArrowRight,
  BarChart3,
  Clock3,
  Link2,
  Plus,
  RefreshCw,
  Send,
  Unplug,
  UserRoundCog,
  WalletCards,
} from 'lucide-react';
import { useEffect, useState } from 'react';
import { useForm } from 'react-hook-form';
import { Link, useSearchParams } from 'react-router-dom';
import { z } from 'zod';
import {
  assignAccount,
  createAccount,
  disconnectAccount,
  syncAccount,
} from '@/api/accounts';
import { ApiError } from '@/api/client';
import { useAccounts, useEmployees } from '@/api/hooks';
import { queryKeys } from '@/api/queryKeys';
import { useToast } from '@/components/feedback/ToastProvider';
import { Badge } from '@/components/ui/Badge';
import { Button } from '@/components/ui/Button';
import { Dialog } from '@/components/ui/Dialog';
import { Input } from '@/components/ui/Input';
import { Select } from '@/components/ui/Select';
import { EmptyState, ErrorState, Skeleton } from '@/components/ui/States';
import { useDevSession } from '@/context/DevSessionContext';
import { FirstImportStep, firstImportQuery, useFirstImport } from '@/features/onboarding/firstImport';
import { displayUsername, formatRelativeTime } from '@/lib/formatters';
import { accountStatusConfig, getStatusMeta } from '@/lib/statusConfig';
import type { Account, Employee, SyncResult } from '@/types/api';
import { AccountConnectDialog } from './AccountConnectDialog';
import { AccountMetricsDialog } from './AccountMetricsDialog';

const accountSchema = z.object({
  phone: z.string().trim().min(5, 'Введите номер телефона').max(32),
  username: z.string().trim().max(64),
  employee_id: z.number().int().positive('Выберите сотрудника'),
});
type AccountFormValues = z.infer<typeof accountSchema>;

function CreateAccountDialog({
  companyId,
  employees,
  open,
  onOpenChange,
  onCreated,
}: {
  companyId: number;
  employees: Employee[];
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onCreated: (account: Account) => void;
}) {
  const queryClient = useQueryClient();
  const { showToast } = useToast();
  const activeEmployees = employees.filter((employee) => employee.is_active);
  const {
    register,
    handleSubmit,
    reset,
    formState: { errors },
  } = useForm<AccountFormValues>({
    resolver: zodResolver(accountSchema),
    defaultValues: { phone: '', username: '', employee_id: activeEmployees[0]?.id ?? 0 },
  });
  const mutation = useMutation({
    mutationFn: (values: AccountFormValues) => createAccount(companyId, values),
    onSuccess: (account) => {
      void queryClient.invalidateQueries({ queryKey: queryKeys.accounts(companyId) });
      showToast('Запись аккаунта создана');
      onOpenChange(false);
      reset({ phone: '', username: '', employee_id: activeEmployees[0]?.id ?? 0 });
      onCreated(account);
    },
  });
  const changeOpen = (value: boolean) => {
    onOpenChange(value);
    if (!value) {
      reset({ phone: '', username: '', employee_id: activeEmployees[0]?.id ?? 0 });
      mutation.reset();
    }
  };
  return (
    <Dialog
      open={open}
      onOpenChange={changeOpen}
      title="Добавить Telegram-аккаунт"
      description="Создайте запись и назначьте активного ответственного"
    >
      <form
        className="space-y-4 p-5"
        onSubmit={handleSubmit((values) => mutation.mutate(values))}
      >
        <label className="block text-xs font-medium text-stone-600">
          Номер телефона
          <Input
            className="mt-2"
            placeholder="+7 999 123-45-67"
            autoComplete="tel"
            {...register('phone')}
          />
          {errors.phone && (
            <span className="mt-1 block text-red-600">{errors.phone.message}</span>
          )}
        </label>
        <label className="block text-xs font-medium text-stone-600">
          Username <span className="font-normal text-stone-500">(необязательно)</span>
          <Input className="mt-2" placeholder="@sales_anna" {...register('username')} />
        </label>
        <label className="block text-xs font-medium text-stone-600">
          Ответственный
          <Select
            className="mt-2 w-full"
            {...register('employee_id', { valueAsNumber: true })}
          >
            <option value={0} disabled>
              Выберите сотрудника
            </option>
            {activeEmployees.map((employee) => (
              <option key={employee.id} value={employee.id}>
                {employee.name} · {employee.position}
              </option>
            ))}
          </Select>
          {errors.employee_id && (
            <span className="mt-1 block text-red-600">{errors.employee_id.message}</span>
          )}
        </label>
        <div className="rounded-lg bg-blue-50 p-3 text-xs leading-5 text-blue-800">
          <Send className="mr-2 inline size-4" />
          После создания откроется мастер подключения Telegram (код по телефону или QR-ссылка).
        </div>
        {mutation.isError && <ErrorState title="Не удалось добавить аккаунт" description={mutation.error.message} />}
        <div className="flex justify-end gap-2 border-t border-stone-200 pt-4">
          <Button variant="ghost" onClick={() => changeOpen(false)}>
            Отмена
          </Button>
          <Button type="submit" disabled={mutation.isPending || activeEmployees.length === 0}>
            {mutation.isPending ? 'Создаём…' : 'Создать и подключить'}
          </Button>
        </div>
      </form>
    </Dialog>
  );
}

function ReassignDialog({
  companyId,
  account,
  employees,
  onClose,
}: {
  companyId: number;
  account?: Account;
  employees: Employee[];
  onClose: () => void;
}) {
  const queryClient = useQueryClient();
  const { showToast } = useToast();
  const [employeeId, setEmployeeId] = useState('');
  const candidates = employees.filter(
    (employee) => employee.is_active && employee.id !== account?.employee_id,
  );
  const mutation = useMutation({
    mutationFn: () => assignAccount(companyId, account!.id, Number(employeeId)),
    onSuccess: async () => {
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: queryKeys.accounts(companyId) }),
        queryClient.invalidateQueries({ queryKey: queryKeys.chatLists(companyId) }),
        queryClient.invalidateQueries({ queryKey: ['analytics'] }),
      ]);
      showToast('Ответственный изменён');
      setEmployeeId('');
      onClose();
    },
  });
  return (
    <Dialog
      open={Boolean(account)}
      onOpenChange={(open) => {
        if (!open && !mutation.isPending) onClose();
      }}
      title="Передать аккаунт"
      description={
        account ? `${displayUsername(account.username)} · ${account.employee_name}` : undefined
      }
    >
      <div className="space-y-4 p-5">
        <label className="block text-xs font-medium text-stone-600">
          Новый ответственный
          <Select
            className="mt-2 w-full"
            value={employeeId}
            onChange={(event) => setEmployeeId(event.target.value)}
          >
            <option value="">Выберите активного сотрудника</option>
            {candidates.map((employee) => (
              <option key={employee.id} value={employee.id}>
                {employee.name}
              </option>
            ))}
          </Select>
        </label>
        {candidates.length === 0 && (
          <p className="text-xs text-amber-700">Нет других активных сотрудников для передачи</p>
        )}
        {mutation.isError && <ErrorState description={mutation.error.message} />}
        <div className="flex justify-end gap-2">
          <Button variant="ghost" onClick={onClose}>
            Отмена
          </Button>
          <Button disabled={!employeeId || mutation.isPending} onClick={() => mutation.mutate()}>
            {mutation.isPending ? 'Передаём…' : 'Подтвердить передачу'}
          </Button>
        </div>
      </div>
    </Dialog>
  );
}

function DisconnectDialog({
  companyId,
  account,
  onClose,
}: {
  companyId: number;
  account?: Account;
  onClose: () => void;
}) {
  const queryClient = useQueryClient();
  const { showToast } = useToast();
  const mutation = useMutation({
    mutationFn: () => disconnectAccount(companyId, account!.id),
    onSuccess: async (result) => {
      await queryClient.invalidateQueries({ queryKey: queryKeys.accounts(companyId) });
      const suffix =
        result.telegram_logout === 'done'
          ? 'Сессия Telegram завершена.'
          : result.telegram_logout === 'failed'
            ? 'Локально отключён, но завершить сессию на стороне Telegram не удалось.'
            : 'Сессия на стороне Telegram не требовала выхода.';
      showToast(`Аккаунт отключён. ${suffix}`, result.telegram_logout === 'failed' ? 'error' : 'success');
      onClose();
    },
  });

  return (
    <Dialog
      open={Boolean(account)}
      onOpenChange={(open) => {
        if (!open && !mutation.isPending) onClose();
      }}
      title="Отключить Telegram-аккаунт"
      description={account ? `${displayUsername(account.username)} · ${account.phone}` : undefined}
    >
      <div className="space-y-4 p-5">
        <p className="text-sm leading-6 text-stone-600">
          Синхронизация будет остановлена, а сохранённая MTProto-сессия очищена. История переписок и аналитика в базе сохранятся.
        </p>
        {mutation.isError && <ErrorState description={mutation.error.message} />}
        <div className="flex justify-end gap-2 border-t border-stone-200 pt-4">
          <Button variant="ghost" onClick={onClose} disabled={mutation.isPending}>
            Отмена
          </Button>
          <Button variant="danger" disabled={mutation.isPending} onClick={() => mutation.mutate()}>
            <Unplug className="size-4" /> {mutation.isPending ? 'Отключаем…' : 'Отключить'}
          </Button>
        </div>
      </div>
    </Dialog>
  );
}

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
