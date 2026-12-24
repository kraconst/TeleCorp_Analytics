import { ApiError } from '@/api/client';
import { parseDate } from '@/lib/formatters';
import type { ApiToken } from '@/types/api';

export type TokenState = 'active' | 'expired' | 'revoked';

export const tokenStateConfig: Record<TokenState, { label: string; className: string }> = {
  active: { label: 'Активен', className: 'border-emerald-200 bg-emerald-50 text-emerald-700' },
  expired: { label: 'Истёк', className: 'border-amber-200 bg-amber-50 text-amber-800' },
  revoked: { label: 'Отозван', className: 'border-stone-200 bg-stone-100 text-stone-500' },
};

export function getTokenState(token: Pick<ApiToken, 'expires_at' | 'revoked_at'>, now: Date): TokenState {
  if (token.revoked_at) return 'revoked';
  const expiresAt = parseDate(token.expires_at);
  return expiresAt && expiresAt <= now ? 'expired' : 'active';
}

const dateFormatter = new Intl.DateTimeFormat('ru-RU', {
  day: 'numeric',
  month: 'short',
  year: 'numeric',
  hour: '2-digit',
  minute: '2-digit',
});

/** Includes the year: a token can expire in the next one, and revoked tokens stay in the list. */
export function formatTokenDate(value: string | null): string {
  const date = parseDate(value);
  return date ? dateFormatter.format(date) : '—';
}

export function tokenErrorText(error: unknown): string {
  if (!(error instanceof ApiError)) return 'Не удалось выполнить запрос. Повторите попытку.';
  switch (error.status) {
    case 0:
      return 'Не удалось связаться с сервером. Проверьте подключение и повторите попытку.';
    case 403:
      return 'Недостаточно прав для работы с API-токенами.';
    case 404:
      return 'Токен не найден. Обновите список.';
    case 408:
      return 'Сервер не ответил вовремя. Повторите попытку.';
    case 503:
      return 'API-токены не подключены на сервере. Обратитесь к администратору.';
    default:
      return 'Сервер не смог выполнить запрос. Повторите попытку позже.';
  }
}

export function createTokenErrorText(error: unknown): string {
  if (error instanceof ApiError) {
    if (error.status === 400) {
      // The maximum lifetime is set on the server and is known only from this message.
      const maxDays = /expires_in_days must be between 1 and (\d+)/.exec(error.message)?.[1];
      return maxDays
        ? `Сервер разрешает срок действия от 1 до ${maxDays} дн. Измените срок и повторите попытку.`
        : 'Сервер не принял название или срок действия. Измените их и повторите попытку.';
    }
    if (error.status === 409) {
      return 'Достигнут лимит: 10 активных токенов на пользователя. Отзовите ненужный токен и повторите попытку.';
    }
    if (error.status === 0 || error.status === 408) {
      return 'Ответ сервера не получен, но токен мог быть создан. Проверьте список: если он там появился, отзовите его и выпустите новый.';
    }
  }
  return tokenErrorText(error);
}
