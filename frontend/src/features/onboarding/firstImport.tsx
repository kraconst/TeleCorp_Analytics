import { queryOptions, useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { ApiError, apiRequest } from '@/api/client';
import { queryKeys } from '@/api/queryKeys';
import { Button } from '@/components/ui/Button';
import { ErrorState, LoadingState } from '@/components/ui/States';

interface FirstImport {
  status: 'queued' | 'running' | 'succeeded' | 'failed';
  new_chats: number;
  new_messages: number;
  error?: string;
}

const importKey = (companyId: number, accountId: number | null) => [...queryKeys.firstImports(companyId), accountId] as const;

export function firstImportQuery(companyId: number, accountId: number | null) {
  return queryOptions({
    queryKey: importKey(companyId, accountId),
    queryFn: async ({ signal }) => {
      try {
        return await apiRequest<FirstImport>(`/accounts/${accountId}/first-import`, { signal });
      } catch (error) {
        if (error instanceof ApiError && error.status === 404) return null;
        throw error;
      }
    },
    enabled: accountId !== null,
    refetchInterval: ({ state }) =>
      state.data?.status === 'queued' || state.data?.status === 'running' ? 2_000 : false,
  });
}

export function useFirstImport(companyId: number, accountId: number | null) {
  return useQuery(firstImportQuery(companyId, accountId));
}

export function FirstImportStep({ companyId, accountId, query, accountActive, onReconnect, onNext, onChooseAccount, final }: {
  companyId: number;
  accountId: number | null;
  query: ReturnType<typeof useFirstImport>;
  accountActive: boolean;
  onReconnect?: () => void;
  onNext?: () => void;
  onChooseAccount?: () => void;
  final?: boolean;
}) {
  const queryClient = useQueryClient();
  const retry = useMutation({
    mutationFn: () => apiRequest<FirstImport>(`/accounts/${accountId}/first-import/retry`, { method: 'POST' }),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: importKey(companyId, accountId) }),
  });
  if (accountId === null || query.data === null) {
    const existingAccount = accountId !== null && accountActive;
    return (
      <div className="space-y-3">
        <p className="text-sm text-stone-600">
          {accountId === null
            ? 'Подключите назначенный Telegram-аккаунт для первого импорта.'
            : 'Для этого аккаунта нет сохранённого результата первого импорта.'}
        </p>
        <div className="flex flex-wrap gap-2">
          {onChooseAccount && <Button variant="secondary" onClick={onChooseAccount}>Выбрать аккаунт</Button>}
          {onNext && existingAccount && <Button onClick={onNext}>{final ? 'Открыть дашборд' : 'Продолжить'}</Button>}
        </div>
      </div>
    );
  }
  if (query.isError) {
    return <ErrorState title="Не удалось проверить импорт" description={query.error.message} onRetry={() => void query.refetch()} />;
  }
  if (!query.data) return <LoadingState label="Проверяем состояние импорта…" />;

  const result = query.data;
  const needsConnection = result.status !== 'succeeded' && (!accountActive || result.error === 'session_invalid');
  return (
    <div className="space-y-4">
      {needsConnection ? (
        <>
          <ErrorState title="Импорт приостановлен" description="Подключите Telegram-аккаунт снова, чтобы продолжить импорт." />
          {onReconnect && <Button variant="secondary" onClick={onReconnect}>Переподключить Telegram</Button>}
          {onChooseAccount && <Button variant="ghost" onClick={onChooseAccount}>Выбрать другой аккаунт</Button>}
        </>
      ) : result.status === 'failed' ? (
        <>
          <ErrorState title="Первый импорт не завершился" description={result.error === 'timed_out'
            ? 'Истекло время ожидания Telegram. При повторе импорт продолжится с сохранённых данных.'
            : 'Повторите импорт. Уже сохранённые данные не дублируются.'} />
          <Button variant="secondary" disabled={retry.isPending} onClick={() => retry.mutate()}>Повторить импорт</Button>
          {retry.isError && <ErrorState title="Не удалось повторить импорт" description={retry.error.message} />}
        </>
      ) : result.status === 'succeeded' ? (
        <div className="rounded-lg border border-emerald-200 bg-emerald-50 p-4 text-sm text-emerald-900" role="status">
          <p className="font-medium">Первый импорт завершён</p>
          <p className="mt-2">Новых чатов: {result.new_chats}. Новых сообщений: {result.new_messages}.</p>
        </div>
      ) : (
        <div className="space-y-2 text-sm" role="status">
          <p className="font-medium">{result.status === 'queued' ? 'Первый импорт в очереди' : 'Выполняется первый импорт'}</p>
          <p className="text-stone-600">Импорт продолжится в фоновом режиме.</p>
        </div>
      )}
      {onNext && (!final || result.status === 'succeeded') && (
        <div className="flex justify-end">
          <Button onClick={onNext} disabled={retry.isPending}>{final ? 'Открыть дашборд' : 'Продолжить'}</Button>
        </div>
      )}
    </div>
  );
}
