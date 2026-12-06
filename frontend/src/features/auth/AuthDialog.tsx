import { zodResolver } from '@hookform/resolvers/zod';
import { useMutation } from '@tanstack/react-query';
import { KeyRound, ShieldCheck } from 'lucide-react';
import { useForm } from 'react-hook-form';
import { z } from 'zod';
import { minutesToDuration } from '@/api/adapters';
import { loginUser, registerCompany } from '@/api/auth';
import { ApiError } from '@/api/client';
import { useToast } from '@/components/feedback/ToastProvider';
import { Button } from '@/components/ui/Button';
import { Dialog } from '@/components/ui/Dialog';
import { Input } from '@/components/ui/Input';
import { ErrorState } from '@/components/ui/States';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/Tabs';
import { useDevSession } from '@/context/DevSessionContext';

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
  noReplyThresholdMinutes: z.number().int().min(1, 'Минимум 1 минута').max(10080, 'Максимум 7 дней'),
});
type RegisterFormValues = z.infer<typeof registerSchema>;

function authErrorText(error: Error): string {
  if (error instanceof ApiError && error.status === 503) {
    return 'Авторизация отключена на сервере (не задан JWT_SECRET в .env). Задайте JWT_SECRET для входа или используйте Dev Session при AUTH_REQUIRED=false.';
  }
  return error.message;
}

export function AuthForms({ onCancel }: { onCancel?: () => void }) {
  const { loginWithToken } = useDevSession();
  const { showToast } = useToast();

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
      timezone: 'Europe/Moscow',
      noReplyThresholdMinutes: 120,
    },
  });

  const loginMutation = useMutation({
    mutationFn: (values: LoginFormValues) => loginUser(values),
    onSuccess: (result) => {
      loginWithToken(result.token, result.user);
      showToast(`Вход выполнен: ${result.user.email}`);
    },
  });

  const registerMutation = useMutation({
    mutationFn: (values: RegisterFormValues) =>
      registerCompany({
        company_name: values.company_name,
        owner_name: values.owner_name,
        email: values.email,
        password: values.password,
        timezone: values.timezone || undefined,
        no_reply_threshold: minutesToDuration(values.noReplyThresholdMinutes),
      }),
    onSuccess: (result) => {
      loginWithToken(result.token, result.user, result.company);
      showToast(`Компания «${result.company.name}» создана`);
    },
  });

  return (
    <Tabs defaultValue="login" className="p-5">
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
          {loginMutation.isError && <ErrorState description={authErrorText(loginMutation.error)} />}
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
          <div className="grid gap-3 sm:grid-cols-2">
            <label className="block text-xs font-medium text-stone-600">
              Часовой пояс
              <Input
                className="mt-2"
                placeholder="Europe/Moscow"
                {...registerForm.register('timezone')}
              />
            </label>
            <label className="block text-xs font-medium text-stone-600">
              Порог без ответа (мин)
              <Input
                className="mt-2 tabular-nums"
                type="number"
                min={1}
                max={10080}
                {...registerForm.register('noReplyThresholdMinutes', { valueAsNumber: true })}
              />
              {registerForm.formState.errors.noReplyThresholdMinutes && (
                <span className="mt-1 block text-red-600">
                  {registerForm.formState.errors.noReplyThresholdMinutes.message}
                </span>
              )}
            </label>
          </div>
          {registerMutation.isError && (
            <ErrorState description={authErrorText(registerMutation.error)} />
          )}
          <div className="flex justify-end gap-2 border-t border-stone-200 pt-4">
            {onCancel && (
              <Button variant="ghost" onClick={onCancel}>
                Отмена
              </Button>
            )}
            <Button type="submit" disabled={registerMutation.isPending}>
              {registerMutation.isPending ? 'Регистрируем…' : 'Создать компанию'}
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
  const { dismissAuthRequired } = useDevSession();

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
        <AuthForms />
        <div className="flex items-center justify-between gap-2 border-t border-stone-200 bg-stone-50 px-5 py-3 text-xs text-stone-500">
          <span className="flex items-center gap-1.5">
            <ShieldCheck className="size-4 text-stone-500" /> Если на сервере AUTH_REQUIRED=false:
          </span>
          <Button variant="ghost" size="sm" onClick={dismissAuthRequired}>
            Попробовать Dev Session
          </Button>
        </div>
      </div>
    </div>
  );
}
