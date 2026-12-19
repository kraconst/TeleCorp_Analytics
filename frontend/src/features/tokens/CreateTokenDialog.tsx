import { zodResolver } from '@hookform/resolvers/zod';
import { Copy } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';
import { useForm } from 'react-hook-form';
import { z } from 'zod';
import { createToken } from '@/api/tokens';
import { useToast } from '@/components/feedback/ToastProvider';
import { Button } from '@/components/ui/Button';
import { Dialog } from '@/components/ui/Dialog';
import { Input } from '@/components/ui/Input';
import { ErrorState } from '@/components/ui/States';
import type { CreatedApiToken } from '@/types/api';
import { createTokenErrorText, formatTokenDate } from './tokenUtils';

const MAX_NAME_LENGTH = 128;
const DEFAULT_LIFETIME_DAYS = 30;
const daysMessage = 'Укажите целое число дней, не меньше 1';

const tokenSchema = z.object({
  name: z
    .string()
    .trim()
    .min(1, 'Введите название токена')
    // The API counts Unicode code points, not UTF-16 units.
    .refine((value) => [...value].length <= MAX_NAME_LENGTH, `Не больше ${MAX_NAME_LENGTH} символов`),
  days: z.number(daysMessage).int(daysMessage).min(1, daysMessage),
});
type TokenFormValues = z.infer<typeof tokenSchema>;

function CreatedToken({ created, onClose }: { created: CreatedApiToken; onClose: () => void }) {
  const { showToast } = useToast();
  const [copyFailed, setCopyFailed] = useState(false);
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(created.token);
      setCopyFailed(false);
      showToast('Токен скопирован');
    } catch {
      setCopyFailed(true);
    }
  };
  return (
    <div className="space-y-4 p-5">
      <p className="rounded-lg border border-amber-200 bg-amber-50 p-3 text-sm leading-5 text-amber-900">
        Скопируйте токен сейчас. После закрытия этого окна посмотреть его снова нельзя.
      </p>
      <div>
        <p className="text-xs font-medium text-stone-600">Токен «{created.name}»</p>
        {/* Not an input: browsers can save the values of form fields. */}
        <code className="mt-2 block select-all rounded-lg border border-stone-300 bg-stone-50 p-3 text-sm text-stone-900 [overflow-wrap:anywhere]">
          {created.token}
        </code>
        <p className="mt-2 text-xs text-stone-500">Действует до {formatTokenDate(created.expires_at)}</p>
      </div>
      {copyFailed && (
        <ErrorState title="Не удалось скопировать" description="Выделите токен и скопируйте его вручную." />
      )}
      <div className="flex justify-end gap-2 border-t border-stone-200 pt-4">
        <Button variant="ghost" onClick={onClose}>Готово</Button>
        <Button onClick={() => void copy()}><Copy className="size-4" aria-hidden="true" /> Скопировать токен</Button>
      </div>
    </div>
  );
}

/** Render it only while it is open: unmounting is what deletes the secret. */
export function CreateTokenDialog({ onChanged, onClose }: { onChanged: () => void; onClose: () => void }) {
  const [created, setCreated] = useState<CreatedApiToken | null>(null);
  const [error, setError] = useState<string | null>(null);
  const request = useRef<AbortController | null>(null);
  const { register, handleSubmit, formState: { errors, isSubmitting } } = useForm<TokenFormValues>({
    resolver: zodResolver(tokenSchema),
    defaultValues: { name: '', days: DEFAULT_LIFETIME_DAYS },
  });

  useEffect(() => () => request.current?.abort(), []);

  // useMutation is not used here: its cache would keep the secret after the dialog is closed.
  const submit = async ({ name, days }: TokenFormValues) => {
    const controller = new AbortController();
    request.current = controller;
    setError(null);
    try {
      const token = await createToken({ name, expires_in_days: days }, controller.signal);
      if (controller.signal.aborted) return;
      setCreated(token);
    } catch (reason) {
      if (controller.signal.aborted) return;
      setError(createTokenErrorText(reason));
    }
    // Also after an error: the token may exist even if its response was lost.
    onChanged();
  };

  return (
    <Dialog
      open
      onOpenChange={(open) => { if (!open && !isSubmitting) onClose(); }}
      // A stray click or Escape would lose the secret for good.
      dismissible={!created}
      title={created ? 'Токен создан' : 'Создать API-токен'}
      description={created ? 'Он показывается только один раз' : 'Токен даёт доступ только на чтение и с вашими правами'}
    >
      {created ? <CreatedToken created={created} onClose={onClose} /> : (
        <form className="space-y-4 p-5" noValidate onSubmit={(event) => void handleSubmit(submit)(event)}>
          <label className="block text-xs font-medium text-stone-600">
            Название
            <Input className="mt-2" placeholder="Claude Code на рабочем ноутбуке" autoComplete="off" aria-invalid={Boolean(errors.name)} {...register('name')} />
            {errors.name && <span className="mt-1 block text-red-600">{errors.name.message}</span>}
          </label>
          <label className="block text-xs font-medium text-stone-600">
            Срок действия, дней
            <Input className="mt-2" type="number" min={1} step={1} autoComplete="off" aria-invalid={Boolean(errors.days)} {...register('days', { valueAsNumber: true })} />
            {errors.days && <span className="mt-1 block text-red-600">{errors.days.message}</span>}
          </label>
          {error && <ErrorState title="Токен не получен" description={error} />}
          <div className="flex justify-end gap-2 border-t border-stone-200 pt-4">
            <Button variant="ghost" onClick={onClose} disabled={isSubmitting}>Отмена</Button>
            <Button type="submit" disabled={isSubmitting}>{isSubmitting ? 'Создаём…' : 'Создать'}</Button>
          </div>
        </form>
      )}
    </Dialog>
  );
}
