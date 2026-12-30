import { zodResolver } from '@hookform/resolvers/zod';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { KeyRound, Pencil, Plus, UserRoundX, UsersRound } from 'lucide-react';
import { useState } from 'react';
import { useForm } from 'react-hook-form';
import { z } from 'zod';
import { inviteManager } from '@/api/auth';
import { ApiError } from '@/api/client';
import { useAccounts, useEmployees } from '@/api/hooks';
import { createEmployee, deactivateEmployee, updateEmployee } from '@/api/employees';
import { queryKeys } from '@/api/queryKeys';
import { useToast } from '@/components/feedback/ToastProvider';
import { Badge } from '@/components/ui/Badge';
import { Button } from '@/components/ui/Button';
import { Dialog } from '@/components/ui/Dialog';
import { Input } from '@/components/ui/Input';
import { Select } from '@/components/ui/Select';
import { EmptyState, ErrorState, Skeleton } from '@/components/ui/States';
import { useDevSession } from '@/context/DevSessionContext';
import { displayUsername } from '@/lib/formatters';
import type { Account, Employee } from '@/types/api';

const employeeSchema = z.object({ name: z.string().trim().min(2, 'Введите имя сотрудника').max(200), position: z.string().trim().max(200) });
type EmployeeFormValues = z.infer<typeof employeeSchema>;

const inviteSchema = z.object({
  email: z.string().trim().email('Введите корректный email').max(255),
});
type InviteFormValues = z.infer<typeof inviteSchema>;

function InviteManagerDialog({
  employee,
  isAuthenticated,
  onOpenAuth,
  onClose,
}: {
  employee: Employee;
  isAuthenticated: boolean;
  onOpenAuth: () => void;
  onClose: () => void;
}) {
  const { showToast } = useToast();
  const { register, handleSubmit, formState: { errors } } = useForm<InviteFormValues>({
    resolver: zodResolver(inviteSchema),
    defaultValues: { email: '' },
  });
  const mutation = useMutation({
    mutationFn: (values: InviteFormValues) =>
      inviteManager({ email: values.email, employee_id: employee.id }),
    onSuccess: () => {
      showToast('Приглашение отправлено');
      onClose();
    },
  });
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !mutation.isPending) onClose();
      }}
      title={`Пригласить сотрудника: ${employee.name}`}
      description="Сотрудник получит ссылку на почту и сам задаст пароль."
    >
      {!isAuthenticated ? (
        <div className="space-y-4 p-5">
          <p className="rounded-lg border border-amber-200 bg-amber-50 p-3 text-xs leading-5 text-amber-900">
            Войдите под учётной записью владельца, чтобы отправить приглашение.
          </p>
          <div className="flex justify-end gap-2">
            <Button variant="ghost" onClick={onClose}>Закрыть</Button>
            <Button onClick={() => { onClose(); onOpenAuth(); }}>Войти как владелец</Button>
          </div>
        </div>
      ) : (
        <form className="space-y-4 p-5" onSubmit={handleSubmit((values) => mutation.mutate(values))}>
          <label className="block text-xs font-medium text-stone-600">
            Email менеджера
            <Input className="mt-2" type="email" placeholder="manager@company.ru" {...register('email')} />
            {errors.email && <span className="mt-1 block text-red-600">{errors.email.message}</span>}
          </label>
          <p className="text-xs text-stone-600">
            Укажите свободный адрес электронной почты. Новое приглашение отменит прежнюю ссылку этого сотрудника.
          </p>
          {mutation.isError && <ErrorState description={mutation.error.message} />}
          <div className="flex justify-end gap-2 border-t border-stone-200 pt-4">
            <Button variant="ghost" onClick={onClose} disabled={mutation.isPending}>Отмена</Button>
            <Button type="submit" disabled={mutation.isPending}>
              {mutation.isPending ? 'Отправляем…' : 'Отправить приглашение'}
            </Button>
          </div>
        </form>
      )}
    </Dialog>
  );
}

function EmployeeFormDialog({ companyId, employee, employees, open, onOpenChange }: { companyId: number; employee?: Employee; employees: Employee[]; open: boolean; onOpenChange: (open: boolean) => void }) {
  const queryClient = useQueryClient();
  const { showToast } = useToast();
  const { register, handleSubmit, reset, formState: { errors } } = useForm<EmployeeFormValues>({ resolver: zodResolver(employeeSchema), defaultValues: { name: employee?.name ?? '', position: employee?.position ?? '' } });
  const mutation = useMutation<Employee | { status: string }, Error, EmployeeFormValues>({
    mutationFn: (values: EmployeeFormValues) => employee ? updateEmployee(companyId, employee.id, values) : createEmployee(companyId, values),
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: queryKeys.employees(companyId) });
      showToast(employee ? 'Сотрудник обновлён' : 'Сотрудник создан');
      onOpenChange(false);
    },
  });
  const changeOpen = (value: boolean) => {
    onOpenChange(value);
    if (!value) {
      reset({ name: '', position: '' });
      mutation.reset();
    }
  };
  return (
    <Dialog open={open} onOpenChange={changeOpen} title={employee ? 'Редактировать сотрудника' : 'Добавить сотрудника'} description="Имя и должность используются в чатах, аккаунтах и отчётах">
      <form className="space-y-4 p-5" onSubmit={handleSubmit((values) => mutation.mutate(values))}>
        <label className="block text-xs font-medium text-stone-600">Имя и фамилия<Input className="mt-2" placeholder="Анна Ковалёва" autoComplete="name" {...register('name')} />{errors.name && <span className="mt-1 block text-red-600">{errors.name.message}</span>}</label>
        <label className="block text-xs font-medium text-stone-600">Должность<Input className="mt-2" placeholder="Менеджер по продажам" {...register('position')} /></label>
        {mutation.isError && <ErrorState description={mutation.error.message} />}
        <div className="flex justify-end gap-2 border-t border-stone-200 pt-4"><Button variant="ghost" onClick={() => changeOpen(false)}>Отмена</Button><Button type="submit" disabled={mutation.isPending}>{mutation.isPending ? 'Сохраняем…' : 'Сохранить'}</Button></div>
      </form>
      <span className="sr-only">Всего сотрудников: {employees.length}</span>
    </Dialog>
  );
}

function DeactivateDialog({ companyId, employee, accounts, employees, ownerEmployeeId, onClose }: {
  companyId: number;
  employee: Employee;
  accounts: Account[];
  employees: Employee[];
  ownerEmployeeId: number | null;
  onClose: () => void;
}) {
  const queryClient = useQueryClient();
  const { showToast } = useToast();
  const linked = accounts.filter((account) => account.employee_id === employee.id);
  const candidates = employees.filter((item) => item.is_active && item.id !== employee.id);
  const [selections, setSelections] = useState<Record<number, string>>({});
  const canSubmit = linked.every((account) =>
    candidates.some((candidate) => String(candidate.id) === selections[account.id]),
  );
  const mutation = useMutation({
    mutationFn: () => deactivateEmployee(companyId, employee.id, linked.map((account) => ({
      account_id: account.id,
      employee_id: Number(selections[account.id]),
    }))),
    onSuccess: async () => {
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: queryKeys.employees(companyId) }),
        queryClient.invalidateQueries({ queryKey: queryKeys.accounts(companyId) }),
        queryClient.invalidateQueries({ queryKey: queryKeys.chatLists(companyId) }),
        queryClient.invalidateQueries({ queryKey: ['analytics'] }),
      ]);
      showToast('Сотрудник деактивирован. История сохранена');
      onClose();
    },
  });
  const transferStatus = mutation.error instanceof ApiError ? mutation.error.status : undefined;
  const transferError = transferStatus === 400
    ? 'Проверьте получателей. Откройте форму заново и выберите активного сотрудника для каждого аккаунта.'
    : transferStatus === 409 || transferStatus === 404
      ? 'Откройте форму заново, чтобы обновить список аккаунтов и ответственных.'
      : mutation.error?.message ?? 'Повторите попытку позже.';

  return (
    <Dialog
      open
      onOpenChange={(open) => { if (!open && !mutation.isPending) onClose(); }}
      title={`Деактивировать: ${employee.name}`}
      description="Подключение Telegram, история переписок и метрики сохранятся"
    >
      <div className="space-y-4 p-5">
        {linked.length > 0 ? (
          <div className="space-y-3">
            <p className="text-sm text-stone-600">Выберите ответственного за каждый аккаунт. Передача и деактивация выполняются вместе.</p>
            {candidates.length === 0 && <p className="text-sm text-amber-800">Сначала добавьте активного сотрудника.</p>}
            {linked.map((account) => (
              <div key={account.id} className="rounded-lg border border-stone-200 p-3">
                <label htmlFor={`handover-employee-${account.id}`} className="text-sm font-medium text-stone-800">
                  Ответственный за {account.username ? displayUsername(account.username) : account.phone}
                </label>
                <Select
                  id={`handover-employee-${account.id}`}
                  className="mt-2 w-full"
                  value={selections[account.id] ?? ''}
                  disabled={mutation.isPending || candidates.length === 0}
                  onChange={(event) => setSelections((current) => ({ ...current, [account.id]: event.target.value }))}
                >
                  <option value="">Выберите сотрудника</option>
                  {candidates.map((candidate) => (
                    <option key={candidate.id} value={candidate.id}>
                      {candidate.id === ownerEmployeeId ? `Временно на себя — ${candidate.name}` : candidate.name}
                    </option>
                  ))}
                </Select>
              </div>
            ))}
          </div>
        ) : <p className="text-sm leading-6 text-stone-600">За сотрудником не закреплены аккаунты. Деактивацию можно выполнить сразу.</p>}
        {mutation.error && (
          <ErrorState
            title="Не удалось завершить операцию"
            description={transferError}
          />
        )}
        <div className="flex justify-end gap-2 border-t border-stone-200 pt-4">
          <Button variant="ghost" onClick={onClose} disabled={mutation.isPending}>Отмена</Button>
          <Button variant="danger" disabled={mutation.isPending || !canSubmit} onClick={() => mutation.mutate()}>
            <UserRoundX className="size-4" />
            {mutation.isPending ? 'Выполняем…' : linked.length ? 'Передать и деактивировать' : 'Деактивировать'}
          </Button>
        </div>
      </div>
    </Dialog>
  );
}

const accountPlural = new Intl.PluralRules('ru');

function accountCount(count: number) {
  const form = accountPlural.select(count);
  return `${count} ${form === 'one' ? 'аккаунт' : form === 'few' ? 'аккаунта' : 'аккаунтов'}`;
}

export function EmployeesPage() {
  const { session, authUser, isAuthenticated, setAuthDialogOpen } = useDevSession();
  const ownerEmployeeId = authUser?.role === 'owner' ? authUser.employee_id : null;
  const { showToast } = useToast();
  const employeesQuery = useEmployees(session.companyId);
  const accountsQuery = useAccounts(session.companyId);
  const [showArchived, setShowArchived] = useState(false);
  const [formOpen, setFormOpen] = useState(false);
  const [editing, setEditing] = useState<Employee | undefined>();
  const [inviting, setInviting] = useState<Employee | undefined>();
  const [deactivating, setDeactivating] = useState<Employee | undefined>();
  const [deactivationAccounts, setDeactivationAccounts] = useState<Account[]>([]);
  const [deactivationBusyId, setDeactivationBusyId] = useState<number | undefined>();
  const employees = (employeesQuery.data ?? []).filter((employee) => showArchived || employee.is_active);
  const prepareDeactivation = async (employee: Employee) => {
    setDeactivationBusyId(employee.id);
    try {
      const [freshAccounts, freshEmployees] = await Promise.all([accountsQuery.refetch(), employeesQuery.refetch()]);
      if (freshAccounts.error) throw freshAccounts.error;
      if (freshEmployees.error) throw freshEmployees.error;
      setDeactivationAccounts(freshAccounts.data ?? []);
      setDeactivating(employee);
    } catch (error) {
      showToast(`Не удалось обновить аккаунты и сотрудников: ${error instanceof Error ? error.message : 'ошибка сервера'}`, 'error');
    } finally {
      setDeactivationBusyId(undefined);
    }
  };
  return (
    <div className="mx-auto max-w-6xl space-y-5 p-4 sm:p-6">
      <section className="flex flex-col justify-between gap-4 sm:flex-row sm:items-end"><div><p className="text-xs font-medium text-blue-600">Команда</p><h2 className="mt-1 font-display text-3xl font-medium text-stone-950">Сотрудники</h2><p className="mt-1 text-sm text-stone-500">Ответственные за аккаунты и рабочие диалоги</p></div><Button onClick={() => { setEditing(undefined); setFormOpen(true); }}><Plus className="size-4" /> Добавить сотрудника</Button></section>
      <label className="flex w-fit cursor-pointer items-center gap-2 text-xs text-stone-600"><input type="checkbox" className="size-4 accent-blue-600" checked={showArchived} onChange={(event) => setShowArchived(event.target.checked)} /> Показать деактивированных</label>
      {employeesQuery.isError ? <ErrorState description={employeesQuery.error.message} onRetry={() => void employeesQuery.refetch()} /> : employeesQuery.isLoading ? <Skeleton className="h-64" /> : employees.length === 0 ? <EmptyState icon={UsersRound} title="Сотрудники не найдены" description={showArchived ? 'Добавьте первого сотрудника' : 'Активных сотрудников нет. Включите отображение архива или добавьте нового.'} /> : (
        <div className="overflow-hidden rounded-xl border border-stone-200 bg-white"><ul className="divide-y divide-stone-100">{employees.map((employee) => {
          const linked = (accountsQuery.data ?? []).filter((account) => account.employee_id === employee.id);
          const canDeactivate = employee.is_active && employee.id !== ownerEmployeeId;
          return <li key={employee.id} className="flex flex-col gap-4 p-4 sm:flex-row sm:flex-wrap sm:items-center sm:px-5"><div className="flex min-w-0 items-center gap-3 sm:flex-[1_1_16rem]"><span className="grid size-10 shrink-0 place-items-center rounded-lg bg-stone-100 font-display text-sm font-medium text-stone-600">{employee.name.slice(0, 1).toUpperCase()}</span><div className="min-w-0"><p className="[overflow-wrap:anywhere] text-sm font-medium text-stone-900">{employee.name}</p><p className="mt-0.5 [overflow-wrap:anywhere] text-xs text-stone-500">{employee.position || 'Должность не указана'}</p></div></div><div className="flex items-center gap-2"><Badge className={employee.is_active ? 'border-emerald-200 bg-emerald-50 text-emerald-700' : 'border-stone-200 bg-stone-100 text-stone-500'}>{employee.is_active ? 'Активен' : 'Деактивирован'}</Badge><span className="text-xs tabular-nums text-stone-500">{accountCount(linked.length)}</span></div><div className="flex flex-wrap gap-2">{employee.is_active && <Button variant="secondary" size="sm" onClick={() => setInviting(employee)}><KeyRound className="size-4" /> Выдать доступ</Button>}<Button variant="ghost" size="sm" onClick={() => { setEditing(employee); setFormOpen(true); }}><Pencil className="size-4" /> Изменить</Button>{canDeactivate && <Button variant="ghost" size="sm" className="text-red-600 hover:bg-red-50 hover:text-red-700" onClick={() => void prepareDeactivation(employee)} disabled={deactivationBusyId === employee.id}><UserRoundX className="size-4" /> Деактивировать</Button>}</div></li>;
        })}</ul></div>
      )}
      <p className="text-xs text-stone-500">Переписки и аналитика остаются в истории после деактивации</p>
      <EmployeeFormDialog key={`${editing?.id ?? 'new'}-${formOpen}`} companyId={session.companyId} employee={editing} employees={employeesQuery.data ?? []} open={formOpen} onOpenChange={setFormOpen} />
      {inviting && (
        <InviteManagerDialog
          key={inviting.id}
          employee={inviting}
          isAuthenticated={isAuthenticated}
          onOpenAuth={() => setAuthDialogOpen(true)}
          onClose={() => setInviting(undefined)}
        />
      )}
      {deactivating && (
        <DeactivateDialog
          key={deactivating.id}
          companyId={session.companyId}
          employee={deactivating}
          accounts={deactivationAccounts}
          employees={employeesQuery.data ?? []}
          ownerEmployeeId={ownerEmployeeId}
          onClose={() => { setDeactivating(undefined); setDeactivationAccounts([]); void accountsQuery.refetch(); }}
        />
      )}
    </div>
  );
}
