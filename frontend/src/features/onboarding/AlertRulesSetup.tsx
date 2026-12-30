import { useMutation, useQueryClient } from '@tanstack/react-query';
import { useState } from 'react';
import { createAlertRule, type AlertRuleFields } from '@/api/alerts';
import { useAlertRules } from '@/api/hooks';
import { queryKeys } from '@/api/queryKeys';
import { Button } from '@/components/ui/Button';
import { AlertRuleForm } from '@/features/alerts/AlertRuleForm';
import { ErrorState, LoadingState } from '@/components/ui/States';

const starterRules: AlertRuleFields[] = [
  { is_active: true, name: 'Запрос возврата', condition: 'Клиент просит вернуть деньги за товар или услугу.' },
  { is_active: true, name: 'Жалоба руководителю', condition: 'Клиент просит связать его с руководителем, чтобы подать жалобу.' },
];

export function AlertRulesSetup({ companyId, onNext, continueDisabled }: {
  companyId: number;
  onNext: () => void;
  continueDisabled: boolean;
}) {
  const queryClient = useQueryClient();
  const [formVersion, setFormVersion] = useState(0);
  const [addedFromPreset, setAddedFromPreset] = useState(0);
  const key = queryKeys.alertRules(companyId);
  const rules = useAlertRules(companyId);
  const missingRules = starterRules.filter((preset) => !rules.data?.some(
    (rule) => rule.name.toLowerCase() === preset.name.toLowerCase(),
  ));
  const save = useMutation({
    onMutate: () => setAddedFromPreset(0),
    mutationFn: async (source: AlertRuleFields | 'preset') => {
      for (const draft of source === 'preset' ? missingRules : [source]) {
        await createAlertRule(companyId, draft);
        if (source === 'preset') setAddedFromPreset((previous) => previous + 1);
      }
    },
    onSuccess: (_, source) => {
      if (source !== 'preset') setFormVersion((previous) => previous + 1);
    },
    onSettled: () => queryClient.invalidateQueries({ queryKey: key }),
  });

  return (
    <>
      <section className="space-y-3 border-t border-stone-200 pt-4">
        <h3 className="text-sm font-medium text-stone-900">Кастомные правила алертов</h3>
        {rules.isPending && <LoadingState label="Загружаем правила…" />}
        {rules.isError && <ErrorState description={rules.error.message} onRetry={() => void rules.refetch()} />}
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
            <AlertRuleForm setup key={formVersion} pending={save.isPending || !rules.isSuccess}
              onSave={(fields) => save.mutate(fields)} />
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
