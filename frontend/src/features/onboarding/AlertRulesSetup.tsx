import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useState } from 'react';
import { ApiError, apiRequest, withCompany } from '@/api/client';
import { queryKeys } from '@/api/queryKeys';
import { Button } from '@/components/ui/Button';
import { Input } from '@/components/ui/Input';
import { ErrorState, LoadingState } from '@/components/ui/States';

type RuleDraft = { name: string; condition: string };
type AlertRule = RuleDraft & { id: number; is_active: boolean };

const starterRules: RuleDraft[] = [
  { name: 'Запрос возврата', condition: 'Клиент просит вернуть деньги за товар или услугу.' },
  { name: 'Жалоба руководителю', condition: 'Клиент просит связать его с руководителем, чтобы подать жалобу.' },
];

const fieldClass = 'block space-y-2 text-sm font-medium text-stone-700';

export function AlertRulesSetup({ companyId, onNext, continueDisabled }: {
  companyId: number;
  onNext: () => void;
  continueDisabled: boolean;
}) {
  const queryClient = useQueryClient();
  const [name, setName] = useState('');
  const [condition, setCondition] = useState('');
  const [addedFromPreset, setAddedFromPreset] = useState(0);
  const key = queryKeys.alertRules(companyId);
  const path = withCompany('/alert-rules', companyId);
  const rules = useQuery({
    queryKey: key,
    retry: false,
    queryFn: async ({ signal }) => {
      try {
        return await apiRequest<AlertRule[]>(path, { signal });
      } catch (error) {
        if (error instanceof ApiError && error.status === 404) return null;
        throw error;
      }
    },
  });
  const missingRules = starterRules.filter((preset) => !rules.data?.some(
    (rule) => rule.name.toLowerCase() === preset.name.toLowerCase(),
  ));
  const save = useMutation({
    onMutate: () => setAddedFromPreset(0),
    mutationFn: async (source: 'custom' | 'preset') => {
      const drafts = source === 'preset' ? missingRules : [{ name: name.trim(), condition: condition.trim() }];
      for (const draft of drafts) {
        await apiRequest(path, { method: 'POST', body: { ...draft, is_active: true } });
        if (source === 'preset') setAddedFromPreset((previous) => previous + 1);
      }
    },
    onSuccess: (_, source) => {
      if (source === 'custom') {
        setName('');
        setCondition('');
      }
    },
    onSettled: () => queryClient.invalidateQueries({ queryKey: key }),
  });
  const validDraft = name.trim().length > 0 && condition.trim().length >= 5;

  return (
    <>
      <section className="space-y-3 border-t border-stone-200 pt-4">
        <h3 className="text-sm font-medium text-stone-900">Кастомные правила алертов</h3>
        {rules.isPending && <LoadingState label="Загружаем правила…" />}
        {rules.isError && <ErrorState description={rules.error.message} onRetry={() => void rules.refetch()} />}
        {rules.data === null && <p className="text-sm text-stone-600">Настройка правил пока недоступна на сервере.</p>}
        {rules.data && (
          <>
            {rules.data.length > 0 && (
              <ul className="space-y-2 rounded-lg border border-stone-200 p-3 text-sm">
                {rules.data.map((rule) => (
                  <li key={rule.id} className="break-words">
                    <p className="font-medium text-stone-900">{rule.name}{rule.is_active ? '' : ' (выключено)'}</p>
                    <p className="text-stone-600">{rule.condition}</p>
                  </li>
                ))}
              </ul>
            )}
            <Button variant="secondary" size="sm" disabled={!rules.isSuccess || rules.isFetching || save.isPending || !missingRules.length}
              onClick={() => save.mutate('preset')}>
              {missingRules.length ? 'Добавить готовые правила' : 'Готовые правила добавлены'}
            </Button>
            <form className="space-y-3" onSubmit={(event) => {
              event.preventDefault();
              if (validDraft && !save.isPending) save.mutate('custom');
            }}>
              <label className={fieldClass}>
                Название правила
                <Input required maxLength={80} value={name} onChange={(event) => setName(event.target.value)} />
              </label>
              <label className={fieldClass}>
                Когда создавать алерт
                <textarea required minLength={5} maxLength={500} rows={2} value={condition}
                  onChange={(event) => setCondition(event.target.value)}
                  className="w-full rounded-lg border border-stone-200 bg-white px-3 py-2 text-sm" />
              </label>
              <Button type="submit" variant="secondary" size="sm" disabled={!validDraft || save.isPending}>Создать правило</Button>
            </form>
          </>
        )}
        {save.isError && <ErrorState title="Не удалось сохранить все правила" description={save.error.message} />}
        {save.isError && addedFromPreset > 0 && (
          <p className="text-sm text-stone-600" role="status">Правил из набора добавлено: {addedFromPreset}. Остальные можно добавить после обновления списка.</p>
        )}
      </section>
      <div className="flex justify-end">
        <Button onClick={onNext} disabled={continueDisabled || save.isPending}>Продолжить</Button>
      </div>
    </>
  );
}
