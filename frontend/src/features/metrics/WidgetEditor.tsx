import { useState } from 'react';
import { useMutation, useQuery } from '@tanstack/react-query';
import { Calculator, SlidersHorizontal } from 'lucide-react';
import { Button } from '@/components/ui/Button';
import { Dialog } from '@/components/ui/Dialog';
import { Input } from '@/components/ui/Input';
import { Select } from '@/components/ui/Select';
import { ErrorState, LoadingState } from '@/components/ui/States';
import { ThresholdHistoryButton } from './ThresholdHistory';
import { FormulaEditor } from './FormulaEditor';
import { filterGroups } from './filters';
import { MetricResult, type FilterOptions } from './MetricResult';
import {
  calculate, charts, groupNotes, groups, hasSnapshot, isResponseTime, metrics, operators, queryMetrics, ratio, saveWidget, templates, validateQuery,
  sampleLabel, sampleMetric, type Draft, type MetricQuery, type Widget,
} from './widgets';

function FilterList({ options, filters, onChange }: {
  options: FilterOptions;
  filters: MetricQuery['filters'];
  onChange: (value: MetricQuery['filters']) => void;
}) {
  const sections = filterGroups(options, filters);
  const count = sections.reduce((sum, { selected }) => sum + selected.length, 0);
  function toggle(key: keyof NonNullable<MetricQuery['filters']>, id: number | string) {
    const curr: (number | string)[] = filters?.[key] ?? [];
    const ids = curr.includes(id) ? curr.filter((n) => n !== id) : [...curr, id];
    const next = { ...filters, [key]: ids.length ? ids : undefined };
    onChange(Object.values(next).some(Boolean) ? next : undefined);
  }
  return (
    <details className="rounded-xl border border-stone-200 p-3 text-sm">
      <summary className="cursor-pointer font-medium"><SlidersHorizontal className="mr-2 inline size-4" />Фильтры{count ? ' · ' + count : ''}</summary>
      <p className="mt-2 text-xs text-stone-500">
        В каждой группе достаточно одного совпадения. Все выбранные группы учитываются вместе.
        Используются текущие статусы и активные теги.
      </p>
      <div className="mt-3 grid gap-4 sm:grid-cols-2">
        {sections.map(({ key, title, choices, selected }) => (
          <fieldset key={key} className="min-w-0">
            <legend className="mb-1 text-xs text-stone-500">{title}</legend>
            <div className="max-h-36 space-y-1 overflow-auto">
              {!choices.size && <p className="text-xs">Список пуст</p>}
              {Array.from(choices, ([id, label]) => (
                <label key={id} className="flex cursor-pointer items-start gap-2 [overflow-wrap:anywhere]">
                  <input type="checkbox" className="mt-1" checked={selected.includes(id)} onChange={() => toggle(key, id)} />
                  {label}
                </label>
              ))}
            </div>
          </fieldset>
        ))}
      </div>
      {!!filters?.alert_types?.length && <p className="mt-3 text-xs text-stone-500">
        Учитываются алерты, созданные за период, включая закрытые. Для остальных показателей выбираются чаты с такими алертами.
      </p>}
      <Button size="sm" variant="ghost" className="mt-2" onClick={() => onChange(undefined)}>Сбросить фильтры</Button>
    </details>
  );
}

export function WidgetEditor({ initial, company, options, onClose, onSaved }: {
  initial: Draft | Widget;
  company: number;
  options: FilterOptions;
  onClose: () => void;
  onSaved: (widget: Widget) => void;
}) {
  const id = 'id' in initial ? initial.id : undefined;
  const [draft, setDraft] = useState<Draft>(initial);
  const [calculated, setCalculated] = useState<MetricQuery | null>(null);
  const { query, chart_type: chart } = draft;
  const error = validateQuery(query);
  const preview = useQuery({
    queryKey: ['analytics', 'widget', company, query],
    queryFn: ({ signal }) => calculate(company, query, signal),
    enabled: false,
    retry: false,
  });
  const save = useMutation({
    mutationFn: () => saveWidget(company, draft, id),
    onSuccess: onSaved,
  });
  const ready = !error && calculated === query && preview.isSuccess && preview.fetchStatus === 'idle';
  function patch(values: Partial<MetricQuery>) {
    const next = { ...query, ...values };
    if (hasSnapshot(next)) {
      next.compare_previous = false;
      if (next.group_by === 'day' || next.group_by === 'week') next.group_by = 'account';
    }
    if (next.threshold) {
      const sample_metric = next.formula && next.threshold.min_sample !== undefined ? sampleMetric(next) : undefined;
      next.threshold = { ...next.threshold, sample_metric };
    }
    setDraft({ ...draft, query: next });
  }
  const group = query.group_by ?? 'none';
  const snapshot = hasSnapshot(query);
  const defaultGroup = queryMetrics(query).has('alerts_count') ? 'alert_type' : 'employee';
  const threshold = query.threshold;
  return (
    <Dialog open title={id ? 'Изменить виджет' : 'Новый виджет'} className="max-w-5xl"
      onOpenChange={(open) => { if (!open && !save.isPending) onClose(); }}>
      <div className="grid min-w-0 lg:grid-cols-[1.25fr_1fr]">
        <fieldset disabled={save.isPending} className="min-w-0 space-y-4 p-4 text-sm sm:p-6">
          {!id && (
            <div>
              <p className="mb-2 text-xs font-medium text-stone-500">Шаблоны</p>
              <div className="flex flex-wrap gap-1.5">
                {templates().map((item) => (
                  <button type="button" key={item.title} className="cursor-pointer rounded-lg bg-blue-50 px-2.5 py-1.5 text-left text-xs text-blue-800 hover:bg-blue-100"
                    onClick={() => setDraft(item)}>{item.title}</button>
                ))}
              </div>
            </div>
          )}
          <label className="block space-y-1.5"><span>Название</span>
            <Input maxLength={120} value={draft.title} placeholder="Например, ответы отдела продаж"
              onChange={(e) => setDraft({ ...draft, title: e.target.value })} />
          </label>
          <div className="flex gap-1 rounded-xl bg-stone-100 p-1">
            <Button className="flex-1" size="sm" variant={query.metric ? 'secondary' : 'ghost'} aria-pressed={!!query.metric}
              onClick={() => !query.metric && patch({ metric: 'total_messages', formula: undefined })}>Показатель</Button>
            <Button className="flex-1" size="sm" variant={query.formula ? 'secondary' : 'ghost'} aria-pressed={!!query.formula}
              onClick={() => !query.formula && patch({ formula: ratio, metric: undefined })}>Формула</Button>
          </div>
          {query.formula ? (
            <FormulaEditor value={query.formula} onChange={(formula) => patch({ formula })} />
          ) : (
            <Select value={query.metric} aria-label="Метрика" onChange={(e) => patch({ metric: e.target.value })}>
              {Object.entries(metrics).map(([key, label]) => <option key={key} value={key}>{label}</option>)}
            </Select>
          )}
          <div className="grid gap-3 sm:grid-cols-2">
            <label className="grid min-w-0 gap-1">Группировка
              <Select aria-label="Группировка" value={query.group_by ?? 'none'} onChange={(e) => {
                const next = e.target.value as keyof typeof groups;
                setDraft({ ...draft, chart_type: next === 'none' ? 'kpi' : chart === 'kpi' ? 'table' : chart, query: { ...query, group_by: next } });
              }}>
                {Object.entries(groups).map(([key, label]) => (
                  <option key={key} value={key} disabled={snapshot && (key === 'day' || key === 'week')}>{label}</option>
                ))}
              </Select>
            </label>
            <label className="grid min-w-0 gap-1">Визуализация
              <Select aria-label="Визуализация" value={chart} onChange={(e) => {
                const type = e.target.value as Draft['chart_type'];
                setDraft({ ...draft, chart_type: type, query: { ...query, group_by: type === 'kpi' ? 'none' : group === 'none' ? defaultGroup : group } });
              }}>
                {Object.entries(charts).map(([key, label]) => <option key={key} value={key}>{label}</option>)}
              </Select>
            </label>
            <label className="grid min-w-0 gap-1">Начало периода
              <Input type="date" value={query.from} onChange={(e) => patch({ from: e.target.value })} />
            </label>
            <label className="grid min-w-0 gap-1">Конец периода
              <Input type="date" value={query.to} onChange={(e) => patch({ to: e.target.value })} />
            </label>
          </div>
          <label className="flex items-center gap-2">
            <input type="checkbox" disabled={snapshot} checked={!!query.compare_previous} onChange={(e) => patch({ compare_previous: e.target.checked })} />
            Сравнить с предыдущим периодом
          </label>
          <p className="text-xs text-stone-500">
            Даты сохраняются вместе с виджетом. {query.compare_previous && 'Сравниваем с таким же числом дней перед началом периода.'}{' '}
            {group !== 'none' && 'До 200 строк на период.'} {groupNotes[group]}
          </p>
          {snapshot && <p className="text-xs text-stone-600">
            Текущий срез нельзя сравнивать по периодам. Даты применяются к фильтру алертов и показателям за период.
            {queryMetrics(query).has('total_chats') && ' Учитываются все рабочие чаты, даже без сообщений.'}
            {queryMetrics(query).has('unanswered_chats') && ' Учитываются только чаты, в которых время ожидания ответа превысило порог компании.'}
            {queryMetrics(query).has('overdue_share') && ' Доля просроченных чатов считается в процентах от всех рабочих чатов.'}
          </p>}
          <FilterList options={options} filters={query.filters} onChange={(filters) => patch({ filters })} />
          <label className="flex items-center gap-2">
            <input type="checkbox" checked={!!threshold} onChange={(e) => patch({ threshold: e.target.checked ? { op: 'gt', value: 0 } : undefined })} />
            Проверить порог
          </label>
          {threshold && (
            <div className="space-y-2">
              <div className="flex gap-2">
                <Select aria-label="Сравнение" value={threshold.op}
                  onChange={(e) => patch({ threshold: { ...threshold, op: e.target.value as keyof typeof operators } })}>
                  {Object.entries(operators).map(([key, sign]) => <option key={key} value={key}>{sign}</option>)}
                </Select>
                <Input type="number" step="any" aria-label="Значение порога" value={Number.isFinite(threshold.value) ? threshold.value : ''}
                  onChange={(e) => patch({ threshold: { ...threshold, value: e.target.valueAsNumber } })} />
              </div>
              <label className="grid gap-1">Минимальная выборка
                <Input type="number" min={1} max={1e9} step={1} placeholder="Без ограничения"
                  value={threshold.min_sample ?? ''}
                  onChange={(e) => patch({ threshold: { ...threshold, min_sample: e.target.value === '' ? undefined : e.target.valueAsNumber } })} />
              </label>
              {query.formula && threshold.min_sample !== undefined && queryMetrics(query).size > 0 && (
                <label className="grid gap-1">Источник выборки
                  <Select value={sampleMetric(query)} onChange={(e) => patch({ threshold: { ...threshold, sample_metric: e.target.value } })}>
                    {[...queryMetrics(query)].map((key) => <option key={key} value={key}>{sampleLabel(key)}</option>)}
                  </Select>
                </label>
              )}
              <p className="text-xs text-stone-500">
                {isResponseTime(query.metric) && 'Выборка — число измеренных ответов. Время указывайте в секундах. '}
                {query.metric === 'overdue_share' && 'Выборка — число рабочих чатов. Порог указывайте в процентах. '}
                {!snapshot && 'Проверка порога на истории доступна за период до 366 дней. Уведомления не отправляются.'}
              </p>
              <label className="flex items-center gap-2">
                <input type="checkbox" checked={!!threshold.notify}
                  onChange={(e) => patch({ threshold: { ...threshold, notify: e.target.checked } })} />
                Уведомлять о срабатывании порога
              </label>
              <p className="text-xs text-stone-500">
                После сохранения проверяем итог каждые 15 минут за сегодня по времени компании, независимо от выбранных дат.
                Повторное уведомление придёт только после возврата в норму и нового срабатывания.
              </p>
            </div>
          )}
          {error && <p role="alert" className="text-red-700">{error}</p>}
          <Button className="w-full" disabled={!!error || preview.isFetching}
            onClick={() => { setCalculated(query); void preview.refetch(); }}><Calculator className="size-4" />Рассчитать</Button>
        </fieldset>
        <div className="min-w-0 space-y-4 border-t border-stone-200 bg-stone-50 p-4 sm:p-6 lg:border-t-0 lg:border-l">
          <div className="sticky top-4 space-y-4">
            <h3 className="font-medium">Предпросмотр</h3>
            <div className="rounded-2xl border border-stone-200 bg-white p-4 shadow-sm">
              {ready ? <MetricResult draft={draft} result={preview.data} options={options} />
                : preview.fetchStatus !== 'idle' ? <LoadingState label="Выполняем расчёт…" />
                : calculated === query && preview.isError ? <ErrorState description={preview.error.message} />
                : <p className="py-6 text-center text-sm text-stone-500">{error ? 'Предпросмотр недоступен с выбранными параметрами.' : 'Нажмите «Рассчитать», чтобы проверить результат перед сохранением.'}</p>}
              {!ready && !preview.isFetching && !validateQuery(query, 'history') && <ThresholdHistoryButton draft={draft} />}
            </div>
            {save.isError && <ErrorState title="Не удалось сохранить виджет" description={save.error.message} />}
            {!draft.title.trim() && ready && <p className="text-xs text-stone-600">Введите название виджета.</p>}
            <div className="flex flex-wrap justify-end gap-2">
              <Button variant="ghost" disabled={save.isPending} onClick={onClose}>Отмена</Button>
              <Button disabled={!ready || !draft.title.trim() || save.isPending} onClick={() => save.mutate()}>Сохранить</Button>
            </div>
          </div>
        </div>
      </div>
    </Dialog>
  );
}
