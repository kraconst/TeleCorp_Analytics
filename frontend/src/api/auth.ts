import { adaptCompany } from './adapters';
import { ApiError, apiRequest } from './client';
import type {
  AuthLoginResponse,
  AuthRegisterResponse,
  AuthUser,
  Company,
  InviteManagerRequest,
  InviteManagerResponse,
  MeResponse,
} from '@/types/api';

export interface RegisterCompanyInput {
  company_name: string;
  owner_name: string;
  email: string;
  password: string;
  timezone?: string;
  no_reply_threshold?: number;
}

export interface LoginInput {
  email: string;
  password: string;
}

export interface EmailVerificationChallenge {
  verification_token: string;
  masked_email: string;
  expires_at: string;
  resend_at: string;
  delivery_failed?: boolean;
}

const resendDelay = 'Письмо можно запросить раз в минуту. Подождите и повторите отправку.';
const authErrors = {
  '/auth/register': {
    400: 'Проверьте данные компании, email и пароль.',
    409: 'Не удалось зарегистрировать компанию с этим email. Проверьте адрес или перейдите ко входу.',
    429: resendDelay,
    503: 'Подтверждение email временно недоступно. Повторите регистрацию позже.',
  },
  '/auth/register/resend': {
    400: 'Проверьте новый email и повторите отправку.',
    409: 'Не удалось обновить код. Проверьте адрес или начните регистрацию заново.',
    429: resendDelay,
    503: 'Не удалось отправить код. Повторите отправку позже.',
  },
  '/auth/register/confirm': {
    400: 'Код неверный или больше не действует. Проверьте код из последнего письма или запросите новый.',
    409: 'Не удалось завершить регистрацию. Попробуйте войти или исправьте email.',
    503: 'Не удалось проверить код. Повторите попытку позже.',
  },
  '/auth/login': {
    400: 'Проверьте email и пароль.',
    401: 'Неверный email или пароль.',
    503: 'Авторизация сейчас недоступна на сервере. Обратитесь к администратору.',
  },
  '/users/invite': {
    400: 'Проверьте email и убедитесь, что выбран активный сотрудник.',
    401: 'Сессия завершена. Войдите заново.',
    403: 'Отправлять приглашения может только владелец компании.',
    404: 'Сотрудник не найден. Обновите список и выберите сотрудника заново.',
    409: 'Не удалось отправить приглашение. Проверьте email и доступ сотрудника.',
    429: resendDelay,
    503: 'Не удалось отправить письмо с приглашением. Повторите отправку позже.',
  },
  '/auth/invite/accept': {
    400: 'Проверьте пароль. Нужно не менее 8 символов и не более 72 байт.',
    409: 'Приглашение недоступно. Обратитесь к владельцу компании.',
    503: 'Не удалось принять приглашение. Откройте ссылку позже.',
  },
};

async function authPost<T>(path: keyof typeof authErrors, body: unknown, signal?: AbortSignal): Promise<T> {
  try {
    return await apiRequest<T>(path, { method: 'POST', body, skipAuth: path !== '/users/invite', signal });
  } catch (error) {
    if (!(error instanceof ApiError) || !error.status || error.isTimeout) throw error;
    // Keep local session errors and the authenticated request's 401 handling intact.
    if (error.status === 401 && path !== '/auth/login' && error.payload === undefined) throw error;
    const messages: Partial<Record<number, string>> = authErrors[path];
    let message = messages[error.status];
    if (error.status === 400 && error.message === 'email verification is invalid or expired') {
      if (path === '/auth/register/resend') message = 'Срок регистрации истёк. Нажмите «Начать заново».';
      if (path === '/auth/invite/accept') message = 'Ссылка недействительна или устарела. Попросите владельца прислать новое приглашение.';
    }
    throw new ApiError(error.status, message ?? 'Не удалось выполнить запрос. Повторите попытку позже.', error.isTimeout, error.payload);
  }
}

export const registerCompany = async (input: RegisterCompanyInput, signal?: AbortSignal) => {
  const challenge = await authPost<EmailVerificationChallenge>('/auth/register', input, signal);
  if (!challenge?.verification_token) {
    throw new Error('Сервер не выдал запрос на подтверждение email.');
  }
  return challenge;
};

export const resendRegistrationCode = (token: string, email?: string, signal?: AbortSignal) =>
  authPost<EmailVerificationChallenge>('/auth/register/resend', { verification_token: token, email }, signal);

export const confirmRegistration = async (
  token: string,
  code: string,
  signal?: AbortSignal,
): Promise<{ token: string; user: AuthUser; company: Company }> => {
  const raw = await authPost<AuthRegisterResponse>('/auth/register/confirm', { verification_token: token, code }, signal);
  return {
    token: raw.token,
    user: raw.user,
    company: adaptCompany(raw.company),
  };
};

export const loginUser = (input: LoginInput, signal?: AbortSignal) =>
  authPost<AuthLoginResponse>('/auth/login', input, signal);

export const getMe = async (signal?: AbortSignal): Promise<{ user: AuthUser; company: Company }> => {
  const raw = await apiRequest<MeResponse>('/me', { signal });
  return {
    user: raw.user,
    company: adaptCompany(raw.company),
  };
};

export const inviteManager = (input: InviteManagerRequest, signal?: AbortSignal) =>
  authPost<InviteManagerResponse>('/users/invite', input, signal);

export const acceptInvite = (token: string, password: string, signal?: AbortSignal) =>
  authPost<AuthLoginResponse>('/auth/invite/accept', { token, password }, signal);
