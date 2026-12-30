import { useQueryClient } from '@tanstack/react-query';
import { AlertCircle, UserRoundCheck } from 'lucide-react';
import { useCallback, useEffect, useMemo, useState } from 'react';
import { useSearchParams } from 'react-router-dom';
import { useAccounts, useChat, useChatPages, useChats, useCompany, useContacts, useEmployees } from '@/api/hooks';
import { queryKeys } from '@/api/queryKeys';
import { Dialog } from '@/components/ui/Dialog';
import { EmptyState, ErrorState, LoadingState } from '@/components/ui/States';
import { useDevSession } from '@/context/DevSessionContext';
import { listChats } from '@/api/chats';
import { enrichChats, mergeChatPages } from '@/lib/chatFilters';
import { parseChatUrl, updateSearchParams } from '@/lib/chatSearchParams';
import { KanbanBoard } from '@/features/kanban/KanbanBoard';
import { ChatListColumn } from './ChatListColumn';
import { ChatRightPanel } from './ChatRightPanel';
import { TagCatalog, TagFilters } from './ChatTags';
import { ChatsToolbar } from './ChatsToolbar';
import { MessageStreamColumn } from './MessageStreamColumn';

export function ChatsWorkspacePage() {
  const { session, isAuthenticated } = useDevSession();
  const [searchParams, setSearchParams] = useSearchParams();
  const filters = useMemo(() => parseChatUrl(searchParams), [searchParams]);
  const [detailsOpen, setDetailsOpen] = useState(false);
  const employeeId = session.role === 'manager' ? (session.employeeId ?? undefined) : filters.employeeId;
  const enabled = session.role === 'owner' || session.employeeId !== null;
  const client = useQueryClient();
  useEffect(() => {
    const company = session.companyId;
    if (!enabled || !company) return;
    const refresh = () => {
      if (document.hidden) return;
      // A changed analytics total selects the latest message page without reloading older pages.
      for (const queryKey of [
        queryKeys.chatLists(company), queryKeys.contacts(company),
        queryKeys.chatDetails(company), queryKeys.allChatAnalytics(company),
      ]) {
        void client.refetchQueries({ queryKey, type: 'active' }, { cancelRefetch: false });
      }
    };
    const timer = window.setInterval(refresh, 30_000);
    document.addEventListener('visibilitychange', refresh);
    return () => {
      window.clearInterval(timer);
      document.removeEventListener('visibilitychange', refresh);
    };
  }, [client, enabled, session.companyId]);
  const serverFilters = {
    status: filters.status,
    employeeId,
    accountId: filters.accountId,
    query: filters.query,
    unanswered: filters.unanswered,
    problematic: filters.problematic,
    tags: filters.tags,
    excludeTags: filters.excludeTags,
  };
  const split = filters.view === 'split';
  const pages = useChatPages(session.companyId, serverFilters, enabled && split);
  const board = useChats(session.companyId, serverFilters, enabled && !split);
  const details = useChat(session.companyId, enabled && split ? filters.chatId : undefined);
  const accountsQuery = useAccounts(session.companyId);
  const employeesEnabled = !isAuthenticated || session.role === 'owner';
  const employeesQuery = useEmployees(session.companyId, employeesEnabled);
  const contactsQuery = useContacts(session.companyId);
  const companyQuery = useCompany(session.companyId);

  const updateParams = useCallback((updates: Record<string, string | number | boolean | undefined>, replace = false) => {
    setSearchParams((current) => updateSearchParams(current, updates), { replace });
  }, [setSearchParams]);

  useEffect(() => {
    if (session.role === 'manager' && session.employeeId && filters.employeeId !== session.employeeId) {
      updateParams({ employee_id: session.employeeId }, true);
    }
  }, [session.role, session.employeeId, filters.employeeId, updateParams]);

  const enrich = useCallback((rows: Parameters<typeof enrichChats>[0]) => enrichChats(
    rows, contactsQuery.data ?? [], accountsQuery.data ?? [], employeesQuery.data ?? [],
  ), [contactsQuery.data, accountsQuery.data, employeesQuery.data]);
  // The API applies all filters, including the company threshold on the server clock.
  const filtered = useMemo(() => enrich(split ? mergeChatPages(pages.data?.pages ?? []) : board.data ?? []),
    [split, pages.data, board.data, enrich]);
  const selectedRow = filtered.find((chat) => chat.id === filters.chatId);
  const selectedItem = selectedRow ?? (details.data ? enrich([details.data])[0] : undefined);
  const outsideFilter = filters.chatId !== undefined && pages.isSuccess && !pages.hasNextPage && !selectedRow;
  const hasFilters = Boolean(filters.status || filters.employeeId || filters.accountId || filters.query || filters.unanswered || filters.problematic || filters.tags?.length || filters.excludeTags?.length);

  useEffect(() => {
    if (filters.view !== 'split' || filters.chatId || filtered.length === 0) return;
    const desktop = window.matchMedia('(min-width: 1024px)');
    const selectFirstOnDesktop = () => {
      if (desktop.matches) updateParams({ chat_id: filtered[0].id }, true);
    };
    selectFirstOnDesktop();
    desktop.addEventListener('change', selectFirstOnDesktop);
    return () => desktop.removeEventListener('change', selectFirstOnDesktop);
  }, [filters.view, filters.chatId, filtered, updateParams]);

  if (!enabled) {
    return <EmptyState icon={UserRoundCheck} title="Сотрудник не назначен" description="Попросите владельца компании проверить настройки вашей учётной записи" className="h-full" />;
  }

  const resetFilters = () => setSearchParams(filters.view === 'kanban' ? { view: 'kanban' } : {});
  const directoryError = [accountsQuery.error, employeesQuery.error, contactsQuery.error].find(Boolean);

  return (
    <div className="flex h-full min-h-0 flex-col">
      <ChatsToolbar
        view={filters.view}
        chats={filtered}
        hasMore={split && pages.hasNextPage}
        loadAll={async (signal) => enrich(await listChats(session.companyId, serverFilters, signal))}
        hasFilters={hasFilters}
        onViewChange={(view) => updateParams({ view: view === 'split' ? undefined : 'kanban' })}
        onReset={resetFilters}
        tagControls={<>
          <TagFilters
            companyId={session.companyId}
            include={filters.tags ?? []}
            exclude={filters.excludeTags ?? []}
            onChange={(tags, excludeTags) => updateParams({ tag: tags.join(','), exclude_tag: excludeTags.join(',') })}
          />
          {session.role === 'owner' && (
            <TagCatalog
              companyId={session.companyId}
              onDeleted={(slug) => {
                if (!filters.tags?.includes(slug) && !filters.excludeTags?.includes(slug)) return;
                updateParams({
                  tag: filters.tags?.filter((tag) => tag !== slug).join(','),
                  exclude_tag: filters.excludeTags?.filter((tag) => tag !== slug).join(','),
                }, true);
              }}
            />
          )}
        </>}
      />
      {directoryError && (
        <div className="flex shrink-0 items-center gap-2 border-b border-amber-200 bg-amber-50 px-4 py-2 text-xs text-amber-800" role="alert">
          <AlertCircle className="size-4" /> Часть справочников недоступна: {directoryError.message}. Показаны доступные данные.
        </div>
      )}
      {filters.view === 'kanban' ? (
        <div className="min-h-0 min-w-0 flex-1">
          {board.isError ? <ErrorState description={board.error.message} onRetry={() => void board.refetch()} /> :
            board.isLoading ? <LoadingState /> : <KanbanBoard companyId={session.companyId} chats={filtered} onOpen={(chatId) => updateParams({ view: undefined, chat_id: chatId })} />}
        </div>
      ) : (
        <div className="flex min-h-0 min-w-0 flex-1">
          <div className={`${filters.chatId ? 'hidden lg:flex' : 'flex'} h-full w-full min-w-0 shrink-0 overflow-hidden border-r border-stone-200 lg:w-[clamp(16rem,28%,20rem)] min-[1440px]:w-[clamp(16rem,24%,22rem)]`}>
            <ChatListColumn
              chats={filtered}
              filters={{ ...filters, employeeId }}
              accounts={(accountsQuery.data ?? []).filter((account) => session.role === 'owner' || account.employee_id === session.employeeId)}
              employees={employeesQuery.data ?? []}
              role={session.role}
              thresholdMinutes={companyQuery.data?.noReplyThresholdMinutes}
              isLoading={pages.isLoading || accountsQuery.isLoading || employeesQuery.isLoading || contactsQuery.isLoading}
              error={pages.isFetchNextPageError ? undefined : pages.error?.message}
              onRetry={() => void pages.refetch()}
              hasMore={pages.hasNextPage}
              loadingMore={pages.isFetching}
              moreError={pages.isFetchNextPageError ? pages.error.message : undefined}
              onLoadMore={() => void pages.fetchNextPage({ cancelRefetch: false })}
              onFiltersChange={updateParams}
              onSelect={(chatId) => updateParams({ chat_id: chatId })}
            />
          </div>
          <MessageStreamColumn
            companyId={session.companyId}
            chatId={filters.chatId}
            item={selectedItem}
            outsideFilter={outsideFilter}
            onOpenDetails={() => setDetailsOpen(true)}
            onBack={() => updateParams({ chat_id: undefined })}
          />
          <aside className="hidden h-full w-[clamp(16rem,26%,24rem)] shrink-0 border-l border-stone-200 bg-white min-[1440px]:block" aria-label="Детали выбранного чата">
            <ChatRightPanel companyId={session.companyId} chatId={filters.chatId} item={selectedItem} employeeId={employeeId} />
          </aside>
          <Dialog open={detailsOpen} onOpenChange={setDetailsOpen} title="Детали чата" description="Саммари, контакт и аналитика" side="right">
            <div className="h-full"><ChatRightPanel companyId={session.companyId} chatId={filters.chatId} item={selectedItem} employeeId={employeeId} /></div>
          </Dialog>
        </div>
      )}
    </div>
  );
}
