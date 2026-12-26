import { adaptAccountDetails } from './adapters';
import { ApiError, apiRequest, withCompany } from './client';
import type {
  Account,
  AccountDetails,
  AccountDetailsRaw,
  ConnectMode,
  ConnectState,
  DateRange,
  DisconnectResult,
  SyncResult,
} from '@/types/api';

export interface AccountInput {
  employee_id: number;
  phone: string;
  username?: string;
}

export const listAccounts = (companyId: number, signal?: AbortSignal) =>
  apiRequest<Account[]>(withCompany('/accounts', companyId), { signal }).then((data) => data ?? []);

export const getAccount = async (
  companyId: number,
  accountId: number,
  range?: DateRange,
  signal?: AbortSignal,
): Promise<AccountDetails> => {
  const raw = await apiRequest<AccountDetailsRaw>(
    withCompany(`/accounts/${accountId}`, companyId, range ? { from: range.from, to: range.to } : {}),
    { signal },
  );
  return adaptAccountDetails(raw);
};

export const createAccount = async (companyId: number, input: AccountInput, signal?: AbortSignal) => {
  try {
    return await apiRequest<Account>(withCompany('/accounts', companyId), {
      method: 'POST',
      body: { company_id: companyId, ...input },
      signal,
    });
  } catch (error) {
    if (error instanceof ApiError && error.status === 409 && error.message === 'resource conflict') {
      throw new ApiError(
        error.status,
        'Аккаунт с этим номером уже добавлен. Найдите его в списке аккаунтов и продолжите подключение там.',
        error.isTimeout,
        error.payload,
      );
    }
    throw error;
  }
};

export const assignAccount = (
  companyId: number,
  accountId: number,
  employeeId: number,
  signal?: AbortSignal,
) =>
  apiRequest<{ status: string }>(withCompany(`/accounts/${accountId}/assign`, companyId), {
    method: 'POST',
    body: { employee_id: employeeId },
    signal,
  });

export const startAccountConnect = (
  companyId: number,
  accountId: number,
  mode: ConnectMode = 'phone',
  signal?: AbortSignal,
) =>
  apiRequest<ConnectState>(withCompany(`/accounts/${accountId}/connect`, companyId), {
    method: 'POST',
    body: { mode },
    timeoutMs: 65_000,
    signal,
  });

export const getAccountConnectStatus = (
  companyId: number,
  accountId: number,
  signal?: AbortSignal,
) =>
  apiRequest<ConnectState>(withCompany(`/accounts/${accountId}/connect/status`, companyId), {
    signal,
  });

export const confirmAccountConnect = (
  companyId: number,
  accountId: number,
  payload: { code?: string; password?: string },
  signal?: AbortSignal,
) =>
  apiRequest<ConnectState>(withCompany(`/accounts/${accountId}/confirm`, companyId), {
    method: 'POST',
    body: payload,
    timeoutMs: 65_000,
    signal,
  });

export const cancelAccountConnect = (
  companyId: number,
  accountId: number,
  signal?: AbortSignal,
) =>
  apiRequest<{ status: string }>(withCompany(`/accounts/${accountId}/connect/cancel`, companyId), {
    method: 'POST',
    timeoutMs: 30_000,
    signal,
  });

export const disconnectAccount = (
  companyId: number,
  accountId: number,
  signal?: AbortSignal,
) =>
  apiRequest<DisconnectResult>(withCompany(`/accounts/${accountId}/disconnect`, companyId), {
    method: 'POST',
    timeoutMs: 30_000,
    signal,
  });

export const syncAccount = (
  companyId: number,
  accountId: number,
  signal?: AbortSignal,
) =>
  apiRequest<SyncResult>(withCompany(`/accounts/${accountId}/sync`, companyId), {
    method: 'POST',
    // SyncTimeout is 10 minutes on the API. Allow time for the response and proxy.
    timeoutMs: 615_000,
    signal,
  });
