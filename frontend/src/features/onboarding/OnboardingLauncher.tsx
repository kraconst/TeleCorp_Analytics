import { ArrowUpRight, Settings2 } from 'lucide-react';
import { useEffect, useState } from 'react';
import { Link, useLocation } from 'react-router-dom';
import { Button } from '@/components/ui/Button';
import type { AuthUser } from '@/types/api';
import { useFirstImport } from './firstImport';
import { OnboardingWizard, type OnboardingProgress } from './OnboardingWizard';

function readProgress(key: string): OnboardingProgress | undefined {
  try {
    const raw = localStorage.getItem(key);
    if (!raw) return;
    const progress = JSON.parse(raw);
    if (
      progress &&
      Number.isInteger(progress.step) &&
      progress.step >= 0 &&
      progress.step <= 6 &&
      (progress.accountId === null || (Number.isSafeInteger(progress.accountId) && progress.accountId > 0)) &&
      typeof progress.complete === 'boolean'
    ) {
      const saved: OnboardingProgress = { step: progress.step, accountId: progress.accountId, complete: progress.complete };
      if (progress.employeeId !== undefined) {
        saved.employeeId = Number.isSafeInteger(progress.employeeId) && progress.employeeId > 0 ? progress.employeeId : null;
      }
      return saved;
    }
  } catch {
    // The wizard can still be used when storage is unavailable.
  }
}

export function OnboardingLauncher({ owner }: { owner: AuthUser }) {
  const { pathname } = useLocation();
  const key = `telecorp:onboarding:${owner.company_id}:${owner.id}`;
  const newOwnerKey = `telecorp:onboarding:new:${owner.company_id}:${owner.id}`;
  const [progress, setProgress] = useState(() => readProgress(key));
  const [open, setOpen] = useState(false);
  const importAccountId = pathname === '/dashboard' ? progress?.accountId ?? null : null;
  const firstImport = useFirstImport(owner.company_id, importAccountId);

  useEffect(() => {
    // A new owner may already be mounted when the registration form closes.
    function openForNewOwner() {
      try {
        if (localStorage.getItem(newOwnerKey) !== '1') return;
        localStorage.removeItem(newOwnerKey);
      } catch {
        return;
      }
      setOpen(true);
    }
    openForNewOwner();
    window.addEventListener('telecorp:onboarding:new', openForNewOwner);
    return () => window.removeEventListener('telecorp:onboarding:new', openForNewOwner);
  }, [newOwnerKey]);

  function saveProgress(next: OnboardingProgress) {
    setProgress(next);
    try {
      localStorage.setItem(key, JSON.stringify(next));
    } catch {
      // Continue with the progress held in memory.
    }
  }

  const label = progress?.complete
    ? 'Итог настройки'
    : progress ? 'Продолжить настройку' : 'Настроить компанию';
  const importLabel = firstImport.data?.status === 'succeeded' ? 'Результат первого импорта' : 'Статус первого импорта';

  return (
    <>
      {importAccountId !== null && firstImport.data && (
        <Button asChild variant="ghost" size="sm">
          <Link to={`/accounts?first_import=${importAccountId}`} aria-label={importLabel} title={importLabel}>
            <ArrowUpRight className="size-4" aria-hidden="true" />
            <span className="hidden lg:inline">Первый импорт</span>
          </Link>
        </Button>
      )}
      <Button variant="secondary" size="sm" onClick={() => setOpen(true)} aria-label={label} title={label}>
        <Settings2 className="size-4" aria-hidden="true" />
        <span className="hidden lg:inline">{label}</span>
      </Button>
      {open && (
        <OnboardingWizard
          owner={owner}
          progress={progress ?? { step: 0, accountId: null, complete: false }}
          onProgress={saveProgress}
          onClose={() => setOpen(false)}
        />
      )}
    </>
  );
}
