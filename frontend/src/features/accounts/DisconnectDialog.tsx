import { useMutation, useQueryClient } from '@tanstack/react-query';
import { Unplug } from 'lucide-react';
import { disconnectAccount } from '@/api/accounts';
import { queryKeys } from '@/api/queryKeys';
import { useToast } from '@/components/feedback/ToastProvider';
import { Button } from '@/components/ui/Button';
import { Dialog } from '@/components/ui/Dialog';
import { ErrorState } from '@/components/ui/States';
import { displayUsername } from '@/lib/formatters';
import type { Account } from '@/types/api';

export function DisconnectDialog({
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
