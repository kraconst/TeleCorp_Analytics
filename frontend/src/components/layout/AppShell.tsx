import {
  BellRing,
  ChartNoAxesCombined,
  KeyRound,
  LayoutDashboard,
  LogIn,
  LogOut,
  Menu,
  MessageCircleQuestionMark,
  MessagesSquare,
  Settings,
  ShieldCheck,
  UsersRound,
  WalletCards,
  X,
} from 'lucide-react';
import { useState, Suspense } from 'react';
import { NavLink, Outlet, useLocation } from 'react-router-dom';
import { useAccounts, useAlerts, useCompany } from '@/api/hooks';
import { isVisibleAlert } from '@/api/alerts';
import { useDevSession } from '@/context/DevSessionContext';
import { cn } from '@/lib/utils';
import { Badge } from '@/components/ui/Badge';
import { Button } from '@/components/ui/Button';
import { ErrorState, LoadingState } from '@/components/ui/States';
import { AuthDialog, AuthRequiredScreen } from '@/features/auth/AuthDialog';
import { AcceptInviteScreen, useInviteFromLink } from '@/features/auth/AcceptInviteScreen';
import { CompanySettingsDialog } from '@/features/company/CompanySettingsDialog';
import { OnboardingLauncher } from '@/features/onboarding/OnboardingLauncher';
import { MetricNotifications } from '@/features/metrics/MetricNotifications';
import { DisconnectedAccountsBanner } from './DisconnectedAccountsBanner';

const navigation = [
  { to: '/chats', label: 'Чаты', icon: MessagesSquare, roles: ['owner', 'manager'] },
  { to: '/assistant', label: 'AI-помощник', icon: MessageCircleQuestionMark, roles: ['owner', 'manager'] },
  { to: '/dashboard', label: 'Дашборд', icon: LayoutDashboard, roles: ['owner'] },
  { to: '/metrics', label: 'Метрики', icon: ChartNoAxesCombined, roles: ['owner'] },
  { to: '/alerts', label: 'Алерты', icon: BellRing, roles: ['owner', 'manager'] },
  { to: '/accounts', label: 'Аккаунты', icon: WalletCards, roles: ['owner', 'manager'] },
  { to: '/employees', label: 'Сотрудники', icon: UsersRound, roles: ['owner'] },
  { to: '/tokens', label: 'API-токены', icon: KeyRound, roles: ['owner', 'manager'] },
] as const;

const pageTitles: Record<string, string> = {
  '/chats': 'Рабочая зона чатов',
  '/assistant': 'AI-помощник',
  '/dashboard': 'Состояние отдела',
  '/metrics': 'Метрики',
  '/alerts': 'Очередь алертов',
  '/accounts': 'Telegram-аккаунты',
  '/employees': 'Сотрудники',
  '/tokens': 'API-токены',
};

export function AppShell() {
  const {
    session,
    authUser,
    isAuthenticated,
    authLoading,
    authCheckError,
    retryAuthCheck,
    authRequired,
    authDialogOpen,
    setAuthDialogOpen,
    logout,
  } = useDevSession();
  const invitation = useInviteFromLink();
  const location = useLocation();
  const canQuery = !invitation.token && !authLoading && !authCheckError && (!authRequired || isAuthenticated);
  const accounts = useAccounts(session.companyId, canQuery);
  const alerts = useAlerts(session.companyId, { resolved: 'false' }, canQuery);
  const company = useCompany(session.companyId, canQuery);
  const [mobileOpen, setMobileOpen] = useState(false);
  const [settingsOpen, setSettingsOpen] = useState(false);
  const hasOwnScroll = location.pathname === '/chats' || location.pathname === '/assistant';
  const visibleNavigation = navigation.filter((item) => (item.roles as readonly string[]).includes(session.role));
  const visibleAlertCount = (alerts.data ?? []).filter((alert) => isVisibleAlert(alert, session)).length;

  if (invitation.token) {
    return <AcceptInviteScreen key={invitation.token} token={invitation.token} onClose={invitation.close} />;
  }

  if (authLoading) {
    return <LoadingState label="Проверяем сессию…" className="h-dvh" />;
  }

  if (authCheckError !== null) {
    return (
      <div className="flex min-h-dvh items-center justify-center bg-[#f7f7f5] p-4">
        <div className="w-full max-w-lg space-y-3">
          <ErrorState title="Не удалось проверить сессию" description={authCheckError} onRetry={retryAuthCheck} />
          <Button variant="secondary" onClick={logout}>Выйти</Button>
        </div>
      </div>
    );
  }

  if (authRequired && !isAuthenticated) {
    return <AuthRequiredScreen />;
  }

  const navigationContent = (
    <>
      <div className="flex h-16 items-center gap-3 border-b border-stone-200 px-4">
        <span className="grid size-8 shrink-0 place-items-center rounded-lg bg-blue-600 font-display text-xs font-medium text-white">TC</span>
        <div className="min-w-0">
          <p className="truncate font-display text-base font-medium text-stone-950">TeleCorp</p>
          <p className="text-xs text-stone-500">Analytics</p>
        </div>
      </div>
      <nav className="flex-1 space-y-1 overflow-y-auto p-3" aria-label="Основная навигация">
        {visibleNavigation.map((item) => (
          <NavLink
            key={item.to}
            to={item.to}
            onClick={() => setMobileOpen(false)}
            title={item.label}
            aria-label={item.label}
            className={({ isActive }) => cn(
              'flex h-9 items-center gap-3 rounded-lg px-3 text-sm font-medium text-stone-600 transition-colors hover:bg-stone-100 hover:text-stone-950',
              isActive && 'bg-stone-100 text-stone-950 shadow-[inset_2px_0_0_#2563eb] hover:bg-stone-100 hover:text-stone-950',
            )}
          >
            <item.icon className="size-[18px] shrink-0" aria-hidden="true" />
            <span>{item.label}</span>
            {item.to === '/alerts' && visibleAlertCount > 0 && (
              <span className="ml-auto min-w-5 text-right text-xs font-medium tabular-nums text-red-700">
                {visibleAlertCount}
              </span>
            )}
          </NavLink>
        ))}
      </nav>
      {session.role === 'owner' && (
        <div className="border-t border-stone-200 p-3">
          <button
            className="flex h-9 w-full cursor-pointer items-center gap-3 rounded-lg px-3 text-left text-sm text-stone-500 transition-colors hover:bg-stone-100 hover:text-stone-900"
            onClick={() => {
              setMobileOpen(false);
              setSettingsOpen(true);
            }}
            title="Настройки компании"
          >
            <Settings className="size-[18px]" />
            <span>Настройки</span>
          </button>
        </div>
      )}
      <div className="m-3 rounded-lg border border-stone-200 bg-stone-50 p-3">
        <p className="flex items-center gap-2 text-xs font-medium text-stone-600"><ShieldCheck className="size-4" /> Данные в вашем контуре</p>
        <p className="mt-1 text-xs leading-4 text-stone-500">Self-hosted рабочее пространство</p>
      </div>
    </>
  );

  return (
    <div className="flex h-dvh overflow-hidden bg-[#f7f7f5] text-stone-800">
      <aside className="relative hidden w-60 shrink-0 flex-col border-r border-stone-200 bg-white lg:flex">
        {navigationContent}
      </aside>
      {mobileOpen && (
        <div className="fixed inset-0 z-50 bg-stone-950/30 lg:hidden" onClick={() => setMobileOpen(false)}>
          <aside className="flex h-full w-72 flex-col bg-white shadow-xl" onClick={(event) => event.stopPropagation()}>
            <button className="absolute right-3 top-4 z-10 rounded-lg p-2 text-stone-500" onClick={() => setMobileOpen(false)} aria-label="Закрыть меню"><X className="size-[18px]" /></button>
            {navigationContent}
          </aside>
        </div>
      )}
      <div className="flex min-w-0 flex-1 flex-col">
        <header className="flex h-16 shrink-0 items-center justify-between gap-3 border-b border-stone-200 bg-white px-4 lg:px-6">
          <div className="flex min-w-0 items-center gap-3">
            <Button variant="ghost" size="icon" className="lg:hidden" onClick={() => setMobileOpen(true)} aria-label="Открыть меню"><Menu className="size-[18px]" /></Button>
            <div className="min-w-0">
              <h1 className="truncate font-display text-sm font-medium text-stone-900 sm:text-base">{pageTitles[location.pathname] ?? 'TeleCorp Analytics'}</h1>
              <p className="hidden truncate text-xs text-stone-500 sm:block">{company.data?.name ?? `Компания #${session.companyId}`}</p>
            </div>
          </div>
          <div className="flex shrink-0 items-center gap-2">
            {session.role === 'owner' && (
              <MetricNotifications key={`${session.companyId}:${authUser?.id ?? 'dev'}`}
                company={session.companyId} owner={authUser?.id} timeZone={company.data?.timezone} />
            )}
            {isAuthenticated && authUser ? (
              <>
                {authUser.role === 'owner' && (
                  <OnboardingLauncher key={`${authUser.company_id}:${authUser.id}`} owner={authUser} />
                )}
                <div className="hidden items-center gap-2 rounded-lg border border-stone-200 bg-stone-50 px-3 py-1.5 md:flex">
                  <span className="max-w-44 truncate text-xs font-medium text-stone-700">
                    {authUser.email}
                  </span>
                  <Badge className="border-blue-200 bg-blue-50 text-blue-700">
                    {authUser.role === 'owner' ? 'Владелец' : 'Менеджер'}
                  </Badge>
                </div>
                <Button variant="ghost" size="sm" onClick={logout} title="Выйти из учётной записи">
                  <LogOut className="size-4" />
                  <span className="hidden sm:inline">Выйти</span>
                </Button>
              </>
            ) : (
              <Button variant="secondary" size="sm" onClick={() => setAuthDialogOpen(true)} aria-label="Войти">
                <LogIn className="size-4" />
                <span className="hidden sm:inline">Войти</span>
              </Button>
            )}
          </div>
        </header>
        <DisconnectedAccountsBanner
          accounts={accounts.data ?? []}
          isError={accounts.isError}
          error={accounts.error?.message}
          onRetry={() => void accounts.refetch()}
        />
        <main className={cn('min-h-0 min-w-0 flex-1', hasOwnScroll ? 'overflow-hidden' : 'overflow-y-auto')}>
          <Suspense fallback={<LoadingState label="Загружаем раздел…" className="h-full" />}>
            <Outlet />
          </Suspense>
        </main>
      </div>
      <CompanySettingsDialog open={settingsOpen} onOpenChange={setSettingsOpen} />
      <AuthDialog open={authDialogOpen} onOpenChange={setAuthDialogOpen} />
    </div>
  );
}
