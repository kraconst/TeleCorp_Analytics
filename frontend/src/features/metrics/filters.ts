import { alertTypeConfig, chatStatusConfig } from '@/lib/statusConfig';
import type { MetricQuery } from './widgets';

type Filters = NonNullable<MetricQuery['filters']>;
type Option = { id: number; label: string };
export interface FilterOptions {
  account_ids: Option[];
  employee_ids: Option[];
  tag_ids?: Option[];
}

const titles = {
  employee_ids: 'Сотрудники', account_ids: 'Аккаунты', statuses: 'Статусы', tag_ids: 'Теги', alert_types: 'Типы алертов',
};

export function filterGroups(options: FilterOptions, filters?: Filters) {
  const catalog = {
    ...options,
    statuses: Object.entries(chatStatusConfig).map(([id, meta]) => ({ id, label: meta.label })),
    alert_types: Object.entries(alertTypeConfig).filter(([id]) => id !== 'personal_chat')
      .map(([id, meta]) => ({ id, label: meta.label })),
  };
  return (Object.keys(titles) as (keyof Filters)[]).map((key) => {
    const selected: (string | number)[] = filters?.[key] ?? [];
    const choices = new Map<string | number, string>();
    for (const { id, label } of catalog[key] ?? []) choices.set(id, label);
    // Keep missing catalog entries removable without silently widening a saved query.
    for (const id of selected) {
      if (!choices.has(id)) choices.set(id, key === 'tag_ids' && options.tag_ids ? 'Недоступный тег №' + id : '#' + id);
    }
    return { key, title: titles[key], choices, selected };
  });
}
