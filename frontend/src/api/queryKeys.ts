import type { AlertQueryFilters } from './alerts';
import type { ServerChatFilters } from './chats';

export const queryKeys = {
  accounts: (companyId: number) => ['accounts', companyId] as const,
  firstImports: (companyId: number) => ['first-import', companyId] as const,
  account: (companyId: number, accountId: number) => ['accounts', companyId, accountId] as const,
  accountDetails: (companyId: number, accountId: number, from?: string, to?: string) =>
    ['accounts', companyId, accountId, { from, to }] as const,
  employees: (companyId: number) => ['employees', companyId] as const,
  contacts: (companyId: number) => ['contacts', companyId] as const,
  chats: (companyId: number, filters: ServerChatFilters = {}) =>
    [
      'chats',
      'list',
      companyId,
      {
        status: filters.status,
        employeeId: filters.employeeId,
        accountId: filters.accountId,
        query: filters.query,
        unanswered: filters.unanswered,
        problematic: filters.problematic,
        tags: filters.tags?.join(','),
        excludeTags: filters.excludeTags?.join(','),
        priority: filters.priority,
        from: filters.from,
        to: filters.to,
      },
    ] as const,
  chatLists: (companyId: number) => ['chats', 'list', companyId] as const,
  chatDetails: (companyId: number) => ['chats', 'detail', companyId] as const,
  tags: (companyId: number) => ['tags', companyId] as const,
  users: (companyId: number) => ['users', companyId] as const,
  tokens: (companyId: number, userId: number) => ['tokens', companyId, userId] as const,
  chat: (companyId: number, chatId: number) => ['chats', 'detail', companyId, chatId] as const,
  chatAnalytics: (companyId: number, chatId: number) =>
    ['chats', 'analytics', companyId, chatId] as const,
  allChatAnalytics: (companyId: number) => ['chats', 'analytics', companyId] as const,
  messages: (companyId: number, chatId: number, total: number) =>
    ['chats', 'messages', companyId, chatId, total] as const,
  summary: (companyId: number, chatId: number) => ['chats', 'summary', companyId, chatId] as const,
  allChatSummaries: (companyId: number) => ['chats', 'summary', companyId] as const,
  alertsAll: (companyId: number) => ['alerts', companyId] as const,
  alertRules: (companyId: number) => ['alert-rules', companyId] as const,
  alerts: (companyId: number, filters: AlertQueryFilters = {}) =>
    ['alerts', companyId, { resolved: filters.resolved ?? 'false', type: filters.type, ruleId: filters.ruleId }] as const,
  company: (companyId: number) => ['company', companyId] as const,
  dashboardRanges: (companyId: number) => ['analytics', 'dashboard', companyId] as const,
  dashboard: (companyId: number, from: string, to: string) =>
    ['analytics', 'dashboard', companyId, from, to] as const,
  accountRatingRanges: (companyId: number) => ['analytics', 'accounts', companyId] as const,
  accountRatings: (companyId: number, from: string, to: string) =>
    ['analytics', 'accounts', companyId, from, to] as const,
};
