import { ApiError, apiRequest, withCompany } from './client';
import type {
  Chat,
  ChatAnalytics,
  ChatDetails,
  ChatPriority,
  ChatStatus,
  ChatSummary,
  Message,
  RiskLevel,
} from '@/types/api';

export interface ServerChatFilters {
  status?: ChatStatus;
  employeeId?: number;
  accountId?: number;
  priority?: ChatPriority;
  unanswered?: boolean;
  problematic?: boolean;
  tags?: string[];
  excludeTags?: string[];
  query?: string;
  from?: string;
  to?: string;
  sort?: 'last_message' | 'awaiting_reply';
  limit?: number;
  offset?: number;
}

const listChatPage = (
  companyId: number,
  filters: ServerChatFilters = {},
  signal?: AbortSignal,
) =>
  apiRequest<Chat[]>(
    withCompany('/chats', companyId, {
      status: filters.status,
      employee_id: filters.employeeId,
      account_id: filters.accountId,
      priority: filters.priority,
      unanswered: filters.unanswered ? 'true' : undefined,
      problematic: filters.problematic ? 'true' : undefined,
      tag: filters.tags?.join(',') || undefined,
      exclude_tag: filters.excludeTags?.join(',') || undefined,
      q: filters.query?.trim() || undefined,
      from: filters.from,
      to: filters.to,
      sort: filters.sort,
      limit: filters.limit,
      offset: filters.offset,
    }),
    { signal },
  ).then((data) => data ?? []);

export const CHAT_PAGE_SIZE = 100;

export async function loadChatPage(companyId: number, filters: ServerChatFilters, offset: number, signal?: AbortSignal) {
  const page = await listChatPage(companyId, { ...filters, limit: CHAT_PAGE_SIZE, offset }, signal);
  if (!Array.isArray(page) || page.length > CHAT_PAGE_SIZE) {
    throw new ApiError(502, 'Некорректная страница чатов.');
  }
  return page;
}

export async function listChats(companyId: number, filters: ServerChatFilters = {}, signal?: AbortSignal) {
  signal?.throwIfAborted();
  if (filters.limit !== undefined || filters.offset !== undefined) {
    return listChatPage(companyId, filters, signal);
  }

  // The board, exports and dashboard need the full filtered result. Activity can
  // move a chat across page boundaries, so advance by rows, not unique IDs.
  const chats = new Map<number, Chat>();
  for (let offset = 0; ; offset += CHAT_PAGE_SIZE) {
    signal?.throwIfAborted();
    const page = await loadChatPage(companyId, filters, offset, signal);
    const previousSize = chats.size;
    for (const chat of page) {
      if (!chats.has(chat.id)) chats.set(chat.id, chat);
    }
    if (page.length < CHAT_PAGE_SIZE) return Array.from(chats.values());
    if (previousSize === chats.size) {
      throw new ApiError(502, 'Сервер повторил страницу чатов. Обновите список.');
    }
  }
}

export const getChat = (companyId: number, chatId: number, signal?: AbortSignal) =>
  apiRequest<ChatDetails>(withCompany(`/chats/${chatId}`, companyId), { signal });

export const updateChatStatus = (
  companyId: number,
  chatId: number,
  status: ChatStatus,
  signal?: AbortSignal,
) =>
  apiRequest<{ status: string }>(withCompany(`/chats/${chatId}/status`, companyId), {
    method: 'POST',
    body: { status },
    signal,
  });

export const listMessages = (
  companyId: number,
  chatId: number,
  limit: number,
  offset: number,
  signal?: AbortSignal,
) =>
  apiRequest<Message[]>(withCompany(`/chats/${chatId}/messages`, companyId, { limit, offset }), {
    signal,
  }).then((data) => data ?? []);

export const getChatAnalytics = (companyId: number, chatId: number, signal?: AbortSignal) =>
  apiRequest<ChatAnalytics>(withCompany(`/chats/${chatId}/analytics`, companyId), { signal });

export const getChatSummary = (companyId: number, chatId: number, signal?: AbortSignal) =>
  apiRequest<ChatSummary>(withCompany(`/chats/${chatId}/summary`, companyId), { signal });

export interface SummaryInput {
  topic: string;
  agreements: string;
  next_step: string;
  open_questions: string;
  risk: RiskLevel;
  last_message_id: number;
  base_generated_at?: string;
}

export const upsertChatSummary = (
  companyId: number,
  chatId: number,
  input: SummaryInput,
  signal?: AbortSignal,
) =>
  apiRequest<{ status: string }>(withCompany(`/chats/${chatId}/summary`, companyId), {
    method: 'POST',
    body: input,
    signal,
  });

export const generateChatSummary = (
  companyId: number,
  chatId: number,
  signal?: AbortSignal,
) =>
  apiRequest<ChatSummary>(
    withCompany(`/chats/${chatId}/summary/generate`, companyId, { force: true }),
    { method: 'POST', timeoutMs: 45_000, signal },
  );
