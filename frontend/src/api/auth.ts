import { adaptCompany } from './adapters';
import { apiRequest } from './client';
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

export const registerCompany = async (input: RegisterCompanyInput, signal?: AbortSignal) => {
  const challenge = await apiRequest<EmailVerificationChallenge>('/auth/register', {
    method: 'POST',
    body: input,
    skipAuth: true,
    signal,
  });
  if (!challenge?.verification_token) {
    throw new Error('Сервер не выдал запрос на подтверждение email.');
  }
  return challenge;
};

export const resendRegistrationCode = (token: string, email?: string, signal?: AbortSignal) =>
  apiRequest<EmailVerificationChallenge>('/auth/register/resend', {
    method: 'POST',
    body: { verification_token: token, email },
    skipAuth: true,
    signal,
  });

export const confirmRegistration = async (
  token: string,
  code: string,
  signal?: AbortSignal,
): Promise<{ token: string; user: AuthUser; company: Company }> => {
  const raw = await apiRequest<AuthRegisterResponse>('/auth/register/confirm', {
    method: 'POST',
    body: { verification_token: token, code },
    skipAuth: true,
    signal,
  });
  return {
    token: raw.token,
    user: raw.user,
    company: adaptCompany(raw.company),
  };
};

export const loginUser = (input: LoginInput, signal?: AbortSignal) =>
  apiRequest<AuthLoginResponse>('/auth/login', {
    method: 'POST',
    body: input,
    skipAuth: true,
    signal,
  });

export const getMe = async (signal?: AbortSignal): Promise<{ user: AuthUser; company: Company }> => {
  const raw = await apiRequest<MeResponse>('/me', { signal });
  return {
    user: raw.user,
    company: adaptCompany(raw.company),
  };
};

export const inviteManager = (input: InviteManagerRequest, signal?: AbortSignal) =>
  apiRequest<InviteManagerResponse>('/users/invite', {
    method: 'POST',
    body: input,
    signal,
  });

export const acceptInvite = (token: string, password: string, signal?: AbortSignal) =>
  apiRequest<AuthLoginResponse>('/auth/invite/accept', {
    method: 'POST',
    body: { token, password },
    skipAuth: true,
    signal,
  });
