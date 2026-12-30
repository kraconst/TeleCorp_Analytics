import { Columns3, Download, List, RotateCcw } from 'lucide-react';
import { useEffect, useRef, useState, type ReactNode } from 'react';
import { useToast } from '@/components/feedback/ToastProvider';
import { Button } from '@/components/ui/Button';
import { downloadCsv } from '@/lib/csv';
import { displayUsername, formatDateTime } from '@/lib/formatters';
import { chatStatusConfig, getStatusMeta, priorityConfig } from '@/lib/statusConfig';
import { contactDisplayName } from '@/lib/chatFilters';
import type { ChatView } from '@/lib/chatSearchParams';
import type { ChatListItem } from '@/types/api';

const chatPlural = new Intl.PluralRules('ru');

export function ChatsToolbar({
  view,
  chats,
  hasMore,
  loadAll,
  hasFilters,
  onViewChange,
  onReset,
  tagControls,
}: {
  view: ChatView;
  chats: ChatListItem[];
  hasMore: boolean;
  loadAll: (signal: AbortSignal) => Promise<ChatListItem[]>;
  hasFilters: boolean;
  onViewChange: (view: ChatView) => void;
  onReset: () => void;
  tagControls: ReactNode;
}) {
  const countForm = chatPlural.select(chats.length);
  const { showToast } = useToast();
  const [exporting, setExporting] = useState(false);
  const request = useRef<AbortController | null>(null);
  useEffect(() => () => request.current?.abort(), []);

  const exportChats = async () => {
    const controller = new AbortController();
    request.current = controller;
    setExporting(true);
    try {
      const rows = hasMore ? await loadAll(controller.signal) : chats;
      if (!controller.signal.aborted) saveCsv(rows);
    } catch {
      if (!controller.signal.aborted) showToast('Не удалось выгрузить чаты. Повторите попытку.', 'error');
    } finally {
      if (!controller.signal.aborted) setExporting(false);
    }
  };

  const saveCsv = (rows: ChatListItem[]) => {
    downloadCsv(
      'telecorp-chats.csv',
      ['ID чата', 'Клиент', 'Username', 'Менеджер', 'Аккаунт', 'Статус', 'Источник', 'Приоритет', 'Непрочитано', 'Последнее сообщение', 'Ожидает ответа с'],
      rows.map((chat) => [
        chat.id,
        contactDisplayName(chat),
        chat.contact?.username,
        chat.employee?.name ?? chat.account?.employee_name,
        displayUsername(chat.account?.username),
        getStatusMeta(chatStatusConfig, chat.status, 'Неизвестный статус').label,
        chat.status_source,
        getStatusMeta(priorityConfig, chat.priority, 'Неизвестный приоритет').label,
        chat.unread_count,
        formatDateTime(chat.last_message_at),
        formatDateTime(chat.awaiting_reply_since),
      ]),
    );
  };

  return (
    <div className="flex min-h-14 shrink-0 flex-wrap items-center justify-between gap-2 border-b border-stone-200 bg-white px-3 py-2 sm:px-4">
      <div className="flex items-center gap-2">
        <div className="flex rounded-xl border border-stone-200 bg-stone-50 p-1" aria-label="Представление чатов">
          <Button variant={view === 'split' ? 'secondary' : 'ghost'} size="sm" className="h-7 border-0 px-3" onClick={() => onViewChange('split')} aria-pressed={view === 'split'}>
            <List className="size-4" /> Список
          </Button>
          <Button variant={view === 'kanban' ? 'secondary' : 'ghost'} size="sm" className="h-7 border-0 px-3" onClick={() => onViewChange('kanban')} aria-pressed={view === 'kanban'}>
            <Columns3 className="size-4" /> Канбан
          </Button>
        </div>
        <span className="hidden text-xs tabular-nums text-stone-500 sm:inline">
          {hasMore && 'Загружено: '}{chats.length} {countForm === 'one' ? 'чат' : countForm === 'few' ? 'чата' : 'чатов'}
        </span>
      </div>
      <div className="flex flex-wrap items-center gap-2">
        {hasFilters && <Button variant="ghost" size="sm" onClick={onReset}><RotateCcw className="size-4" /> Сбросить</Button>}
        {tagControls}
        <Button variant="secondary" size="sm" onClick={exportChats} disabled={exporting || chats.length === 0}>
          <Download className="size-4" /> {exporting ? 'Выгрузка…' : 'CSV'}
        </Button>
      </div>
    </div>
  );
}
