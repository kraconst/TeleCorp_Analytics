import { useMutation, useQueryClient } from '@tanstack/react-query';
import { useState } from 'react';
import { useNavigate } from 'react-router-dom';
import { createAccount } from '@/api/accounts';
import { minutesToDuration } from '@/api/adapters';
import { inviteManager } from '@/api/auth';
import { updateCompany } from '@/api/company';
import { createEmployee } from '@/api/employees';
import { useAccounts, useCompany, useEmployees, useTags } from '@/api/hooks';
import { queryKeys } from '@/api/queryKeys';
import { createTag, type TagFormValues } from '@/api/tags';
import { Button } from '@/components/ui/Button';
import { Dialog } from '@/components/ui/Dialog';
import { Input } from '@/components/ui/Input';
import { Select } from '@/components/ui/Select';
import { ErrorState, LoadingState } from '@/components/ui/States';
import { AccountConnectDialog } from '@/features/accounts/AccountConnectDialog';
import { TagCatalog } from '@/features/chats/ChatTags';
import type { Account, AuthUser, Company, CompanyPatch, Employee } from '@/types/api';
import { AlertRulesSetup } from './AlertRulesSetup';
import { FirstImportStep, useFirstImport } from './firstImport';

const steps = [
  'Компания',
  'Сотрудники',
  'Подключение Telegram',
  'Первый импорт',
  'Теги и алерты',
  'Часовой пояс и порог ответа',
  'Завершение настройки',
];

export interface OnboardingProgress {
  step: number;
  accountId: number | null;
  employeeId?: number | null;
  complete: boolean;
}

const fieldClass = 'block space-y-2 text-sm font-medium text-stone-700';

function CompanyStep({ company, onNext, advanced = false }: {
  company: Company;
  onNext: () => void;
  advanced?: boolean;
}) {
  const queryClient = useQueryClient();
  const [name, setName] = useState(company.name);
  const [timezone, setTimezone] = useState(company.timezone);
  const [threshold, setThreshold] = useState(Math.max(1, Math.round(company.noReplyThresholdMinutes)));
  const save = useMutation({
    mutationFn: (patch: CompanyPatch) => updateCompany(company.id, patch),
    onSuccess: (updated) => {
      queryClient.setQueryData(queryKeys.company(updated.id), updated);
      void queryClient.invalidateQueries({ queryKey: queryKeys.alertsAll(updated.id) });
      void queryClient.invalidateQueries({ queryKey: queryKeys.dashboardRanges(updated.id) });
      onNext();
    },
  });
  const timezones = advanced
    ? [...new Set(['UTC', company.timezone, ...(Intl.supportedValuesOf?.('timeZone') ?? ['Europe/Moscow'])])]
    : [];

  return (
    <form className="space-y-4" onSubmit={(event) => {
      event.preventDefault();
      if (advanced) {
        save.mutate({ timezone: timezone.trim(), no_reply_threshold: minutesToDuration(threshold) });
      } else if (name.trim() !== company.name) {
        save.mutate({ name: name.trim() });
      } else {
        onNext();
      }
    }}>
      {advanced ? (
        <>
          <label className={fieldClass}>
            Часовой пояс
            <Input list="onboarding-timezones" required maxLength={64} value={timezone} onChange={(event) => setTimezone(event.target.value)} />
          </label>
          <datalist id="onboarding-timezones">
            {timezones.map((zone) => <option key={zone} value={zone} />)}
          </datalist>
          <label className={fieldClass}>
            Порог ожидания ответа, минут
            <Input type="number" required min={1} max={10080} value={Number.isFinite(threshold) ? threshold : ''} onChange={(event) => setThreshold(event.target.valueAsNumber)} />
          </label>
        </>
      ) : (
        <label className={fieldClass}>
          Название компании
          <Input required maxLength={255} value={name} onChange={(event) => setName(event.target.value)} />
        </label>
      )}
      {save.isError && <ErrorState title="Не удалось сохранить настройки" description={save.error.message} />}
      <div className="flex flex-wrap justify-end gap-2">
        {advanced && <Button variant="ghost" disabled={save.isPending} onClick={onNext}>Оставить текущие значения</Button>}
        <Button type="submit" disabled={save.isPending || (advanced ? !timezone.trim() : !name.trim())}>
          {save.isPending ? 'Сохраняем…' : 'Продолжить'}
        </Button>
      </div>
    </form>
  );
}

function EmployeesStep({ companyId, ownerEmployeeId, employees, onNext }: {
  companyId: number;
  ownerEmployeeId: number | null;
  employees: Employee[];
  onNext: () => void;
}) {
  const queryClient = useQueryClient();
  const [name, setName] = useState('');
  const [position, setPosition] = useState('');
  const [inviteeId, setInviteeId] = useState<number>();
  const [email, setEmail] = useState('');
  const colleagues = employees.filter((employee) => employee.is_active && employee.id !== ownerEmployeeId);
  const invitee = colleagues.find((employee) => employee.id === inviteeId);
  const invite = useMutation({
    mutationFn: (employeeId: number) => inviteManager({ employee_id: employeeId, email: email.trim() }),
    onSuccess: () => setEmail(''),
  });
  function selectInvitee(id?: number) {
    setInviteeId(id);
    setEmail('');
    invite.reset();
  }
  const create = useMutation({
    mutationFn: () => createEmployee(companyId, { name: name.trim(), position: position.trim() }),
    onSuccess: (employee) => {
      setName('');
      setPosition('');
      selectInvitee(employee.id);
      void queryClient.invalidateQueries({ queryKey: queryKeys.employees(companyId) });
    },
  });
  const busy = create.isPending || invite.isPending;
  return (
    <div className="space-y-4">
      <p className="text-sm text-stone-600">Добавьте сотрудников сейчас или вернитесь к этому после настройки.</p>
      <form className="grid gap-3 sm:grid-cols-2" onSubmit={(event) => {
        event.preventDefault();
        if (!busy && name.trim()) create.mutate();
      }}>
        <label className={fieldClass}>
          Имя сотрудника
          <Input required maxLength={255} value={name} onChange={(event) => setName(event.target.value)} />
        </label>
        <label className={fieldClass}>
          Должность
          <Input maxLength={255} value={position} onChange={(event) => setPosition(event.target.value)} />
        </label>
        <div className="sm:col-span-2">
          <Button type="submit" variant="secondary" disabled={busy || !name.trim()}>Добавить сотрудника</Button>
        </div>
      </form>
      {create.isError && <ErrorState title="Не удалось добавить сотрудника" description={create.error.message} />}
      {colleagues.length > 0 && (
        <form className="space-y-3 border-t border-stone-200 pt-4" onSubmit={(event) => {
          event.preventDefault();
          if (!busy && invitee && email.trim()) invite.mutate(invitee.id);
        }}>
          <h3 className="text-sm font-medium">Приглашение сотрудника</h3>
          <div className="grid gap-3 sm:grid-cols-2">
            <label className={fieldClass}>
              Сотрудник для приглашения
              <Select className="w-full" disabled={busy} value={invitee?.id ?? ''}
                onChange={(event) => selectInvitee(Number(event.target.value) || undefined)}>
                <option value="">Выберите сотрудника</option>
                {colleagues.map((employee) => <option key={employee.id} value={employee.id}>{employee.name}</option>)}
              </Select>
            </label>
            <label className={fieldClass}>
              Email сотрудника
              <Input type="email" required maxLength={255} disabled={busy || !invitee} value={email} onChange={(event) => {
                setEmail(event.target.value);
                if (!invite.isIdle) invite.reset();
              }} />
            </label>
          </div>
          {invite.isError && <ErrorState title="Не удалось отправить приглашение" description={invite.error.message} />}
          {invite.isSuccess && <p className="text-sm text-emerald-700" role="status">Приглашение отправлено</p>}
          <Button type="submit" variant="secondary" disabled={!invitee || busy || !email.trim()}>
            Отправить приглашение
          </Button>
        </form>
      )}
      <div className="flex justify-end">
        <Button onClick={onNext} disabled={busy}>
          {colleagues.length ? 'Продолжить' : 'Продолжить без сотрудников'}
        </Button>
      </div>
    </div>
  );
}

function TelegramStep({ owner, accounts, employees, selected, employeeId, onEmployeeChange, onSelect, onConnect, onNext }: {
  owner: AuthUser;
  accounts: Account[];
  employees: Employee[];
  selected: Account | undefined;
  employeeId: number | null | undefined;
  onEmployeeChange: (id: number | null) => void;
  onSelect: (id: number | null) => void;
  onConnect: (account: Account) => void;
  onNext: () => void;
}) {
  const queryClient = useQueryClient();
  const [phone, setPhone] = useState('');
  const activeEmployees = employees.filter((employee) => employee.is_active);
  // A saved assignee may have left the company. Require a new explicit choice then.
  const requestedId = employeeId === undefined ? owner.employee_id ?? activeEmployees[0]?.id : employeeId;
  const assignee = activeEmployees.find((employee) => employee.id === requestedId);
  const create = useMutation({
    mutationFn: (id: number) => createAccount(owner.company_id, { phone: phone.trim(), employee_id: id }),
    onSuccess: (account) => {
      queryClient.setQueryData<Account[]>(queryKeys.accounts(owner.company_id), (known) => [...(known ?? []), account]);
      void queryClient.invalidateQueries({ queryKey: queryKeys.accounts(owner.company_id) });
      onSelect(account.id);
      onConnect(account);
    },
  });
  return (
    <div className="space-y-4">
      {accounts.length > 0 && (
        <label className={fieldClass}>
          Telegram-аккаунт
          <Select className="w-full" disabled={create.isPending} value={selected?.id ?? ''} onChange={(event) => onSelect(Number(event.target.value) || null)}>
            <option value="">Добавить новый аккаунт</option>
            {accounts.map((account) => <option key={account.id} value={account.id}>{account.phone}</option>)}
          </Select>
        </label>
      )}
      {!selected ? (
        <form className="space-y-4" onSubmit={(event) => {
          event.preventDefault();
          if (assignee && !create.isPending) create.mutate(assignee.id);
        }}>
          <label className={fieldClass}>
            Номер телефона
            <Input type="tel" autoComplete="tel" required minLength={5} maxLength={32} value={phone} onChange={(event) => setPhone(event.target.value)} />
          </label>
          <label className={fieldClass}>
            Ответственный
            <Select className="w-full" disabled={create.isPending} value={assignee?.id ?? ''} onChange={(event) => onEmployeeChange(Number(event.target.value) || null)} required>
              <option value="">Выберите сотрудника</option>
              {activeEmployees.map((employee) => <option key={employee.id} value={employee.id}>{employee.name}</option>)}
            </Select>
          </label>
          {create.isError && <ErrorState title="Не удалось создать аккаунт" description={create.error.message} />}
          <div className="flex justify-end">
            <Button type="submit" disabled={create.isPending || !assignee}>
              Создать и подключить
            </Button>
          </div>
        </form>
      ) : (
        <div className="space-y-3">
          <p className="text-sm text-stone-600">
            {selected.status === 'active'
              ? 'Аккаунт подключён. Первый импорт выполняется автоматически.'
              : 'Выберите вход по QR-коду или по телефону. К подключению можно вернуться позже.'}
          </p>
          <div className="flex justify-end">
            {selected.status === 'active'
              ? <Button onClick={onNext}>Перейти к импорту</Button>
              : <Button onClick={() => onConnect(selected)}>Подключить Telegram</Button>}
          </div>
        </div>
      )}
    </div>
  );
}

const starterTags: TagFormValues[] = [
  { name: 'Новый запрос', color: 'blue' },
  { name: 'Нужен ответ', color: 'amber' },
];

function TagsAndAlertsStep({ companyId, onNext }: { companyId: number; onNext: () => void }) {
  const queryClient = useQueryClient();
  const tags = useTags(companyId);
  const missing = starterTags.filter((preset) => !tags.data?.some((tag) => (
    tag.name.toLowerCase() === preset.name.toLowerCase()
  )));
  const apply = useMutation({
    mutationFn: async () => {
      for (const preset of missing) {
        await createTag(companyId, preset);
      }
    },
    onSettled: () => queryClient.invalidateQueries({ queryKey: queryKeys.tags(companyId) }),
  });
  return (
    <div className="space-y-4">
      <p className="text-sm text-stone-600">Добавьте теги «Новый запрос» и «Нужен ответ» или создайте свои в справочнике.</p>
      <div className="flex flex-wrap gap-2">
        <Button variant="secondary" size="sm" disabled={!tags.isSuccess || !missing.length || apply.isPending} onClick={() => apply.mutate()}>
          {tags.isSuccess && !missing.length ? 'Готовый набор добавлен' : 'Добавить готовый набор'}
        </Button>
        <TagCatalog companyId={companyId} />
      </div>
      {tags.isError && <ErrorState description={tags.error.message} onRetry={() => void tags.refetch()} />}
      {apply.isError && <ErrorState title="Не удалось добавить все теги" description={apply.error.message} />}
      <AlertRulesSetup companyId={companyId} onNext={onNext} continueDisabled={apply.isPending} />
    </div>
  );
}

export function OnboardingWizard({ owner, progress, onProgress, onClose }: {
  owner: AuthUser;
  progress: OnboardingProgress;
  onProgress: (progress: OnboardingProgress) => void;
  onClose: () => void;
}) {
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const company = useCompany(owner.company_id);
  const employees = useEmployees(owner.company_id, progress.step === 1 || progress.step === 2);
  const importStep = progress.step === 3 || progress.step === 6;
  const accounts = useAccounts(owner.company_id, progress.step === 2 || ((importStep || progress.step === 4) && progress.accountId !== null));
  const firstImport = useFirstImport(owner.company_id, importStep ? progress.accountId : null);
  const [connecting, setConnecting] = useState<Account>();
  const selected = accounts.data?.find((account) => account.id === progress.accountId);
  const previousStep = progress.step === 4 && selected?.status !== 'active' ? 2 : progress.step - 1;
  const goToStep = (step: number) => onProgress({ ...progress, step, complete: false });
  const next = () => goToStep(progress.step + 1);
  const close = () => {
    onProgress(progress);
    onClose();
  };
  const finish = () => {
    onProgress({ ...progress, complete: true });
    void queryClient.invalidateQueries({ queryKey: queryKeys.dashboardRanges(owner.company_id) });
    void queryClient.invalidateQueries({ queryKey: queryKeys.accountRatingRanges(owner.company_id) });
    void queryClient.invalidateQueries({ queryKey: queryKeys.alertsAll(owner.company_id) });
    void queryClient.invalidateQueries({ queryKey: queryKeys.chatLists(owner.company_id) });
    void queryClient.invalidateQueries({ queryKey: queryKeys.accounts(owner.company_id) });
    onClose();
    navigate('/dashboard');
  };

  function content() {
    switch (progress.step) {
      case 0:
      case 5:
        if (company.isError) return <ErrorState description={company.error.message} onRetry={() => void company.refetch()} />;
        return company.data
          ? <CompanyStep key={progress.step} company={company.data} advanced={progress.step === 5} onNext={next} />
          : <LoadingState />;
      case 1:
        if (employees.isError) return <ErrorState description={employees.error.message} onRetry={() => void employees.refetch()} />;
        return employees.data ? <EmployeesStep companyId={owner.company_id} ownerEmployeeId={owner.employee_id} employees={employees.data} onNext={next} /> : <LoadingState />;
      case 2:
        if (employees.isError) return <ErrorState description={employees.error.message} onRetry={() => void employees.refetch()} />;
        if (accounts.isError) return <ErrorState description={accounts.error.message} onRetry={() => void accounts.refetch()} />;
        return employees.data && accounts.data ? (
          <TelegramStep owner={owner} employees={employees.data} accounts={accounts.data} selected={selected}
            employeeId={progress.employeeId} onEmployeeChange={(employeeId) => onProgress({ ...progress, employeeId })}
            onSelect={(accountId) => onProgress({ ...progress, accountId })} onConnect={setConnecting} onNext={next} />
        ) : <LoadingState />;
      case 3:
      case 6:
        if (progress.accountId !== null) {
          if (accounts.isError) return <ErrorState title="Не удалось проверить аккаунт" description={accounts.error.message} onRetry={() => void accounts.refetch()} />;
          if (!accounts.data) return <LoadingState label="Проверяем Telegram-аккаунт…" />;
          if (!selected) return <Button onClick={() => goToStep(2)}>Выбрать другой аккаунт</Button>;
        }
        return (
          <FirstImportStep
            companyId={owner.company_id}
            accountId={progress.accountId}
            query={firstImport}
            accountActive={selected?.status === 'active'}
            onReconnect={selected ? () => setConnecting(selected) : undefined}
            onNext={progress.step === 6 ? finish : next}
            onChooseAccount={() => goToStep(2)}
            final={progress.step === 6}
          />
        );
      case 4:
        return <TagsAndAlertsStep companyId={owner.company_id} onNext={next} />;
    }
  }

  return (
    <>
      <Dialog open={!connecting} onOpenChange={(open) => { if (!open) close(); }} title="Настройка компании"
        description={`Шаг ${progress.step + 1} из ${steps.length}. ${steps[progress.step]}`}>
        <div className="space-y-5 p-5">
          {content()}
          <div className="flex flex-wrap justify-between gap-2 border-t border-stone-200 pt-4">
            {progress.step > 0 ? <Button variant="ghost" onClick={() => goToStep(previousStep)}>Назад</Button> : <span />}
            {progress.step === 2 && selected?.status !== 'active' && (
              <Button variant="ghost" onClick={() => goToStep(4)}>Подключить Telegram позже</Button>
            )}
            <Button variant="ghost" onClick={close}>Закрыть и продолжить позже</Button>
          </div>
        </div>
      </Dialog>
      <AccountConnectDialog key={connecting?.id ?? 'closed'} companyId={owner.company_id} account={connecting} onClose={() => {
        setConnecting(undefined);
        void accounts.refetch();
        void queryClient.invalidateQueries({ queryKey: queryKeys.firstImports(owner.company_id) });
      }} />
    </>
  );
}
