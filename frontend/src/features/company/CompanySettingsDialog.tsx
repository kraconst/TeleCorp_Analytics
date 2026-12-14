import { zodResolver } from '@hookform/resolvers/zod';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { useForm } from 'react-hook-form';
import { z } from 'zod';
import { minutesToDuration } from '@/api/adapters';
import { updateCompany } from '@/api/company';
import { useCompany } from '@/api/hooks';
import { queryKeys } from '@/api/queryKeys';
import { useToast } from '@/components/feedback/ToastProvider';
import { Button } from '@/components/ui/Button';
import { Dialog } from '@/components/ui/Dialog';
import { Input } from '@/components/ui/Input';
import { ErrorState, LoadingState } from '@/components/ui/States';
import { useDevSession } from '@/context/DevSessionContext';
import type { Company } from '@/types/api';

const companySchema = z.object({
  name: z.string().trim().min(1, 'Введите название компании').max(255),
  timezone: z.string().trim().min(1, 'Укажите часовой пояс').max(64),
  noReplyThresholdMinutes: z
    .number()
    .int('Укажите целое число минут')
    .min(1, 'Минимум 1 минута')
    .max(10080, 'Максимум 7 дней (10080 мин)'),
  maxTagsPerCompany: z.number().int().min(1).max(500),
  maxTagsPerChat: z.number().int().min(1).max(100),
});
type CompanyFormValues = z.infer<typeof companySchema>;

function CompanySettingsForm({
  company,
  onClose,
}: {
  company: Company;
  onClose: () => void;
}) {
  const queryClient = useQueryClient();
  const { showToast } = useToast();
  const {
    register,
    handleSubmit,
    formState: { dirtyFields, errors },
  } = useForm<CompanyFormValues>({
    resolver: zodResolver(companySchema),
    defaultValues: {
      name: company.name,
      timezone: company.timezone || 'Europe/Moscow',
      noReplyThresholdMinutes: Math.max(1, Math.round(company.noReplyThresholdMinutes)),
      maxTagsPerCompany: company.max_tags_per_company ?? 100,
      maxTagsPerChat: company.max_tags_per_chat ?? 20,
    },
  });

  const mutation = useMutation({
    mutationFn: (values: CompanyFormValues) =>
      updateCompany(company.id, {
        name: values.name,
        timezone: values.timezone,
        no_reply_threshold: minutesToDuration(values.noReplyThresholdMinutes),
        max_tags_per_company: dirtyFields.maxTagsPerCompany ? values.maxTagsPerCompany : undefined,
        max_tags_per_chat: dirtyFields.maxTagsPerChat ? values.maxTagsPerChat : undefined,
      }),
    onSuccess: async (updated) => {
      queryClient.setQueryData(queryKeys.company(company.id), updated);
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: queryKeys.chatLists(company.id) }),
        queryClient.invalidateQueries({ queryKey: queryKeys.alertsAll(company.id) }),
      ]);
      showToast('Настройки компании сохранены');
      onClose();
    },
  });

  return (
    <form className="space-y-4" onSubmit={handleSubmit((values) => mutation.mutate(values))}>
      <label className="block text-xs font-medium text-stone-600">
        Название компании
        <Input className="mt-2" placeholder="ООО Ромашка" {...register('name')} />
        {errors.name && <span className="mt-1 block text-red-600">{errors.name.message}</span>}
      </label>
      <label className="block text-xs font-medium text-stone-600">
        Часовой пояс <span className="font-normal text-stone-500">(например Europe/Moscow или UTC)</span>
        <Input className="mt-2" placeholder="Europe/Moscow" {...register('timezone')} />
        {errors.timezone && (
          <span className="mt-1 block text-red-600">{errors.timezone.message}</span>
        )}
      </label>
      <label className="block text-xs font-medium text-stone-600">
        Порог «без ответа» (минуты)
        <Input
          className="mt-2 tabular-nums"
          type="number"
          min={1}
          max={10080}
          {...register('noReplyThresholdMinutes', { valueAsNumber: true })}
        />
        {errors.noReplyThresholdMinutes && (
          <span className="mt-1 block text-red-600">
            {errors.noReplyThresholdMinutes.message}
          </span>
        )}
      </label>
      <div className="grid gap-3 sm:grid-cols-2">
        <label className="block text-xs font-medium text-stone-600">
          Лимит тегов в компании
          <Input className="mt-2" type="number" min={1} max={500} {...register('maxTagsPerCompany', { valueAsNumber: true })} />
          {errors.maxTagsPerCompany && <span className="mt-1 block text-red-600">Укажите от 1 до 500</span>}
        </label>
        <label className="block text-xs font-medium text-stone-600">
          Лимит тегов на чат
          <Input className="mt-2" type="number" min={1} max={100} {...register('maxTagsPerChat', { valueAsNumber: true })} />
          {errors.maxTagsPerChat && <span className="mt-1 block text-red-600">Укажите от 1 до 100</span>}
        </label>
      </div>
      {mutation.isError && <ErrorState description={mutation.error.message} />}
      <div className="flex justify-end gap-2 border-t border-stone-200 pt-4">
        <Button variant="ghost" onClick={onClose} disabled={mutation.isPending}>
          Отмена
        </Button>
        <Button type="submit" disabled={mutation.isPending}>
          {mutation.isPending ? 'Сохраняем…' : 'Сохранить'}
        </Button>
      </div>
    </form>
  );
}

export function CompanySettingsDialog({
  open,
  onOpenChange,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const { session } = useDevSession();
  const company = useCompany(session.companyId);

  return (
    <Dialog
      open={open}
      onOpenChange={onOpenChange}
      title="Настройки компании"
      description="Параметры текущего рабочего пространства"
    >
      <div className="p-5">
        {company.isLoading ? (
          <LoadingState />
        ) : company.isError ? (
          <ErrorState
            description={company.error.message}
            onRetry={() => void company.refetch()}
          />
        ) : company.data ? (
          <CompanySettingsForm
            key={`${company.data.id}-${company.data.name}-${company.data.timezone}-${company.data.noReplyThresholdMinutes}-${company.data.max_tags_per_company}-${company.data.max_tags_per_chat}`}
            company={company.data}
            onClose={() => onOpenChange(false)}
          />
        ) : null}
      </div>
    </Dialog>
  );
}
