import { AUTH_TOKEN_STORAGE_KEY } from '@/config/env';
import type { ApiRequestOptions } from '@/types/api';

const API_PREFIX = '/api';
const DEFAULT_TIMEOUT = 15_000;

let unauthorizedHandler: (() => void) | null = null;
let authGeneration = 0;

export function setUnauthorizedHandler(handler: (() => void) | null): void {
  unauthorizedHandler = handler;
}

function storedToken(): string | null {
  try {
    return localStorage.getItem(AUTH_TOKEN_STORAGE_KEY);
  } catch {
    return null;
  }
}

// A tab may only issue requests under the identity it actually loaded.
// The storage event can arrive after the next click.
let tabToken = storedToken();
let loginBlocked = false;

export function getAuthToken(): string | null {
  return tabToken;
}

export function authChangedElsewhere(): boolean {
  return tabToken !== storedToken();
}

export function setAuthToken(token: string): boolean {
  try {
    if (!token) throw new Error('Missing session token');
    localStorage.setItem(AUTH_TOKEN_STORAGE_KEY, token);
    if (storedToken() !== token) throw new Error('Session storage unavailable');
  } catch {
    // A failed login must not fall back to the previous user or to anonymous access.
    clearAuthToken();
    loginBlocked = true;
    return false;
  }
  authGeneration += 1;
  tabToken = token;
  loginBlocked = false;
  return true;
}

export function clearAuthToken(): void {
  authGeneration += 1;
  try {
    if (!authChangedElsewhere()) localStorage.removeItem(AUTH_TOKEN_STORAGE_KEY);
  } catch {
    // Ignore storage errors in restricted environments.
  } finally {
    tabToken = null;
  }
}

export class ApiError extends Error {
  readonly status: number;
  readonly isTimeout: boolean;
  readonly payload?: unknown;

  constructor(status: number, message: string, isTimeout = false, payload?: unknown) {
    super(message);
    this.name = 'ApiError';
    this.status = status;
    this.isTimeout = isTimeout;
    this.payload = payload;
  }
}

export function withCompany(
  path: string,
  companyId: number,
  params: Record<string, string | number | boolean | undefined> = {},
): string {
  const search = new URLSearchParams();
  search.set('company_id', String(companyId));
  Object.entries(params).forEach(([key, value]) => {
    if (value !== undefined && value !== '') search.set(key, String(value));
  });
  return `${path}?${search.toString()}`;
}

function errorMessage(payload: unknown, status: number): string {
  if (payload && typeof payload === 'object' && 'error' in payload) {
    const message = (payload as { error?: unknown }).error;
    if (typeof message === 'string' && message.trim()) return message;
  }
  if (typeof payload === 'string' && payload.trim() && !payload.trim().startsWith('<')) {
    return payload.slice(0, 300);
  }
  if (status === 401) return 'Требуется авторизация';
  if (status === 404) return 'Запрошенные данные не найдены';
  if (status === 403) return 'Действие запрещено сервером';
  if (status >= 500) return 'Сервер временно недоступен';
  return `Ошибка запроса (${status})`;
}

function hasAuthorizationHeader(headers: HeadersInit | undefined): boolean {
  if (!headers) return false;
  if (headers instanceof Headers) return headers.has('Authorization');
  if (Array.isArray(headers)) {
    return headers.some(([key]) => key.toLowerCase() === 'authorization');
  }
  return Object.keys(headers).some((key) => key.toLowerCase() === 'authorization');
}

export async function apiRequest<T>(path: string, options: ApiRequestOptions = {}): Promise<T> {
  const { body, timeoutMs = DEFAULT_TIMEOUT, skipAuth = false, signal: externalSignal, headers, ...init } = options;
  if (!skipAuth && loginBlocked) {
    throw new ApiError(401, 'Сессия не сохранена. Войдите заново.');
  }
  if (!skipAuth && authChangedElsewhere()) {
    unauthorizedHandler?.();
    throw new ApiError(401, 'Сессия изменилась в другой вкладке. Войдите заново.');
  }
  const controller = new AbortController();
  let didTimeout = false;
  const timeout = window.setTimeout(() => {
    didTimeout = true;
    controller.abort();
  }, timeoutMs);
  const abortFromParent = () => controller.abort();
  externalSignal?.addEventListener('abort', abortFromParent, { once: true });

  const token = !skipAuth ? getAuthToken() : null;
  const requestAuthGeneration = authGeneration;
  const explicitAuth = hasAuthorizationHeader(headers);
  const requestHeaders: Record<string, string> = {
    Accept: 'application/json',
    ...(body !== undefined ? { 'Content-Type': 'application/json' } : {}),
  };
  if (token && !explicitAuth) {
    requestHeaders.Authorization = `Bearer ${token}`;
  }
  if (headers) {
    new Headers(headers).forEach((value, key) => {
      requestHeaders[key] = value;
    });
  }

  try {
    const response = await fetch(`${API_PREFIX}${path}`, {
      ...init,
      headers: requestHeaders,
      body: body !== undefined ? JSON.stringify(body) : undefined,
      signal: controller.signal,
    });
    const text = await response.text();
    if (!skipAuth && requestAuthGeneration !== authGeneration) {
      throw new ApiError(401, 'Сессия завершена.');
    }
    if (!skipAuth && authChangedElsewhere()) {
      unauthorizedHandler?.();
      throw new ApiError(401, 'Сессия изменилась в другой вкладке. Войдите заново.');
    }
    let payload: unknown = null;
    if (text) {
      try {
        payload = JSON.parse(text);
      } catch {
        payload = text;
      }
    }
    if (!response.ok) {
      if (
        response.status === 401 &&
        !skipAuth &&
        !explicitAuth &&
        !controller.signal.aborted &&
        requestAuthGeneration === authGeneration &&
        token === getAuthToken()
      ) {
        unauthorizedHandler?.();
      }
      throw new ApiError(response.status, errorMessage(payload, response.status), false, payload);
    }
    return payload as T;
  } catch (error) {
    if (error instanceof ApiError) throw error;
    if (externalSignal?.aborted) throw new ApiError(0, 'Запрос отменён');
    if (didTimeout) throw new ApiError(408, 'Сервер не ответил вовремя', true);
    if (error instanceof DOMException && error.name === 'AbortError') {
      throw new ApiError(0, 'Запрос отменён');
    }
    throw new ApiError(0, 'Не удалось связаться с сервером. Проверьте подключение и Vite proxy.');
  } finally {
    window.clearTimeout(timeout);
    externalSignal?.removeEventListener('abort', abortFromParent);
  }
}
