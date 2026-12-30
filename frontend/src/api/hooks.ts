import { useInfiniteQuery, useQuery } from '@tanstack/react-query';
import { ApiError } from './client';
import { queryKeys } from './queryKeys';
import { getAccountRatings, getDashboard } from './analytics';
import { getAccount, listAccounts } from './accounts';
import { listAlertRules, listAlerts, type AlertQueryFilters } from './alerts';
import { getCompany } from './company';
import { listContacts } from './contacts';
import { listEmployees } from './employees';
import { CHAT_PAGE_SIZE, getChat, getChatAnalytics, listChats, loadChatPage, type ServerChatFilters } from './chats';
import { listTags } from './tags';
import { listTokens } from './tokens';
import { listUsers } from './users';
import type { DateRange } from '@/types/api';

function retryQuery(failureCount: number, error: Error) {
  if (error instanceof ApiError && error.status >= 400 && error.status < 500 && error.status !== 408) {
    return false;
  }
  return failureCount < 1;
}

export function useAccounts(companyId: number, enabled = true) {
  return useQuery({
    queryKey: queryKeys.accounts(companyId),
    queryFn: ({ signal }) => listAccounts(companyId, signal),
    enabled: enabled && companyId > 0,
    staleTime: 60_000,
    retry: retryQuery,
  });
}

export function useAccountDetails(companyId: number, accountId?: number, range?: DateRange, enabled = true) {
  return useQuery({
    queryKey: queryKeys.accountDetails(companyId, accountId ?? 0, range?.from, range?.to),
    queryFn: ({ signal }) => getAccount(companyId, accountId ?? 0, range, signal),
    enabled: enabled && companyId > 0 && Boolean(accountId && accountId > 0),
    retry: retryQuery,
  });
}

export function useEmployees(companyId: number, enabled = true) {
  return useQuery({
    queryKey: queryKeys.employees(companyId),
    queryFn: ({ signal }) => listEmployees(companyId, signal),
    enabled: enabled && companyId > 0,
    staleTime: 60_000,
    retry: retryQuery,
  });
}

export function useContacts(companyId: number, enabled = true) {
  return useQuery({
    queryKey: queryKeys.contacts(companyId),
    queryFn: ({ signal }) => listContacts(companyId, signal),
    enabled: enabled && companyId > 0,
    staleTime: 60_000,
    retry: retryQuery,
  });
}

export function useCompany(companyId: number, enabled = true) {
  return useQuery({
    queryKey: queryKeys.company(companyId),
    queryFn: ({ signal }) => getCompany(companyId, signal),
    enabled: enabled && companyId > 0,
    staleTime: 300_000,
    retry: retryQuery,
  });
}

export function useChatPages(companyId: number, filters: ServerChatFilters, enabled: boolean) {
  return useInfiniteQuery({
    queryKey: [...queryKeys.chats(companyId, filters), 'pages'],
    initialPageParam: 0,
    queryFn: ({ pageParam, signal }) => loadChatPage(companyId, filters, pageParam, signal),
    getNextPageParam: (last, pages) => last.length === CHAT_PAGE_SIZE ? pages.length * CHAT_PAGE_SIZE : undefined,
    enabled: enabled && companyId > 0,
    retry: retryQuery,
  });
}

export function useChats(companyId: number, filters: ServerChatFilters = {}, enabled = true) {
  return useQuery({
    queryKey: queryKeys.chats(companyId, filters),
    queryFn: ({ signal }) => listChats(companyId, filters, signal),
    enabled: enabled && companyId > 0,
    retry: retryQuery,
  });
}

export function useTags(companyId: number, enabled = true) {
  return useQuery({
    queryKey: queryKeys.tags(companyId),
    queryFn: ({ signal }) => listTags(companyId, signal),
    enabled: enabled && companyId > 0,
    staleTime: 60_000,
    retry: retryQuery,
  });
}

export function useUsers(companyId: number, enabled = true) {
  return useQuery({
    queryKey: queryKeys.users(companyId),
    queryFn: ({ signal }) => listUsers(companyId, signal),
    enabled: enabled && companyId > 0,
    staleTime: 60_000,
    retry: retryQuery,
  });
}

export function useTokens(companyId: number, userId: number) {
  return useQuery({
    queryKey: queryKeys.tokens(companyId, userId),
    queryFn: ({ signal }) => listTokens(signal),
    // The last use changes outside this app, so every visit reloads the list.
    staleTime: 0,
    retry: retryQuery,
  });
}

export function useChat(companyId: number, chatId?: number) {
  return useQuery({
    queryKey: queryKeys.chat(companyId, chatId ?? 0),
    queryFn: ({ signal }) => getChat(companyId, chatId ?? 0, signal),
    enabled: companyId > 0 && chatId !== undefined,
    retry: retryQuery,
  });
}

export function useChatAnalytics(companyId: number, chatId?: number) {
  return useQuery({
    queryKey: queryKeys.chatAnalytics(companyId, chatId ?? 0),
    queryFn: ({ signal }) => getChatAnalytics(companyId, chatId ?? 0, signal),
    enabled: companyId > 0 && chatId !== undefined,
    retry: retryQuery,
  });
}

export function useAlerts(companyId: number, filters: AlertQueryFilters = {}, enabled = true) {
  return useQuery({
    queryKey: queryKeys.alerts(companyId, filters),
    queryFn: ({ signal }) => listAlerts(companyId, filters, signal),
    enabled: enabled && companyId > 0,
    retry: retryQuery,
  });
}

export function useAlertRules(companyId: number) {
  return useQuery({
    queryKey: queryKeys.alertRules(companyId),
    queryFn: ({ signal }) => listAlertRules(companyId, signal),
    enabled: companyId > 0,
    retry: retryQuery,
  });
}

export function useDashboard(companyId: number, range: DateRange, enabled = true) {
  return useQuery({
    queryKey: queryKeys.dashboard(companyId, range.from, range.to),
    queryFn: ({ signal }) => getDashboard(companyId, range, signal),
    enabled: enabled && companyId > 0,
    retry: retryQuery,
  });
}

export function useAccountRatings(companyId: number, range: DateRange, enabled = true) {
  return useQuery({
    queryKey: queryKeys.accountRatings(companyId, range.from, range.to),
    queryFn: ({ signal }) => getAccountRatings(companyId, range, signal),
    enabled: enabled && companyId > 0,
    retry: retryQuery,
  });
}
