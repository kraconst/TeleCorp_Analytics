import { useMutation, useQueryClient } from '@tanstack/react-query';
import { Check, Plus, Tag, X } from 'lucide-react';
import { useState, type FormEvent } from 'react';
import { ApiError } from '@/api/client';
import { useTags } from '@/api/hooks';
import { queryKeys } from '@/api/queryKeys';
import { createTag, deleteTag, setChatTag, updateTag, type TagFormValues } from '@/api/tags';
import { Badge } from '@/components/ui/Badge';
import { Button } from '@/components/ui/Button';
import { Dialog } from '@/components/ui/Dialog';
import { Input } from '@/components/ui/Input';
import { Select } from '@/components/ui/Select';
import { ErrorState, LoadingState } from '@/components/ui/States';
import { useDevSession } from '@/context/DevSessionContext';
import { assistantOwnerKey, excludePersonalChatFromHistory } from '@/features/assistant/history';
import { personalChatTagSlug } from '@/lib/chatFilters';
import type { ChatTag, TagColor } from '@/types/api';

const colorOptions = {
  slate: { name: 'Серый', style: 'border-slate-200 bg-slate-50 text-slate-700' },
  blue: { name: 'Синий', style: 'border-blue-200 bg-blue-50 text-blue-700' },
  emerald: { name: 'Зелёный', style: 'border-emerald-200 bg-emerald-50 text-emerald-800' },
  amber: { name: 'Янтарный', style: 'border-amber-200 bg-amber-50 text-amber-800' },
  red: { name: 'Красный', style: 'border-red-200 bg-red-50 text-red-700' },
  violet: { name: 'Фиолетовый', style: 'border-violet-200 bg-violet-50 text-violet-800' },
  orange: { name: 'Оранжевый', style: 'border-orange-200 bg-orange-50 text-orange-800' },
} satisfies Record<TagColor, { name: string; style: string }>;

function personalTagMetricKeys(companyId: number) {
  return [
    queryKeys.alertsAll(companyId),
    queryKeys.dashboardRanges(companyId),
    queryKeys.accountRatingRanges(companyId),
    ['analytics', 'assignments', companyId],
    ['analytics', 'widget', companyId],
    ['analytics', 'metric-employees', companyId],
    ['analytics', 'metric-chats', companyId],
    ['analytics', 'threshold-history', companyId],
    queryKeys.accounts(companyId),
  ];
}

function reservedName(name: string) {
  return name.toLowerCase().match(/[\p{L}\p{N}]+/gu)?.join('-') === personalChatTagSlug;
}

// Older catalogs allowed renaming in either direction without changing the slug.
function tagLabel(tag: ChatTag) {
  const personal = tag.slug === personalChatTagSlug;
  if (personal === reservedName(tag.name)) return tag.name;
  return personal ? 'Личный чат' : `Обычный тег «${tag.name}»`;
}

function TagBadge({ tag }: { tag: ChatTag }) {
  const origin = tag.state === 'suggested' ? 'Предложение AI' : tag.source === 'auto' ? 'AI' : undefined;
  return (
    <Badge className={colorOptions[tag.color]?.style ?? colorOptions.slate.style}>
      <span className="truncate">{tagLabel(tag)}</span>
      {origin && <span className="shrink-0 border-l border-current/20 pl-1 opacity-80">{origin}</span>}
    </Badge>
  );
}

export function ChatTagBadges({ tags }: { tags?: ChatTag[] }) {
  if (!tags?.length) return null;
  return <div className="mt-2 flex min-w-0 flex-wrap gap-1.5">{tags.map((tag) => <TagBadge key={tag.id} tag={tag} />)}</div>;
}

export function TagFilters({ companyId, include, exclude, onChange }: {
  companyId: number;
  include: string[];
  exclude: string[];
  onChange: (include: string[], exclude: string[]) => void;
}) {
  const [open, setOpen] = useState(false);
  const tags = useTags(companyId, open);
  const slugs = new Set([...include, ...exclude]);
  const directory = tags.data ?? [];
  const missing = [...slugs].filter((slug) => !directory.some((tag) => tag.slug === slug));

  const select = (slug: string, mode: 'include' | 'exclude' | 'none') => {
    onChange(
      [...include.filter((item) => item !== slug), ...(mode === 'include' ? [slug] : [])],
      [...exclude.filter((item) => item !== slug), ...(mode === 'exclude' ? [slug] : [])],
    );
  };

  return <>
    <Button variant={slugs.size ? 'subtle' : 'secondary'} size="sm" onClick={() => setOpen(true)}>
      <Tag className="size-4" /> По тегам{slugs.size ? ` · ${slugs.size}` : ''}
    </Button>
    <Dialog open={open} onOpenChange={setOpen} title="Фильтр по тегам" description="Чат должен содержать все включённые теги. Любой исключённый тег скрывает чат.">
      <div className="space-y-3 p-4">
        {tags.isLoading ? <LoadingState /> : tags.isError ? <ErrorState description={tags.error.message} onRetry={() => void tags.refetch()} /> : (
          <>
            {directory.length === 0 && missing.length === 0 && <p className="text-sm text-stone-600">Тегов пока нет</p>}
            {[...directory.map((tag) => ({ slug: tag.slug, name: tagLabel(tag) })), ...missing.map((slug) => ({ slug, name: slug }))].map(({ slug, name }) => (
              <label key={slug} className="flex min-w-0 items-center justify-between gap-3 text-sm">
                <span className="min-w-0 break-words">{name}</span>
                <Select value={include.includes(slug) ? 'include' : exclude.includes(slug) ? 'exclude' : 'none'} onChange={(event) => select(slug, event.target.value as 'include' | 'exclude' | 'none')}>
                  <option value="none">Любой</option>
                  <option value="include">Включить</option>
                  <option value="exclude">Исключить</option>
                </Select>
              </label>
            ))}
          </>
        )}
        <div className="flex justify-end gap-2">
          {slugs.size > 0 && <Button variant="ghost" onClick={() => onChange([], [])}>Сбросить теги</Button>}
          <Button onClick={() => setOpen(false)}>Готово</Button>
        </div>
      </div>
    </Dialog>
  </>;
}

export function ChatTagEditor({ companyId, chatId, assigned }: { companyId: number; chatId: number; assigned: ChatTag[] }) {
  const { authUser } = useDevSession();
  const [adding, setAdding] = useState(false);
  const tags = useTags(companyId, adding);
  const queryClient = useQueryClient();
  const change = useMutation({
    mutationFn: ({ tagId, attached }: { tagId: number; attached: boolean }) => setChatTag(companyId, chatId, tagId, attached),
    onSuccess: async (_, { tagId, attached }) => {
      setAdding(false);
      const changed = assigned.find((item) => item.id === tagId) ?? tags.data?.find((item) => item.id === tagId);
      if (attached && changed?.slug === personalChatTagSlug) {
        excludePersonalChatFromHistory(assistantOwnerKey(authUser, companyId), chatId);
      }
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: queryKeys.chat(companyId, chatId) }),
        queryClient.invalidateQueries({ queryKey: queryKeys.chatLists(companyId) }),
        ...(changed?.slug === personalChatTagSlug ? [
          queryKeys.summary(companyId, chatId),
          queryKeys.chatAnalytics(companyId, chatId),
          ...personalTagMetricKeys(companyId),
        ].map((queryKey) => queryClient.invalidateQueries({ queryKey })) : []),
      ]);
    },
  });
  const available = (tags.data ?? []).filter((tag) => !assigned.some((item) => item.id === tag.id));

  return (
    <section aria-label="Теги чата" className="mb-3 space-y-2 rounded-lg border border-stone-200 p-2.5">
      <div className="flex flex-wrap items-center justify-between gap-1">
        <h3 className="text-xs font-medium text-stone-600">Теги чата</h3>
        <Button variant="ghost" size="sm" onClick={() => setAdding(!adding)} disabled={change.isPending} aria-expanded={adding}>
          <Plus className="size-3.5" /> Добавить тег
        </Button>
      </div>
      {assigned.length > 0 && <div className="flex flex-wrap gap-1.5">
        {assigned.map((tag) => (
          <div key={tag.id} className="flex min-w-0 max-w-full items-center gap-0.5">
            <TagBadge tag={tag} />
            {tag.state === 'suggested' && tag.slug === personalChatTagSlug && (
              <button
                type="button"
                className="shrink-0 rounded p-1 text-emerald-700 hover:bg-emerald-50 disabled:opacity-50"
                aria-label={`Подтвердить тег «${tagLabel(tag)}»`}
                disabled={change.isPending}
                onClick={() => change.mutate({ tagId: tag.id, attached: true })}
              >
                <Check className="size-3.5" aria-hidden="true" />
              </button>
            )}
            <button
              type="button"
              className="shrink-0 rounded p-1 text-stone-500 hover:bg-stone-100 disabled:opacity-50"
              aria-label={tag.state === 'suggested' ? `Отклонить предложение «${tagLabel(tag)}»` : `Снять тег «${tagLabel(tag)}»`}
              disabled={change.isPending}
              onClick={() => change.mutate({ tagId: tag.id, attached: false })}
            >
              <X className="size-3.5" aria-hidden="true" />
            </button>
          </div>
        ))}
      </div>}
      {adding && (tags.isLoading ? <LoadingState /> : tags.isError ? <ErrorState description={tags.error.message} onRetry={() => void tags.refetch()} /> : available.length ? (
        <Select aria-label="Назначить тег" value="" disabled={change.isPending} onChange={(event) => change.mutate({ tagId: Number(event.target.value), attached: true })}>
          <option value="" disabled>Выберите тег</option>
          {available.map((tag) => <option key={tag.id} value={tag.id}>{tagLabel(tag)}</option>)}
        </Select>
      ) : <p className="text-xs text-stone-500">Нет доступных тегов для назначения</p>)}
      {change.isError && <ErrorState description={change.error.message} />}
    </section>
  );
}

function TagForm({ tag, busy, onSave, onCancel }: {
  tag?: ChatTag;
  busy: boolean;
  onSave: (values: TagFormValues) => void;
  onCancel?: () => void;
}) {
  const [name, setName] = useState(tag?.name ?? '');
  const [color, setColor] = useState<TagColor>(tag?.color ?? 'slate');
  const personal = tag?.slug === personalChatTagSlug;
  const reserved = reservedName(name);
  const invalidRename = !!tag && reserved !== personal;
  const submit = (event: FormEvent) => {
    event.preventDefault();
    if (!busy && !invalidRename && name.trim()) onSave({ name: name.trim(), color });
  };
  return (
    <form className="grid gap-2" onSubmit={submit}>
      <label className="grid gap-1 text-xs font-medium text-stone-600">
        {tag ? 'Новое название тега' : 'Название тега'}
        <Input value={name} aria-invalid={invalidRename} required maxLength={64} onChange={(event) => setName(event.target.value)} />
      </label>
      {invalidRename && <p role="alert" className="text-xs text-red-700">Название «Личный чат» закреплено за системным тегом. Для смены режима назначьте или снимите этот тег в чате.</p>}
      <label className="grid gap-1 text-xs font-medium text-stone-600">Цвет тега
        <Select value={color} onChange={(event) => setColor(event.target.value as TagColor)}>
          {Object.entries(colorOptions).map(([value, option]) => <option key={value} value={value}>{option.name}</option>)}
        </Select>
      </label>
      <div className="flex justify-end gap-2">
        {onCancel && <Button size="sm" variant="ghost" disabled={busy} onClick={onCancel}>Отмена</Button>}
        <Button type="submit" size="sm" disabled={!name.trim() || busy || invalidRename}>{tag ? 'Сохранить тег' : 'Создать тег'}</Button>
      </div>
    </form>
  );
}

type CatalogProps = { companyId: number; onDeleted?: (slug: string) => void };

function CatalogContents({ companyId, onDeleted }: CatalogProps) {
  const tags = useTags(companyId);
  const queryClient = useQueryClient();
  const [editing, setEditing] = useState<ChatTag>();
  const [confirmDelete, setConfirmDelete] = useState<ChatTag>();
  const [formRevision, setFormRevision] = useState(0);
  const change = useMutation({
    mutationFn: (action: { type: 'delete'; tag: ChatTag } | { type: 'save'; tag: ChatTag | undefined; values: TagFormValues }) =>
      action.type === 'delete' ? deleteTag(companyId, action.tag.id).then(() => undefined)
        : action.tag ? updateTag(companyId, action.tag.id, action.values).then(() => undefined)
          : createTag(companyId, action.values).then(() => undefined),
    onSuccess: async (_, action) => {
      if (action.type === 'delete') onDeleted?.(action.tag.slug);
      setEditing(undefined);
      setConfirmDelete(undefined);
      if (action.type === 'save' && !action.tag) setFormRevision((revision) => revision + 1);
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: queryKeys.tags(companyId) }),
        queryClient.invalidateQueries({ queryKey: queryKeys.chatLists(companyId) }),
        queryClient.invalidateQueries({ queryKey: queryKeys.chatDetails(companyId) }),
        ...(action.type === 'delete' && action.tag.slug === personalChatTagSlug ? [
          queryKeys.allChatSummaries(companyId),
          queryKeys.allChatAnalytics(companyId),
          ...personalTagMetricKeys(companyId),
        ].map((queryKey) => queryClient.invalidateQueries({ queryKey })) : []),
      ]);
    },
  });
  const action = change.variables;
  const errorTagId = action?.tag?.id;

  return (
    <div className="space-y-3 p-4">
      <TagForm key={formRevision} busy={change.isPending} onSave={(values) => change.mutate({ type: 'save', tag: undefined, values })} />
      {change.isError && errorTagId === undefined && <ErrorState description={change.error.message} />}
      {tags.isLoading ? <LoadingState /> : tags.isError ? <ErrorState description={tags.error.message} onRetry={() => void tags.refetch()} /> : (
        <ul className="divide-y divide-stone-100">
          {(tags.data ?? []).map((tag) => (
            <li key={tag.id} className="space-y-2 py-2">
              <div className="flex flex-wrap items-center gap-2">
                <div className="min-w-0 flex-1"><TagBadge tag={tag} /></div>
                <Button variant="ghost" size="sm" aria-label={`Переименовать тег «${tagLabel(tag)}»`} disabled={change.isPending} onClick={() => { setEditing(tag); setConfirmDelete(undefined); change.reset(); }}>Изменить</Button>
                <Button variant="ghost" size="sm" aria-label={`Удалить тег «${tagLabel(tag)}»`} disabled={change.isPending} onClick={() => { setEditing(undefined); setConfirmDelete(tag); change.reset(); }}>Удалить</Button>
              </div>
              {editing?.id === tag.id && <TagForm tag={tag} busy={change.isPending} onSave={(values) => change.mutate({ type: 'save', tag, values })} onCancel={() => { setEditing(undefined); change.reset(); }} />}
              {confirmDelete?.id === tag.id && <div className="space-y-2 rounded-lg border border-red-200 bg-red-50 p-3">
                <p className="break-words text-sm text-red-800">
                  {tag.slug === personalChatTagSlug
                    ? 'Тег можно удалить, только если в компании нет подтверждённых личных чатов. Предложения этого тега исчезнут.'
                    : `Тег «${tagLabel(tag)}» будет снят со всех чатов компании.`}
                </p>
                <div className="flex justify-end gap-2">
                  <Button variant="ghost" size="sm" disabled={change.isPending} onClick={() => { setConfirmDelete(undefined); change.reset(); }}>Отмена</Button>
                  <Button variant="danger" size="sm" disabled={change.isPending} onClick={() => change.mutate({ type: 'delete', tag })}>Удалить тег</Button>
                </div>
              </div>}
              {change.isError && errorTagId === tag.id && <ErrorState description={
                action?.type === 'delete' && tag.slug === personalChatTagSlug && change.error instanceof ApiError && change.error.status === 409
                  ? 'Тег защищает личные чаты. Проверьте их по отдельности и снимайте тег только с рабочих диалогов.'
                  : change.error.message
              } />}
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}

export function TagCatalog({ companyId, onDeleted }: CatalogProps) {
  const [open, setOpen] = useState(false);
  return <>
    <Button variant="secondary" size="sm" onClick={() => setOpen(true)}>Справочник тегов</Button>
    <Dialog open={open} onOpenChange={setOpen} title="Справочник тегов" description="Теги, доступные сотрудникам этой компании">
      <CatalogContents companyId={companyId} onDeleted={onDeleted} />
    </Dialog>
  </>;
}
