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

export const registerCompany = async (
  input: RegisterCompanyInput,
  signal?: AbortSignal,
): Promise<{ token: string; user: AuthUser; company: Company }> => {
  const raw = await apiRequest<AuthRegisterResponse>('/auth/register', {
    method: 'POST',
    body: input,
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
