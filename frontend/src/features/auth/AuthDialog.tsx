import { zodResolver } from '@hookform/resolvers/zod';
import { useMutation } from '@tanstack/react-query';
import { KeyRound } from 'lucide-react';
import { useId, useState } from 'react';
import { useForm } from 'react-hook-form';
import { z } from 'zod';
import { loginUser, registerCompany, type EmailVerificationChallenge } from '@/api/auth';
import { useToast } from '@/components/feedback/ToastProvider';
import { Button } from '@/components/ui/Button';
import { Dialog } from '@/components/ui/Dialog';
import { Input } from '@/components/ui/Input';
import { Select } from '@/components/ui/Select';
import { ErrorState } from '@/components/ui/States';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/Tabs';
import { useDevSession } from '@/context/DevSessionContext';
import { VerifyEmailForm } from './VerifyEmailForm';

const loginSchema = z.object({
  email: z.string().trim().email('Введите корректный email').max(255),
  password: z.string().min(1, 'Введите пароль').max(72),
});
type LoginFormValues = z.infer<typeof loginSchema>;

const registerSchema = z.object({
  company_name: z.string().trim().min(1, 'Введите название компании').max(255),
  owner_name: z.string().trim().min(1, 'Введите имя владельца').max(255),
  email: z.string().trim().email('Введите корректный email').max(255),
  password: z.string().min(8, 'Минимум 8 символов').max(72, 'Максимум 72 символа'),
  timezone: z.string().trim().max(64),
});
type RegisterFormValues = z.infer<typeof registerSchema>;

const defaultTimezone = 'Europe/Moscow';
const pendingRegistrationKey = 'telecorp.pending-registration.v1';

function readPendingRegistration(): EmailVerificationChallenge | undefined {
  try {
    const stored = sessionStorage.getItem(pendingRegistrationKey);
    if (!stored) return;
    const challenge = JSON.parse(stored);
    if (typeof challenge?.verification_token === 'string' && typeof challenge.masked_email === 'string' &&
      Number.isFinite(Date.parse(challenge.expires_at)) && Number.isFinite(Date.parse(challenge.resend_at))) {
      return challenge;
    }
  } catch {
    // Registration can continue when browser storage is unavailable.
  }
}

function storePendingRegistration(challenge?: EmailVerificationChallenge) {
  try {
    if (challenge) sessionStorage.setItem(pendingRegistrationKey, JSON.stringify(challenge));
    else sessionStorage.removeItem(pendingRegistrationKey);
  } catch {
    // The active form still holds the challenge in memory.
  }
}

function getTimezoneOptions() {
  const timezones = new Set([defaultTimezone, 'UTC', ...(Intl.supportedValuesOf?.('timeZone') ?? [])]);
  const now = new Date();
  return Array.from(timezones, (timezone) => {
    const formatter = new Intl.DateTimeFormat('en', { timeZone: timezone, timeZoneName: 'longOffset' });
    const offset = formatter.formatToParts(now).find((part) => part.type === 'timeZoneName')?.value;
    const utcOffset = offset === 'GMT' ? 'UTC+00:00' : offset?.replace(/^GMT/, 'UTC');
    return { value: timezone, label: utcOffset ? `${timezone} (${utcOffset})` : timezone };
  });
}

export function AuthForms({ onCancel }: { onCancel?: () => void }) {
  const { loginWithToken } = useDevSession();
  const { showToast } = useToast();
  const [challenge, setChallenge] = useState(readPendingRegistration);
  const [tab, setTab] = useState(challenge ? 'register' : 'login');
  const [timezoneOptions] = useState(getTimezoneOptions);
  const timezoneId = useId();

  const loginForm = useForm<LoginFormValues>({
    resolver: zodResolver(loginSchema),
    defaultValues: { email: '', password: '' },
  });

  const registerForm = useForm<RegisterFormValues>({
    resolver: zodResolver(registerSchema),
    defaultValues: {
      company_name: '',
      owner_name: '',
      email: '',
      password: '',
      timezone: defaultTimezone,
    },
  });

  const loginMutation = useMutation({
    mutationFn: (values: LoginFormValues) => loginUser(values),
    onSuccess: (result) => {
      if (!loginWithToken(result.token, result.user)) return;
      showToast(`Вход выполнен: ${result.user.email}`);
    },
  });

  const registerMutation = useMutation({
    gcTime: 0,
    mutationFn: (values: RegisterFormValues) =>
      registerCompany({
        company_name: values.company_name,
        owner_name: values.owner_name,
        email: values.email,
        password: values.password,
        timezone: values.timezone || undefined,
      }),
    onSuccess: (result) => {
      registerForm.setValue('password', '');
      storePendingRegistration(result);
      setChallenge(result);
    },
  });

  if (challenge) {
    return (
      <VerifyEmailForm
        initial={challenge}
        onChallengeChanged={storePendingRegistration}
        onRestart={() => {
          storePendingRegistration();
          setChallenge(undefined);
          registerMutation.reset();
        }}
        onVerified={(result) => {
          storePendingRegistration();
          try {
            localStorage.setItem(`telecorp:onboarding:new:${result.user.company_id}:${result.user.id}`, '1');
          } catch {
            // The owner can open setup manually without local storage.
          }
          if (!loginWithToken(result.token, result.user, result.company)) {
            setChallenge(undefined);
            setTab('login');
            return;
          }
          window.dispatchEvent(new Event('telecorp:onboarding:new'));
          showToast(`Компания «${result.company.name}» создана`);
        }}
      />
    );
  }

  return (
    <Tabs value={tab} onValueChange={setTab} className="p-5">
      <TabsList className="mb-4">
        <TabsTrigger value="login">Вход</TabsTrigger>
        <TabsTrigger value="register">Регистрация компании</TabsTrigger>
      </TabsList>

      <TabsContent value="login">
        <form
          className="space-y-4"
          onSubmit={loginForm.handleSubmit((values) => loginMutation.mutate(values))}
        >
          <label className="block text-xs font-medium text-stone-600">
            Email
            <Input
              className="mt-2"
              type="email"
              autoComplete="email"
              placeholder="owner@company.ru"
              {...loginForm.register('email')}
            />
            {loginForm.formState.errors.email && (
              <span className="mt-1 block text-red-600">
                {loginForm.formState.errors.email.message}
              </span>
            )}
          </label>
          <label className="block text-xs font-medium text-stone-600">
            Пароль
            <Input
              className="mt-2"
              type="password"
              autoComplete="current-password"
              placeholder="••••••••"
              {...loginForm.register('password')}
            />
            {loginForm.formState.errors.password && (
              <span className="mt-1 block text-red-600">
                {loginForm.formState.errors.password.message}
              </span>
            )}
          </label>
          {loginMutation.isError && <ErrorState description={loginMutation.error.message} />}
          <div className="flex justify-end gap-2 border-t border-stone-200 pt-4">
            {onCancel && (
              <Button variant="ghost" onClick={onCancel}>
                Отмена
              </Button>
            )}
            <Button type="submit" disabled={loginMutation.isPending}>
              {loginMutation.isPending ? 'Входим…' : 'Войти'}
            </Button>
          </div>
        </form>
      </TabsContent>

      <TabsContent value="register">
        <form
          className="space-y-4"
          onSubmit={registerForm.handleSubmit((values) => registerMutation.mutate(values))}
        >
          <div className="grid gap-3 sm:grid-cols-2">
            <label className="block text-xs font-medium text-stone-600">
              Название компании
              <Input
                className="mt-2"
                placeholder="ООО Ромашка"
                {...registerForm.register('company_name')}
              />
              {registerForm.formState.errors.company_name && (
                <span className="mt-1 block text-red-600">
                  {registerForm.formState.errors.company_name.message}
                </span>
              )}
            </label>
            <label className="block text-xs font-medium text-stone-600">
              Имя владельца
              <Input
                className="mt-2"
                placeholder="Анна Власова"
                {...registerForm.register('owner_name')}
              />
              {registerForm.formState.errors.owner_name && (
                <span className="mt-1 block text-red-600">
                  {registerForm.formState.errors.owner_name.message}
                </span>
              )}
            </label>
          </div>
          <label className="block text-xs font-medium text-stone-600">
            Email владельца
            <Input
              className="mt-2"
              type="email"
              autoComplete="email"
              placeholder="owner@company.ru"
              {...registerForm.register('email')}
            />
            {registerForm.formState.errors.email && (
              <span className="mt-1 block text-red-600">
                {registerForm.formState.errors.email.message}
              </span>
            )}
          </label>
          <label className="block text-xs font-medium text-stone-600">
            Пароль <span className="font-normal text-stone-500">(от 8 символов)</span>
            <Input
              className="mt-2"
              type="password"
              autoComplete="new-password"
              placeholder="Надёжный пароль"
              {...registerForm.register('password')}
            />
            {registerForm.formState.errors.password && (
              <span className="mt-1 block text-red-600">
                {registerForm.formState.errors.password.message}
              </span>
            )}
          </label>
          <div className="text-xs font-medium text-stone-600">
            <label htmlFor={timezoneId} className="mb-2 block">Часовой пояс</label>
            <div className="grid">
              <Select id={timezoneId} {...registerForm.register('timezone')}>
                {timezoneOptions.map(({ value, label }) => (
                  <option key={value} value={value}>{label}</option>
                ))}
              </Select>
            </div>
            {registerForm.formState.errors.timezone && (
              <span className="mt-1 block text-red-600">
                {registerForm.formState.errors.timezone.message}
              </span>
            )}
          </div>
          {registerMutation.isError && (
            <ErrorState title="Не удалось начать регистрацию" description={registerMutation.error.message} />
          )}
          <div className="flex justify-end gap-2 border-t border-stone-200 pt-4">
            {onCancel && (
              <Button variant="ghost" onClick={onCancel}>
                Отмена
              </Button>
            )}
            <Button type="submit" disabled={registerMutation.isPending}>
              {registerMutation.isPending ? 'Отправляем…' : 'Получить код'}
            </Button>
          </div>
        </form>
      </TabsContent>
    </Tabs>
  );
}

export function AuthDialog({
  open,
  onOpenChange,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  return (
    <Dialog
      open={open}
      onOpenChange={onOpenChange}
      title="Авторизация"
      description="Войдите под учётной записью владельца или менеджера либо зарегистрируйте компанию"
    >
      <AuthForms onCancel={() => onOpenChange(false)} />
    </Dialog>
  );
}

export function AuthRequiredScreen() {
  const { sessionStorageError } = useDevSession();
  return (
    <div className="flex min-h-dvh items-center justify-center bg-[#f7f7f5] p-4">
      <div className="w-full max-w-lg overflow-hidden rounded-2xl border border-stone-200 bg-white shadow-sm">
        <div className="border-b border-stone-200 px-5 py-4">
          <div className="flex items-center gap-3">
            <span className="grid size-9 place-items-center rounded-lg bg-blue-600 font-display text-xs font-medium text-white">
              <KeyRound className="size-4" />
            </span>
            <div>
              <h1 className="font-display text-lg font-medium text-stone-950">TeleCorp Analytics</h1>
              <p className="text-xs text-stone-500">Сервер требует авторизацию по JWT</p>
            </div>
          </div>
        </div>
        {sessionStorageError && (
          <ErrorState
            title="Не удалось сохранить сессию"
            description="Разрешите сайту хранить данные в браузере или освободите место и войдите заново."
          />
        )}
        <AuthForms />
      </div>
    </div>
  );
}
