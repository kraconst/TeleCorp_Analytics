import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  AlertTriangle,
  CheckCircle2,
  Copy,
  ExternalLink,
  Eye,
  EyeOff,
  KeyRound,
  LoaderCircle,
  QrCode,
  Smartphone,
  XCircle,
} from 'lucide-react';
import { useEffect, useId, useState, type FormEvent } from 'react';
import QRCode from 'qrcode';
import {
  cancelAccountConnect,
  confirmAccountConnect,
  getAccountConnectStatus,
  startAccountConnect,
} from '@/api/accounts';
import { queryKeys } from '@/api/queryKeys';
import { useToast } from '@/components/feedback/ToastProvider';
import { Button } from '@/components/ui/Button';
import { Dialog } from '@/components/ui/Dialog';
import { Input } from '@/components/ui/Input';
import { ErrorState, LoadingState } from '@/components/ui/States';
import { CONNECT_POLL_INTERVAL } from '@/config/env';
import { useNow } from '@/hooks/useNow';
import { displayUsername } from '@/lib/formatters';
import type { Account, ConnectMode, ConnectState } from '@/types/api';

function connectErrorDescription(state: ConnectState): string {
  switch (state.error) {
    case 'timeout':
      return 'Истекло время ожидания ответа Telegram. Запустите подключение заново.';
    case 'profile_mismatch':
      return 'Telegram-сессия принадлежит другому профилю, не совпадающему с текущим аккаунтом.';
    case 'account_changed':
      return 'Аккаунт был изменён во время подключения. Повторите попытку.';
    case 'phone_code_expired':
      return 'Срок действия кода подтверждения истёк. Запросите новый код.';
    case 'too_many_attempts':
      return 'Слишком много неверных попыток ввода кода или пароля. Попробуйте позже.';
    case 'flood_wait':
      return state.retry_after
        ? `Telegram ограничил запросы (FLOOD_WAIT). Повторите через ${state.retry_after} сек.`
        : 'Telegram временно ограничил запросы (FLOOD_WAIT). Подождите немного и повторите.';
    case 'telegram_unavailable':
      return 'Интеграция Telegram сейчас недоступна на сервере.';
    case 'internal':
      return 'Внутренняя ошибка подключения Telegram.';
    default:
      return state.error ? `Ошибка подключения: ${state.error}` : 'Не удалось завершить подключение.';
  }
}

function QrExpiry({ expiresAt }: { expiresAt: string }) {
  const now = useNow(1000);
  const remaining = (Date.parse(expiresAt) - now.getTime()) / 1000;
  if (!Number.isFinite(remaining)) return null;
  return <span className="text-xs tabular-nums text-stone-500">{Math.max(0, Math.ceil(remaining))} сек</span>;
}

export function AccountConnectDialog({
  companyId,
  account,
  onClose,
  onViewImport,
}: {
  companyId: number;
  account?: Account;
  onClose: () => void;
  onViewImport?: (account: Account) => void;
}) {
  const queryClient = useQueryClient();
  const { showToast } = useToast();
  const [code, setCode] = useState('');
  const [password, setPassword] = useState('');
  const [showPassword, setShowPassword] = useState(false);
  const passwordId = useId();
  const [qrImage, setQrImage] = useState<{ url: string; dataUrl: string } | null>(null);
  const [qrError, setQrError] = useState(false);

  const statusKey = ['accounts', companyId, account?.id ?? 0, 'connect-status'] as const;

  const statusQuery = useQuery({
    queryKey: statusKey,
    queryFn: ({ signal }) => getAccountConnectStatus(companyId, account!.id, signal),
    enabled: Boolean(account),
    refetchOnMount: 'always',
    refetchInterval: (query) => {
      const current = query.state.data?.state;
      return current === 'waiting_qr' || current === 'code_required' || current === '2fa_required'
        ? CONNECT_POLL_INTERVAL
        : false;
    },
  });

  const currentState = statusQuery.data;

  useEffect(() => {
    if (currentState?.state === 'active') {
      void queryClient.invalidateQueries({ queryKey: queryKeys.accounts(companyId) });
    }
  }, [currentState?.state, companyId, queryClient]);

  const activeQrUrl = currentState?.state === 'waiting_qr' ? (currentState.qr_url ?? null) : null;
  useEffect(() => {
    if (!activeQrUrl) return;
    let active = true;
    QRCode.toDataURL(activeQrUrl, { width: 240, margin: 2, errorCorrectionLevel: 'M' })
      .then((dataUrl) => {
        if (!active) return;
        setQrError(false);
        setQrImage({ url: activeQrUrl, dataUrl });
      })
      .catch(() => {
        if (!active) return;
        setQrError(true);
      });
    return () => {
      active = false;
    };
  }, [activeQrUrl]);
  const effectiveQrDataUrl = activeQrUrl && qrImage?.url === activeQrUrl ? qrImage.dataUrl : null;

  const startMutation = useMutation({
    mutationFn: (mode: ConnectMode) => startAccountConnect(companyId, account!.id, mode),
    onSuccess: (next) => {
      setCode('');
      setPassword('');
      setShowPassword(false);
      queryClient.setQueryData<ConnectState>(statusKey, next);
      if (next.state === 'active') {
        void queryClient.invalidateQueries({ queryKey: queryKeys.accounts(companyId) });
      }
    },
  });

  const confirmMutation = useMutation({
    mutationFn: (payload: { code?: string; password?: string }) =>
      confirmAccountConnect(companyId, account!.id, payload),
    onSuccess: (next) => {
      setCode('');
      setPassword('');
      queryClient.setQueryData<ConnectState>(statusKey, next);
      if (next.state === 'active') {
        void queryClient.invalidateQueries({ queryKey: queryKeys.accounts(companyId) });
        showToast('Telegram-аккаунт подключён');
      }
    },
  });

  const cancelMutation = useMutation({
    mutationFn: () => cancelAccountConnect(companyId, account!.id),
    onSuccess: () => {
      setCode('');
      setPassword('');
      setShowPassword(false);
      queryClient.setQueryData<ConnectState>(statusKey, { state: 'canceled' });
      void queryClient.invalidateQueries({ queryKey: queryKeys.accounts(companyId) });
      showToast('Подключение отменено');
    },
  });

  const isInProgress =
    currentState?.state === 'waiting_qr' ||
    currentState?.state === 'code_required' ||
    currentState?.state === '2fa_required';

  const copyQrLink = async () => {
    if (!currentState?.qr_url) return;
    try {
      await navigator.clipboard.writeText(currentState.qr_url);
      showToast('Ссылка tg:// скопирована');
    } catch {
      showToast('Не удалось скопировать в буфер обмена', 'error');
    }
  };

  const handleSubmitCode = (event: FormEvent) => {
    event.preventDefault();
    if (!code.trim()) return;
    confirmMutation.mutate({ code: code.trim() });
  };

  const handleSubmitPassword = (event: FormEvent) => {
    event.preventDefault();
    if (!password) return;
    setShowPassword(false);
    confirmMutation.mutate({ password });
  };

  const busy = startMutation.isPending || confirmMutation.isPending || cancelMutation.isPending;

  return (
    <Dialog
      open={Boolean(account)}
      onOpenChange={(open) => {
        if (!open && !busy) onClose();
      }}
      title="Подключение Telegram-аккаунта"
      description={account ? `${displayUsername(account.username)} · ${account.phone}` : undefined}
    >
      <div className="space-y-4 p-5">
        {statusQuery.isLoading || (statusQuery.isFetching && currentState?.state === 'active' && account?.status !== 'active') ? (
          <LoadingState label="Проверяем состояние подключения…" />
        ) : statusQuery.isError ? (
          <ErrorState
            description={statusQuery.error.message}
            onRetry={() => void statusQuery.refetch()}
          />
        ) : !currentState || currentState.state === 'idle' || currentState.state === 'canceled' ? (
          <div className="space-y-4">
            {currentState?.state === 'canceled' && (
              <div className="flex items-center gap-2 rounded-lg border border-stone-200 bg-stone-50 p-3 text-xs text-stone-700">
                <XCircle className="size-4 shrink-0 text-stone-500" />
                Попытка подключения была отменена. Выберите способ, чтобы начать заново.
              </div>
            )}
            <p className="text-sm leading-6 text-stone-600">
              Выберите способ авторизации Telegram для аккаунта <strong>{account?.phone}</strong>:
            </p>
            <div className="grid gap-3 sm:grid-cols-2">
              <Button
                variant="primary"
                className="h-auto flex-col items-start gap-1 p-4 text-left whitespace-normal"
                disabled={busy}
                onClick={() => startMutation.mutate('phone')}
              >
                <span className="flex items-center gap-2 text-sm font-medium">
                  <Smartphone className="size-4" /> По телефону (код)
                </span>
                <span className="text-xs font-normal text-blue-100">
                  Telegram отправит код подтверждения и запросит 2FA при наличии
                </span>
              </Button>
              <Button
                variant="secondary"
                className="h-auto flex-col items-start gap-1 p-4 text-left whitespace-normal"
                disabled={busy}
                onClick={() => startMutation.mutate('qr')}
              >
                <span className="flex items-center gap-2 text-sm font-medium text-stone-900">
                  <QrCode className="size-4" /> По QR-коду
                </span>
                <span className="text-xs font-normal text-stone-500">
                  Отсканируйте QR-код камерой в приложении Telegram
                </span>
              </Button>
            </div>
            {startMutation.isPending && (
              <LoadingState label="Инициализируем сессию в Telegram…" />
            )}
          </div>
        ) : currentState.state === 'waiting_qr' ? (
          <div className="space-y-4 rounded-xl border border-stone-200 bg-stone-50 p-4">
            <div className="flex items-center justify-between gap-2">
              <span className="flex items-center gap-2 text-sm font-medium text-stone-900">
                <LoaderCircle className="size-4 animate-spin text-blue-600" /> Отсканируйте QR-код в Telegram
              </span>
              {currentState.expires_at && <QrExpiry expiresAt={currentState.expires_at} />}
            </div>
            {currentState.qr_url && (
              <div className="space-y-3">
                <div className="flex justify-center">
                  {effectiveQrDataUrl ? (
                    <img
                      src={effectiveQrDataUrl}
                      alt="QR-код для входа в Telegram"
                      className="size-56 rounded-xl border border-stone-200 bg-white p-2 shadow-xs"
                    />
                  ) : qrError ? (
                    <div className="rounded-lg border border-red-200 bg-red-50 px-3 py-2 text-xs text-red-700">
                      Не удалось отрисовать QR-код; используйте ссылку ниже.
                    </div>
                  ) : (
                    <div className="grid size-56 place-items-center rounded-xl border border-stone-200 bg-white">
                      <LoaderCircle className="size-6 animate-spin text-stone-400" />
                    </div>
                  )}
                </div>
                <div className="break-all rounded-lg border border-stone-200 bg-white p-2.5 font-mono text-[11px] text-stone-600">
                  {currentState.qr_url}
                </div>
                <div className="flex flex-wrap justify-center gap-2">
                  <Button variant="secondary" size="sm" onClick={() => void copyQrLink()}>
                    <Copy className="size-4" /> Скопировать ссылку
                  </Button>
                  <Button asChild variant="secondary" size="sm">
                    <a href={currentState.qr_url}>
                      <ExternalLink className="size-4" /> Открыть в Telegram
                    </a>
                  </Button>
                </div>
              </div>
            )}
            <p className="text-xs leading-5 text-stone-500">
              Откройте Telegram на телефоне → Настройки → Устройства → Подключить устройство и наведите камеру на QR-код.
            </p>
          </div>
        ) : currentState.state === 'code_required' ? (
          <form className="space-y-4" onSubmit={handleSubmitCode}>
            <div className="rounded-lg border border-blue-200 bg-blue-50 p-3 text-xs leading-5 text-blue-900">
              Введите код подтверждения, который Telegram отправил в приложение или по SMS.
            </div>
            <label className="block text-xs font-medium text-stone-600">
              Код из Telegram
              <Input
                className="mt-2 font-mono tracking-widest"
                placeholder="12345"
                autoComplete="one-time-code"
                value={code}
                onChange={(event) => setCode(event.target.value)}
              />
            </label>
            <div className="flex justify-end gap-2">
              <Button type="submit" disabled={!code.trim() || busy}>
                {confirmMutation.isPending ? 'Проверяем…' : 'Подтвердить код'}
              </Button>
            </div>
          </form>
        ) : currentState.state === '2fa_required' ? (
          <form className="space-y-4" onSubmit={handleSubmitPassword}>
            <div className="flex items-start gap-2 rounded-lg border border-amber-200 bg-amber-50 p-3 text-xs leading-5 text-amber-900">
              <KeyRound className="mt-0.5 size-4 shrink-0" />
              На аккаунте включена двухфакторная аутентификация (облачный пароль Telegram). Пароль не сохраняется на сервере.
            </div>
            <div>
              <label htmlFor={passwordId} className="block text-xs font-medium text-stone-600">
                Облачный пароль (2FA)
              </label>
              <div className="relative mt-2">
                <Input
                  id={passwordId}
                  className="pr-10"
                  type={showPassword ? 'text' : 'password'}
                  autoComplete="off"
                  placeholder="Введите облачный пароль"
                  value={password}
                  onChange={(event) => setPassword(event.target.value)}
                />
                <Button
                  type="button"
                  variant="ghost"
                  size="icon"
                  className="absolute inset-y-0 right-0 h-full"
                  aria-label={showPassword ? 'Скрыть пароль' : 'Показать пароль'}
                  onClick={() => setShowPassword((visible) => !visible)}
                >
                  {showPassword ? <EyeOff className="size-4" /> : <Eye className="size-4" />}
                </Button>
              </div>
            </div>
            <div className="flex justify-end gap-2">
              <Button type="submit" disabled={!password || busy}>
                {confirmMutation.isPending ? 'Проверяем…' : 'Подтвердить 2FA'}
              </Button>
            </div>
          </form>
        ) : currentState.state === 'active' ? (
          <div className="space-y-4 rounded-xl border border-emerald-200 bg-emerald-50 p-5 text-center">
            <CheckCircle2 className="mx-auto size-7 text-emerald-600" />
            <div>
              <h3 className="font-display text-lg font-medium text-stone-900">
                Аккаунт успешно подключён
              </h3>
              <p className="mt-1 text-xs leading-5 text-stone-600">
                Сессия сохранена. Первый импорт запускается автоматически после подключения нового аккаунта.
              </p>
            </div>
            <div className="flex flex-wrap justify-center gap-2 pt-2">
              {account && onViewImport && (
                <Button
                  size="sm"
                  onClick={() => {
                    onClose();
                    onViewImport(account);
                  }}
                >
                  Первый импорт
                </Button>
              )}
              <Button variant="secondary" size="sm" onClick={onClose}>
                Готово
              </Button>
            </div>
          </div>
        ) : (
          <div className="space-y-4">
            <div className="flex items-start gap-3 rounded-xl border border-red-200 bg-red-50 p-4 text-xs leading-5 text-red-900">
              <AlertTriangle className="mt-0.5 size-4 shrink-0 text-red-600" />
              <div>
                <p className="font-medium">Подключение остановлено</p>
                <p className="mt-1">{connectErrorDescription(currentState)}</p>
              </div>
            </div>
            <div className="flex flex-wrap justify-end gap-2">
              <Button
                variant="secondary"
                size="sm"
                disabled={busy}
                onClick={() => startMutation.mutate('phone')}
              >
                Повторить по телефону
              </Button>
              <Button
                variant="secondary"
                size="sm"
                disabled={busy}
                onClick={() => startMutation.mutate('qr')}
              >
                Повторить по QR
              </Button>
            </div>
          </div>
        )}

        {(startMutation.isError || confirmMutation.isError || cancelMutation.isError) && (
          <ErrorState
            description={
              startMutation.error?.message ||
              confirmMutation.error?.message ||
              cancelMutation.error?.message ||
              'Ошибка запроса'
            }
          />
        )}

        <div className="flex items-center justify-between gap-2 border-t border-stone-200 pt-4">
          {isInProgress ? (
            <Button
              variant="danger"
              size="sm"
              disabled={busy}
              onClick={() => cancelMutation.mutate()}
            >
              {cancelMutation.isPending ? 'Отменяем…' : 'Отменить попытку'}
            </Button>
          ) : (
            <span />
          )}
          <Button variant="ghost" size="sm" disabled={busy} onClick={onClose}>
            Закрыть
          </Button>
        </div>
      </div>
    </Dialog>
  );
}
