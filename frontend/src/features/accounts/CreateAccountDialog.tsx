import { zodResolver } from '@hookform/resolvers/zod';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { Send } from 'lucide-react';
import { useForm } from 'react-hook-form';
import { z } from 'zod';
import { createAccount } from '@/api/accounts';
import { queryKeys } from '@/api/queryKeys';
import { useToast } from '@/components/feedback/ToastProvider';
import { Button } from '@/components/ui/Button';
import { Dialog } from '@/components/ui/Dialog';
import { Input } from '@/components/ui/Input';
import { Select } from '@/components/ui/Select';
import { ErrorState } from '@/components/ui/States';
import type { Account, Employee } from '@/types/api';

const accountSchema = z.object({
  phone: z.string().trim().min(5, 'Введите номер телефона').max(32),
  username: z.string().trim().max(64),
  employee_id: z.number().int().positive('Выберите сотрудника'),
});
type AccountFormValues = z.infer<typeof accountSchema>;

export function CreateAccountDialog({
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
