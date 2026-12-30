import type { AssistantAnswer, AssistantChatCard, AssistantTurn, AuthUser } from '@/types/api';

export const ASSISTANT_HISTORY_STORAGE_KEY = 'telecorp.assistant-history';
export const MAX_STORED_EXCHANGES = 30;
/** Each distinct source requires a separate access check on restore and send. */
export const MAX_HISTORY_SOURCES = 100;
/** Keeps the request body well below the 1 MiB limit of the API. */
export const MAX_STORED_CHARS = 200_000;

const HISTORY_VERSION = 2;

/** A completed question with its answer. `id` only identifies the item in the current feed. */
export interface AssistantExchange extends Omit<AssistantAnswer, 'tools_used'> {
  id: number;
  question: string;
  /** Sources from earlier turns no longer displayed in the feed. */
  inheritedChatIds?: number[];
}

export function sourceChatIds(item: AssistantExchange): number[] {
  return [...(item.inheritedChatIds ?? []), ...item.chats.map((chat) => chat.id)];
}

let generation = 0;

/** Changes on every clear, so a request started earlier can tell that its answer is no longer wanted. */
export function assistantHistoryGeneration(): number {
  return generation;
}

export function assistantOwnerKey(authUser: AuthUser | null, companyId: number): string {
  return authUser ? `user:${authUser.company_id}:${authUser.id}` : `dev:${companyId}`;
}

export function clearAssistantHistory(): void {
  generation += 1;
  removeStored();
}

/** Later replies can repeat details from an earlier turn without citing its chat again. */
export function excludePersonalChatFromHistory(owner: string, chatId: number): void {
  const exchanges = loadAssistantHistory(owner);
  const first = exchanges.findIndex((item) => sourceChatIds(item).includes(chatId));
  if (first < 0) return;
  clearAssistantHistory();
  if (first > 0) saveAssistantHistory(owner, exchanges.slice(0, first));
}

export function loadAssistantHistory(owner: string): AssistantExchange[] {
  let raw: string | null;
  try {
    raw = sessionStorage.getItem(ASSISTANT_HISTORY_STORAGE_KEY);
  } catch {
    return [];
  }
  if (raw === null) return [];
  const exchanges = parseHistory(raw, owner);
  if (!exchanges) {
    removeStored();
    return [];
  }
  const limited = limitExchanges(exchanges);
  if (!limited.length) removeStored();
  return limited;
}

export function saveAssistantHistory(owner: string, exchanges: AssistantExchange[]): void {
  try {
    sessionStorage.setItem(
      ASSISTANT_HISTORY_STORAGE_KEY,
      JSON.stringify({ version: HISTORY_VERSION, owner, exchanges }),
    );
  } catch {
    // The dialog stays available in memory when storage is full or blocked.
  }
}

/** A source cannot be dropped independently of the answers that might repeat it. */
export function limitExchanges(exchanges: AssistantExchange[]): AssistantExchange[] {
  const sources = new Set<number>();
  for (const exchange of exchanges) {
    for (const id of sourceChatIds(exchange)) {
      sources.add(id);
      if (sources.size > MAX_HISTORY_SOURCES) return [];
    }
  }
  let start = exchanges.length;
  let chars = 0;
  while (start > 0 && exchanges.length - start < MAX_STORED_EXCHANGES) {
    const { question, answer } = exchanges[start - 1];
    chars += question.length + answer.length;
    if (chars > MAX_STORED_CHARS && start < exchanges.length) break;
    start -= 1;
  }
  const kept = exchanges.slice(start);
  if (start > 0) {
    // A later answer may repeat information without a new tool call.
    const ids = new Set(exchanges.slice(0, start).flatMap(sourceChatIds));
    for (const id of kept[0].inheritedChatIds ?? []) ids.add(id);
    if (ids.size) kept[0] = { ...kept[0], inheritedChatIds: [...ids] };
  }
  return kept;
}

/** Pairs with a blank side are skipped: the API rejects the whole request because of them. */
export function toAssistantTurns(exchanges: AssistantExchange[]): AssistantTurn[] {
  return exchanges
    .filter(({ question, answer }) => question.trim() && answer.trim())
    .flatMap(({ question, answer }): AssistantTurn[] => [
      { role: 'user', content: question },
      { role: 'assistant', content: answer },
    ]);
}

function removeStored(): void {
  try {
    sessionStorage.removeItem(ASSISTANT_HISTORY_STORAGE_KEY);
  } catch {
    // Ignore storage errors in restricted environments.
  }
}

function parseHistory(raw: string, owner: string): AssistantExchange[] | null {
  let stored: unknown;
  try {
    stored = JSON.parse(raw);
  } catch {
    return null;
  }
  if (!isRecord(stored) || stored.version !== HISTORY_VERSION || stored.owner !== owner) return null;
  if (!Array.isArray(stored.exchanges) || !stored.exchanges.every(isExchange)) return null;
  return stored.exchanges.map((exchange, index) => ({ ...exchange, id: index }));
}

function isExchange(value: unknown): value is AssistantExchange {
  return (
    isRecord(value) &&
    typeof value.question === 'string' &&
    typeof value.answer === 'string' &&
    typeof value.degraded === 'boolean' &&
    typeof value.history_truncated === 'boolean' &&
    (value.inheritedChatIds === undefined ||
      (Array.isArray(value.inheritedChatIds) && value.inheritedChatIds.every(Number.isSafeInteger))) &&
    Array.isArray(value.chats) &&
    value.chats.every(isChatCard)
  );
}

function isChatCard(value: unknown): value is AssistantChatCard {
  return (
    isRecord(value) &&
    Number.isSafeInteger(value.id) &&
    typeof value.contact_name === 'string' &&
    typeof value.status === 'string' &&
    typeof value.reason === 'string' &&
    typeof value.url === 'string'
  );
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}
