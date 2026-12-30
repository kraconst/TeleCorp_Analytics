import { useMutation, useQueryClient } from '@tanstack/react-query';
import { Settings2 } from 'lucide-react';
import { useState } from 'react';
import { createAlertRule, deleteAlertRule, updateAlertRule, type AlertRuleFields } from '@/api/alerts';
import { useAlertRules } from '@/api/hooks';
import { queryKeys } from '@/api/queryKeys';
import { Badge } from '@/components/ui/Badge';
import { Button } from '@/components/ui/Button';
import { Dialog } from '@/components/ui/Dialog';
import { ErrorState, LoadingState } from '@/components/ui/States';
import { AlertRuleForm } from './AlertRuleForm';

type RuleAction =
  | { kind: 'create'; fields: AlertRuleFields }
  | { kind: 'update'; id: number; fields: Partial<AlertRuleFields> }
  | { kind: 'delete'; id: number };

function AlertRules({ companyId }: { companyId: number }) {
  const rules = useAlertRules(companyId);
  const client = useQueryClient();
  const [editing, setEditing] = useState<number>();
  const [confirmDelete, setConfirmDelete] = useState<number>();
  const [formVersion, setFormVersion] = useState(0);
  const change = useMutation({
    mutationFn: async (action: RuleAction) => {
      switch (action.kind) {
        case 'create': await createAlertRule(companyId, action.fields); break;
        case 'update': await updateAlertRule(companyId, action.id, action.fields); break;
        case 'delete': await deleteAlertRule(companyId, action.id); break;
      }
    },
    onSuccess: async (_, action) => {
      setEditing(undefined);
      setConfirmDelete(undefined);
      if (action.kind === 'create') setFormVersion((value) => value + 1);
      await client.invalidateQueries({ queryKey: queryKeys.alertRules(companyId) });
    },
  });
  const currentAction = change.variables;
  const errorRuleId = currentAction && currentAction.kind !== 'create' ? currentAction.id : undefined;
  const cancel = () => {
    setEditing(undefined);
    setConfirmDelete(undefined);
    change.reset();
  };

  return (
    <div className="space-y-4 p-5">
      <AlertRuleForm key={formVersion} pending={change.isPending || !rules.isSuccess} onSave={(fields) => change.mutate({ kind: 'create', fields })} />
      {change.isError && !errorRuleId && <ErrorState description={change.error.message} />}
      {rules.isLoading ? <LoadingState /> : rules.isError ? (
        <ErrorState description={rules.error.message} onRetry={() => void rules.refetch()} />
      ) : (
        <ul className="divide-y divide-stone-200">
          {(rules.data ?? []).map((rule) => (
            <li className="space-y-3 py-3 text-sm" key={rule.id}>
              <div className="flex flex-wrap items-start justify-between gap-2">
                <div className="min-w-0">
                  <p className="font-medium text-stone-900 [overflow-wrap:anywhere]">{rule.name}</p>
                  <p className="mt-1 whitespace-pre-wrap text-xs text-stone-600 [overflow-wrap:anywhere]">{rule.condition}</p>
                </div>
                <Badge className={rule.is_active ? 'border-emerald-200 bg-emerald-50 text-emerald-800' : 'border-stone-200 text-stone-600'}>
                  {rule.is_active ? 'Включено' : 'Отключено'}
                </Badge>
              </div>
              <div className="flex flex-wrap gap-1">
                <Button size="sm" variant="ghost" disabled={change.isPending} onClick={() => { cancel(); setEditing(rule.id); }}>Изменить</Button>
                <Button size="sm" variant="ghost" disabled={change.isPending} onClick={() => change.mutate({ kind: 'update', id: rule.id, fields: { is_active: !rule.is_active } })}>
                  {rule.is_active ? 'Отключить' : 'Включить'}
                </Button>
                <Button size="sm" variant="ghost" disabled={change.isPending} onClick={() => { cancel(); setConfirmDelete(rule.id); }}>Удалить</Button>
              </div>
              {editing === rule.id && <AlertRuleForm rule={rule} pending={change.isPending} onCancel={cancel} onSave={(fields) => change.mutate({ kind: 'update', id: rule.id, fields })} />}
              {confirmDelete === rule.id && (
                <div className="space-y-2 rounded-lg border border-red-200 bg-red-50 p-3">
                  <p className="text-xs text-red-800">Удалить правило? Уже созданные алерты останутся в очереди и архиве.</p>
                  <div className="flex flex-wrap justify-end gap-2">
                    <Button size="sm" variant="ghost" disabled={change.isPending} onClick={cancel}>Отмена</Button>
                    <Button size="sm" variant="danger" disabled={change.isPending} onClick={() => change.mutate({ kind: 'delete', id: rule.id })}>Удалить правило</Button>
                  </div>
                </div>
              )}
              {change.isError && errorRuleId === rule.id && <ErrorState description={change.error.message} />}
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}

export function AlertRulesDialog({ companyId }: { companyId: number }) {
  const [open, setOpen] = useState(false);
  return <>
    <Button size="sm" variant="secondary" onClick={() => setOpen(true)}>
      <Settings2 className="size-4" /> Правила алертов
    </Button>
    <Dialog open={open} onOpenChange={setOpen} title="Правила алертов" description="Можно включить до 50 правил. Они проверяются при AI-анализе переписки.">
      <AlertRules companyId={companyId} />
    </Dialog>
  </>;
}
