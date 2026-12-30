import { useMutation } from '@tanstack/react-query';
import { useEffect, useState } from 'react';
import { acceptInvite } from '@/api/auth';
import { useToast } from '@/components/feedback/ToastProvider';
import { Button } from '@/components/ui/Button';
import { Input } from '@/components/ui/Input';
import { ErrorState } from '@/components/ui/States';
import { useDevSession } from '@/context/DevSessionContext';

function inviteFromFragment() {
  return new URLSearchParams(window.location.hash.slice(1)).get('invite') || null;
}

function clearInviteFragment() {
  if (!inviteFromFragment()) return;
  window.history.replaceState(window.history.state, '', window.location.pathname + window.location.search);
}

export function useInviteFromLink() {
  const [token, setToken] = useState(inviteFromFragment);
  useEffect(() => {
    function capture() {
      const next = inviteFromFragment();
      if (next) {
        clearInviteFragment();
        setToken(next);
      }
    }

    clearInviteFragment();
    window.addEventListener('hashchange', capture);
    return () => window.removeEventListener('hashchange', capture);
  }, []);
  return { token, close: () => setToken(null) };
}

export function AcceptInviteScreen({ token, onClose }: { token: string; onClose: () => void }) {
  const { loginWithToken } = useDevSession();
  const { showToast } = useToast();
  const [password, setPassword] = useState('');
  const accept = useMutation({
    gcTime: 0,
    mutationFn: () => acceptInvite(token, password),
    onSuccess: (result) => {
      const signedIn = loginWithToken(result.token, result.user);
      onClose();
      if (signedIn) showToast('Приглашение принято');
    },
  });

  return (
    <div className="flex min-h-dvh items-center justify-center bg-[#f7f7f5] p-4">
      <form className="w-full max-w-lg space-y-4 rounded-2xl border border-stone-200 bg-white p-5 shadow-sm" onSubmit={(event) => {
        event.preventDefault();
        accept.mutate();
      }}>
        <h1 className="font-display text-lg font-medium">Приглашение в TeleCorp Analytics</h1>
        <label className="block text-xs font-medium text-stone-600">
          Новый пароль (от 8 символов)
          <Input className="mt-2" type="password" autoComplete="new-password" required minLength={8} maxLength={72}
            value={password} onChange={(event) => setPassword(event.target.value)} />
        </label>
        {accept.isError && <ErrorState title="Не удалось принять приглашение" description={accept.error.message} />}
        <div className="flex flex-wrap justify-end gap-2 border-t border-stone-200 pt-4">
          <Button variant="ghost" disabled={accept.isPending} onClick={onClose}>Отмена</Button>
          <Button type="submit" disabled={accept.isPending}>Принять приглашение</Button>
        </div>
      </form>
    </div>
  );
}
