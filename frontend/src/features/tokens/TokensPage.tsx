import { useMutation, useQueryClient } from '@tanstack/react-query';
import { KeyRound, LogIn, Plus } from 'lucide-react';
import { useState } from 'react';
import { ApiError } from '@/api/client';
import { useTokens, useUsers } from '@/api/hooks';
import { queryKeys } from '@/api/queryKeys';
import { revokeToken } from '@/api/tokens';
import { useToast } from '@/components/feedback/ToastProvider';
import { Badge } from '@/components/ui/Badge';
import { Button } from '@/components/ui/Button';
import { EmptyState, ErrorState, LoadingState } from '@/components/ui/States';
import { useDevSession } from '@/context/DevSessionContext';
import { useSharedNow } from '@/context/NowContext';
import type { ApiToken, AuthUser } from '@/types/api';
import { CreateTokenDialog } from './CreateTokenDialog';
import { formatTokenDate, getTokenState, tokenErrorText, tokenStateConfig } from './tokenUtils';

interface TokenRowProps {
  token: ApiToken;
  user: AuthUser;
  /** Unknown while the users are loading, or if they could not be loaded. */
  holderEmail?: string;
  onChanged: () => Promise<void>;
}

function TokenRow({ token, user, holderEmail, onChanged }: TokenRowProps) {
  const { showToast } = useToast();
  const [confirming, setConfirming] = useState(false);
  const state = getTokenState(token, useSharedNow());
  const { label, className } = tokenStateConfig[state];
  const isOwn = token.user_id === user.id;
  const revoke = useMutation({
    mutationFn: () => revokeToken(token.id),
    onSuccess: async () => {
      showToast('Токен отозван');
      await onChanged();
      setConfirming(false);
    },
    onError: async (error) => {
      if (!(error instanceof ApiError) || error.status !== 404) return;
      // The row disappears after the reload, so the reason is shown outside it.
      showToast('Токен не найден. Список обновлён', 'error');
      await onChanged();
    },
  });
  const dates = [
    { term: 'Действует до', value: formatTokenDate(token.expires_at) },
    { term: 'Последнее использование', value: token.last_used_at ? formatTokenDate(token.last_used_at) : 'Не использовался' },
    { term: 'Создан', value: formatTokenDate(token.created_at) },
  ];

  return (
    <li className="space-y-3 p-4 sm:px-5">
      <div className="flex flex-col gap-3 sm:flex-row sm:items-start">
        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-center gap-2">
            <p className="min-w-0 text-sm font-medium text-stone-900 [overflow-wrap:anywhere]">{token.name}</p>
            <Badge className={className}>{label}</Badge>
          </div>
          {user.role === 'owner' && (
            <p className="mt-1 text-xs text-stone-500 [overflow-wrap:anywhere]">
              Владелец токена: {isOwn ? `вы (${user.email})` : holderEmail ?? `пользователь #${token.user_id}`}
            </p>
          )}
          <dl className="mt-2 flex flex-wrap gap-x-6 gap-y-2 text-xs">
            {dates.map(({ term, value }) => (
              <div key={term}><dt className="text-stone-500">{term}</dt><dd className="mt-0.5 text-stone-800">{value}</dd></div>
            ))}
          </dl>
        </div>
        {state === 'active' && !confirming && (
          <Button
            variant="ghost"
            size="sm"
            className="self-start text-red-600 hover:bg-red-50 hover:text-red-700"
            aria-label={`Отозвать токен «${token.name}»`}
            onClick={() => { revoke.reset(); setConfirming(true); }}
          >
            Отозвать
          </Button>
        )}
      </div>
      {state === 'active' && confirming && (
        <div className="space-y-2 rounded-lg border border-red-200 bg-red-50 p-3">
          <p className="text-sm text-red-800 [overflow-wrap:anywhere]">
            Программы, которые используют {isOwn ? '' : 'чужой '}токен «{token.name}», сразу потеряют доступ. Отменить отзыв нельзя.
          </p>
          {revoke.isError && <ErrorState title="Токен не отозван" description={tokenErrorText(revoke.error)} />}
          <div className="flex justify-end gap-2">
            <Button variant="ghost" size="sm" disabled={revoke.isPending} onClick={() => setConfirming(false)}>Отмена</Button>
            <Button variant="danger" size="sm" disabled={revoke.isPending} onClick={() => revoke.mutate()}>
              {revoke.isPending ? 'Отзываем…' : 'Отозвать токен'}
            </Button>
          </div>
        </div>
      )}
    </li>
  );
}

function TokenManager({ user }: { user: AuthUser }) {
  const queryClient = useQueryClient();
  const tokens = useTokens(user.company_id, user.id);
  const users = useUsers(user.company_id, user.role === 'owner');
  const emails = new Map(users.data?.map(({ id, email }) => [id, email]));
  const [creating, setCreating] = useState(false);
  const reload = async () => {
    const queryKey = queryKeys.tokens(user.company_id, user.id);
    // A first load that is still running would otherwise be reused and could miss the change.
    await queryClient.cancelQueries({ queryKey });
    await queryClient.invalidateQueries({ queryKey });
  };

  return (
    <div className="mx-auto max-w-6xl space-y-5 p-4 sm:p-6">
      <section className="flex flex-col justify-between gap-4 sm:flex-row sm:items-end">
        <div>
          <p className="text-xs font-medium text-blue-600">Внешние AI-клиенты</p>
          <h2 className="mt-1 font-display text-3xl font-medium text-stone-950">API-токены</h2>
          <p className="mt-1 text-sm text-stone-500">
            {user.role === 'owner'
              ? 'Токены всей компании для подключения по MCP. Выпустить токен можно только для себя, отозвать — любой.'
              : 'Ваши токены для подключения по MCP. Они открывают только доступные вам данные.'}
          </p>
        </div>
        <Button onClick={() => setCreating(true)}><Plus className="size-4" aria-hidden="true" /> Создать токен</Button>
      </section>
      {tokens.isError ? (
        <ErrorState description={tokenErrorText(tokens.error)} onRetry={() => void tokens.refetch()} />
      ) : !tokens.data ? (
        <LoadingState label="Загружаем токены…" />
      ) : tokens.data.length === 0 ? (
        <EmptyState icon={KeyRound} title="Токенов пока нет" description="Создайте токен, чтобы подключить Claude Code, Codex CLI или Cursor." />
      ) : (
        <ul className="divide-y divide-stone-100 overflow-hidden rounded-xl border border-stone-200 bg-white" aria-label="API-токены">
          {tokens.data.map((token) => (
            <TokenRow key={token.id} token={token} user={user} holderEmail={emails.get(token.user_id)} onChanged={reload} />
          ))}
        </ul>
      )}
      {creating && <CreateTokenDialog onChanged={() => void reload()} onClose={() => setCreating(false)} />}
    </div>
  );
}

export function TokensPage() {
  const { authUser, setAuthDialogOpen } = useDevSession();
  if (!authUser) {
    return (
      <EmptyState
        icon={KeyRound}
        title="Войдите, чтобы управлять токенами"
        description="API-токен принадлежит пользователю, поэтому нужна учётная запись владельца или менеджера."
        action={<Button onClick={() => setAuthDialogOpen(true)}><LogIn className="size-4" aria-hidden="true" /> Войти в аккаунт</Button>}
        className="h-full"
      />
    );
  }
  // The key closes the dialog with the secret when the user changes.
  return <TokenManager key={authUser.id} user={authUser} />;
}
