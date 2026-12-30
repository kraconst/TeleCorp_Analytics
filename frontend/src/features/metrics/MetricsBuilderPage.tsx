import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { ArrowRight, ChartNoAxesCombined, Pencil, Plus, Trash2 } from 'lucide-react';
import { useAccounts, useEmployees, useTags } from '@/api/hooks';
import { personalChatTagSlug } from '@/lib/chatFilters';
import { useToast } from '@/components/feedback/ToastProvider';
import { Button } from '@/components/ui/Button';
import { Dialog } from '@/components/ui/Dialog';
import { ErrorState, LoadingState } from '@/components/ui/States';
import { useDevSession } from '@/context/DevSessionContext';
import { getDateRange } from '@/lib/formatters';
import { MetricResult, type FilterOptions } from './MetricResult';
import { WidgetEditor } from './WidgetEditor';
import { calculate, listWidgets, removeWidget, templates, widgetsKey, type Draft, type Widget } from './widgets';

const pageSize = 6;
const widgetLimit = 50;

function Card({ widget, company, options, edit, remove }: {
  widget: Widget;
  company: number;
  options: FilterOptions;
  edit: () => void;
  remove: () => void;
}) {
  const data = useQuery({
    queryKey: ['analytics', 'widget', company, widget.query],
    queryFn: ({ signal }) => calculate(company, widget.query, signal),
    staleTime: 0,
    retry: false,
  });
  return (
    <article aria-label={widget.title} className="flex min-w-0 flex-col rounded-2xl border border-stone-200 bg-white p-5 shadow-sm">
      <h3 className="font-display text-lg font-medium [overflow-wrap:anywhere]">{widget.title}</h3>
      {widget.query.threshold && (
        <p className="mt-1 text-xs text-stone-600">
          {widget.query.threshold.notify ? 'Уведомления включены · сегодня, каждые 15 минут' : 'Уведомления выключены'}
        </p>
      )}
      <div className="mt-1 mb-4 min-w-0 flex-1">
        {data.isError ? <ErrorState description={data.error.message} onRetry={() => void data.refetch()} />
          : data.data && data.fetchStatus === 'idle' ? <MetricResult draft={widget} result={data.data} options={options} /> : <LoadingState />}
      </div>
      <div className="flex flex-wrap justify-end gap-1 border-t border-stone-100 pt-3">
        <Button size="sm" variant="ghost" onClick={edit}><Pencil className="size-3.5" />Изменить</Button>
        <Button size="sm" variant="ghost" className="text-red-700" onClick={remove}><Trash2 className="size-3.5" />Удалить</Button>
      </div>
    </article>
  );
}

export function MetricsBuilderPage() {
  const { session } = useDevSession();
  return <Builder key={session.companyId} company={session.companyId} />;
}

function Builder({ company }: { company: number }) {
  const client = useQueryClient();
  const { showToast } = useToast();
  const accounts = useAccounts(company);
  const employees = useEmployees(company);
  const tags = useTags(company);
  const options: FilterOptions = {
    account_ids: (accounts.data ?? []).map(({ id, username, phone }) => ({ id, label: username || phone })),
    employee_ids: (employees.data ?? []).map(({ id, name }) => ({ id, label: name })),
    tag_ids: tags.data?.filter((tag) => tag.slug !== personalChatTagSlug).map(({ id, name }) => ({ id, label: name })),
  };
  const list = useQuery({
    queryKey: widgetsKey(company),
    queryFn: ({ signal }) => listWidgets(company, signal),
  });
  const [editor, setEditor] = useState<Draft | Widget>();
  const [deleting, setDeleting] = useState<Widget>();
  const [page, setPage] = useState(0);
  const widgets = list.data ?? [];
  const pages = Math.ceil(widgets.length / pageSize);
  const current = Math.max(0, Math.min(page, pages - 1));
  const limit = widgets.length >= widgetLimit;
  const remove = useMutation({
    mutationFn: (widget: Widget) => removeWidget(company, widget.id),
    onSuccess: async () => {
      await client.invalidateQueries({ queryKey: widgetsKey(company) });
      setDeleting(undefined);
      showToast('Виджет удалён');
    },
  });
  const saved = async (widget: Widget) => {
    await client.invalidateQueries({ queryKey: widgetsKey(company) });
    const updated = client.getQueryData<Widget[]>(widgetsKey(company)) ?? [];
    setPage(Math.max(0, Math.floor(updated.findIndex((w) => w.id === widget.id) / pageSize)));
    setEditor(undefined);
    showToast('Виджет сохранён');
  };
  const filterError = accounts.error || employees.error || tags.error;
  return (
    <div className="mx-auto max-w-[1440px] space-y-6 p-4 sm:p-6">
      <div className="flex flex-wrap items-center justify-between gap-4">
        <div>
          <p className="text-xs font-medium text-blue-600">Аналитика компании</p>
          <h2 className="mt-1 font-display text-3xl font-medium">Метрики</h2>
          <p className="mt-1 text-sm text-stone-500">Показатели и формулы для вашей команды</p>
        </div>
        <Button disabled={limit || !list.isSuccess} onClick={() => setEditor({
          title: '', chart_type: 'kpi', query: { ...getDateRange(30), metric: 'total_messages' },
        })}><Plus className="size-4" />Добавить виджет</Button>
      </div>
      {filterError && <ErrorState title="Не удалось загрузить фильтры" description={filterError.message}
        onRetry={() => { void accounts.refetch(); void employees.refetch(); void tags.refetch(); }} />}
      {list.isLoading ? <LoadingState /> : list.isError ? (
        <ErrorState description={list.error.message} onRetry={() => void list.refetch()} />
      ) : widgets.length === 0 ? (
        <section className="rounded-2xl border border-stone-200 bg-white p-5 sm:p-8">
          <ChartNoAxesCombined className="mb-4 size-10 rounded-xl bg-blue-50 p-2 text-blue-600" />
          <h3 className="font-display text-xl font-medium">Начните с шаблона</h3>
          <p className="mt-1 text-sm text-stone-500">Измените настройки, проверьте результат и сохраните первый виджет.</p>
          <div className="mt-6 grid gap-3 sm:grid-cols-2">
            {templates().map((item) => (
              <button type="button" key={item.title} onClick={() => setEditor(item)}
                className="flex cursor-pointer items-center justify-between gap-3 rounded-xl border border-stone-200 p-4 text-left text-sm font-medium transition-colors hover:border-blue-300 hover:bg-blue-50">
                {item.title}<ArrowRight className="size-4 shrink-0 text-blue-600" />
              </button>
            ))}
          </div>
        </section>
      ) : (
        <section className="space-y-4">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <h3 className="text-sm font-medium">Сохранённые виджеты · {widgets.length} из {widgetLimit}</h3>
            {pages > 1 && (
              <div className="flex items-center gap-2 text-xs">
                <Button size="sm" variant="secondary" disabled={!current} onClick={() => setPage(current - 1)}>Назад</Button>
                {current + 1} / {pages}
                <Button size="sm" variant="secondary" disabled={current + 1 >= pages} onClick={() => setPage(current + 1)}>Далее</Button>
              </div>
            )}
          </div>
          {limit && <p role="status" className="text-sm text-amber-800">Достигнут лимит в 50 виджетов. Удалите один из них, чтобы добавить новый.</p>}
          <div className="grid gap-4 lg:grid-cols-2">
            {widgets.slice(current * pageSize, (current + 1) * pageSize).map((widget) => (
              <Card key={widget.id} widget={widget} company={company} options={options}
                edit={() => setEditor(widget)} remove={() => { remove.reset(); setDeleting(widget); }} />
            ))}
          </div>
        </section>
      )}
      {editor && <WidgetEditor company={company} initial={editor} options={options} onClose={() => setEditor(undefined)} onSaved={saved} />}
      {deleting && (
        <Dialog open title="Удалить виджет?" onOpenChange={(open) => { if (!open && !remove.isPending) setDeleting(undefined); }}>
          <div className="space-y-4 p-5">
            <p className="text-sm [overflow-wrap:anywhere]">«{deleting.title}» исчезнет из списка виджетов компании. История сообщений сохранится.</p>
            {remove.isError && <ErrorState description={remove.error.message} />}
            <div className="flex justify-end gap-2">
              <Button variant="ghost" disabled={remove.isPending} onClick={() => setDeleting(undefined)}>Отмена</Button>
              <Button variant="danger" disabled={remove.isPending} onClick={() => remove.mutate(deleting)}>Удалить</Button>
            </div>
          </div>
        </Dialog>
      )}
    </div>
  );
}
