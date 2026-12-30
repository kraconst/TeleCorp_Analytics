import { useMutation, useQueryClient } from '@tanstack/react-query';
import { useState } from 'react';
import { assignAccount } from '@/api/accounts';
import { queryKeys } from '@/api/queryKeys';
import { useToast } from '@/components/feedback/ToastProvider';
import { Button } from '@/components/ui/Button';
import { Dialog } from '@/components/ui/Dialog';
import { Select } from '@/components/ui/Select';
import { ErrorState } from '@/components/ui/States';
import { displayUsername } from '@/lib/formatters';
import type { Account, Employee } from '@/types/api';

export function ReassignDialog({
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
