import { apiRequest } from './client';
import type { ApiToken, CreateApiTokenRequest, CreatedApiToken } from '@/types/api';

// The API takes the company and the user from the JWT, so `company_id` is not sent.
export const listTokens = (signal?: AbortSignal) => apiRequest<ApiToken[]>('/tokens', { signal });

/** The response is the only place where the API returns the secret. Do not put it into a cache. */
export const createToken = (body: CreateApiTokenRequest, signal?: AbortSignal) =>
  apiRequest<CreatedApiToken>('/tokens', { method: 'POST', body, signal });

export const revokeToken = (tokenId: number) =>
  apiRequest<null>(`/tokens/${tokenId}`, { method: 'DELETE' });
