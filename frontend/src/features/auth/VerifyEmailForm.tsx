import { useMutation } from '@tanstack/react-query';
import { useState } from 'react';
import { confirmRegistration, resendRegistrationCode, type EmailVerificationChallenge } from '@/api/auth';
import { Button } from '@/components/ui/Button';
import { Input } from '@/components/ui/Input';
import { ErrorState } from '@/components/ui/States';
import { useNow } from '@/hooks/useNow';

type VerifiedRegistration = Awaited<ReturnType<typeof confirmRegistration>>;

export function VerifyEmailForm({ initial, onChallengeChanged, onVerified, onRestart }: {
  initial: EmailVerificationChallenge;
  onChallengeChanged: (challenge: EmailVerificationChallenge) => void;
  onVerified: (registration: VerifiedRegistration) => void;
  onRestart: () => void;
}) {
  const [challenge, setChallenge] = useState(initial);
  const [code, setCode] = useState('');
  const [editing, setEditing] = useState(false);
  const [email, setEmail] = useState('');
  const now = useNow(1_000);
  const wait = Math.max(0, Math.ceil((Date.parse(challenge.resend_at) - now.getTime()) / 1_000));
  const expired = Date.parse(challenge.expires_at) <= now.getTime();

  const verification = useMutation({
    gcTime: 0,
    mutationFn: () => confirmRegistration(challenge.verification_token, code),
    onSuccess: onVerified,
  });
  const send = useMutation({
    gcTime: 0,
    mutationFn: (correctedEmail?: string) => resendRegistrationCode(challenge.verification_token, correctedEmail),
    onSuccess: (next) => {
      setChallenge(next);
      onChallengeChanged(next);
      setCode('');
      setEmail('');
      setEditing(false);
      verification.reset();
    },
  });
  const busy = verification.isPending || send.isPending;

  return (
    <section className="space-y-4 p-5">
      <h2 className="font-display text-lg font-medium">Подтвердите email</h2>
      <p className="break-words text-sm text-stone-600">
        {challenge.delivery_failed
          ? `Не удалось отправить код на ${challenge.masked_email}. Повторите отправку.`
          : `Код для ${challenge.masked_email} действует 10 минут.`}
      </p>
      {!editing ? (
        <form className="space-y-3" onSubmit={(event) => {
          event.preventDefault();
          if (!busy && /^\d{6}$/.test(code) && !expired) verification.mutate();
        }}>
          <label className="block text-xs font-medium text-stone-600">
            Код из письма
            <Input className="mt-2 tabular-nums" inputMode="numeric" autoComplete="one-time-code" maxLength={6} value={code}
              onChange={(event) => setCode(event.target.value.replace(/\D/g, '').slice(0, 6))} />
          </label>
          {expired && <p className="text-sm text-stone-600">Код истёк. Запросите новый.</p>}
          {verification.isError && <ErrorState title="Не удалось подтвердить email" description={verification.error.message} />}
          <div className="flex flex-wrap justify-end gap-2">
            <Button variant="secondary" disabled={busy || wait > 0} onClick={() => send.mutate(undefined)}>
              {wait > 0 ? `Отправить снова через ${wait} с` : 'Отправить снова'}
            </Button>
            <Button type="submit" disabled={busy || expired || !/^\d{6}$/.test(code)}>
              {verification.isPending ? 'Проверяем…' : 'Подтвердить email'}
            </Button>
          </div>
        </form>
      ) : (
        <form className="space-y-3" onSubmit={(event) => {
          event.preventDefault();
          if (!busy && !wait && email.trim()) send.mutate(email.trim());
        }}>
          <label className="block text-xs font-medium text-stone-600">
            Новый email
            <Input className="mt-2" type="email" autoComplete="email" maxLength={255} required value={email}
              onChange={(event) => setEmail(event.target.value)} />
          </label>
          <div className="flex flex-wrap justify-end gap-2">
            <Button variant="ghost" disabled={busy} onClick={() => { send.reset(); setEditing(false); }}>Отмена</Button>
            <Button type="submit" disabled={busy || wait > 0 || !email.trim()}>
              {wait > 0 ? `Доступно через ${wait} с` : 'Отправить на новый email'}
            </Button>
          </div>
        </form>
      )}
      {send.isError && <ErrorState title="Не удалось отправить код" description={send.error.message} />}
      <div className="flex flex-wrap gap-2 border-t border-stone-200 pt-3">
        {!editing && <Button variant="ghost" disabled={busy} onClick={() => { send.reset(); setEditing(true); }}>Исправить email</Button>}
        <Button variant="ghost" disabled={busy} onClick={onRestart}>Начать заново</Button>
      </div>
    </section>
  );
}
