import { useState, type FormEvent } from 'react';
import type { AlertRuleFields } from '@/api/alerts';
import { Button } from '@/components/ui/Button';
import { Input, Textarea } from '@/components/ui/Input';

function trimField(value: string) {
  return value.replace(/^\p{White_Space}+|\p{White_Space}+$/gu, '');
}

export function AlertRuleForm({ rule, pending, onSave, onCancel, setup = false }: {
  rule?: AlertRuleFields;
  setup?: boolean;
  pending: boolean;
  onSave: (fields: AlertRuleFields) => void;
  onCancel?: () => void;
}) {
  const [name, setName] = useState(rule?.name ?? '');
  const [condition, setCondition] = useState(rule?.condition ?? '');
  const [active, setActive] = useState(rule?.is_active ?? true);
  // Go counts Unicode code points after strings.TrimSpace. HTML maxlength counts UTF-16 units.
  const title = trimField(name);
  const text = trimField(condition);
  const titleLength = Array.from(title).length;
  const textLength = Array.from(text).length;
  const invalid = [title, text].some((field) => field.includes('\0') || /\p{Surrogate}/u.test(field));
  const canSave = !invalid && titleLength > 0 && titleLength <= 80 && textLength >= 5 && textLength <= 500;
  const submit = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (canSave && !pending) onSave({ name: title, condition: text, is_active: active });
  };

  return (
    <form className="space-y-3" onSubmit={submit}>
      <label className="grid gap-1 text-xs font-medium text-stone-600">
        {rule ? 'Новое название правила' : 'Название правила'}
        <Input value={name} required onChange={(event) => setName(event.target.value)} />
      </label>
      <label className="grid gap-1 text-xs font-medium text-stone-600">
        {rule ? 'Новое условие срабатывания' : setup ? 'Когда создавать алерт' : 'Условие срабатывания'}
        <Textarea value={condition} required rows={3} onChange={(event) => setCondition(event.target.value)} />
      </label>
      {invalid && <p className="text-xs text-red-700">Удалите недопустимые символы.</p>}
      {titleLength > 80 && <p className="text-xs text-red-700">В названии должно быть не больше 80 символов.</p>}
      {condition && (textLength < 5 || textLength > 500) && (
        <p className="text-xs text-red-700">Условие должно содержать от 5 до 500 символов.</p>
      )}
      <div className="flex flex-wrap items-center justify-between gap-2">
        {!setup && <label className="flex items-center gap-2 text-sm text-stone-700">
          <input type="checkbox" checked={active} onChange={(event) => setActive(event.target.checked)} />
          {rule ? 'Правило активно' : 'Включить после создания'}
        </label>}
        <div className="flex gap-2">
          {onCancel && <Button size="sm" variant="ghost" onClick={onCancel} disabled={pending}>Отмена</Button>}
          <Button type="submit" variant={setup ? 'secondary' : 'primary'} size="sm" disabled={!canSave || pending}>
            {rule ? 'Сохранить правило' : 'Создать правило'}
          </Button>
        </div>
      </div>
    </form>
  );
}
