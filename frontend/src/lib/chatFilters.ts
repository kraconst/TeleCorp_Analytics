import type { Account, Chat, ChatListItem, Contact, Employee } from '@/types/api';

export function enrichChats(
  chats: Chat[],
  contacts: Contact[],
  accounts: Account[],
  employees: Employee[],
): ChatListItem[] {
  const contactsById = new Map(contacts.map((contact) => [contact.id, contact]));
  const accountsById = new Map(accounts.map((account) => [account.id, account]));
  const employeesById = new Map(employees.map((employee) => [employee.id, employee]));
  return chats.map((chat) => {
    const account = accountsById.get(chat.account_id) ?? null;
    return {
      ...chat,
      contact: contactsById.get(chat.contact_id) ?? null,
      account,
      employee: account ? (employeesById.get(account.employee_id) ?? null) : null,
    };
  });
}

// New activity can shift a chat onto another page. Keep the first (newest) occurrence.
export function mergeChatPages(pages: Chat[][]): Chat[] {
  const chats = new Map<number, Chat>();
  for (const page of pages) {
    for (const chat of page) {
      if (!chats.has(chat.id)) chats.set(chat.id, chat);
    }
  }
  return [...chats.values()];
}

export const personalChatTagSlug = 'личный-чат';

export function isConfirmedPersonalChat(chat: Pick<Chat, 'tags'>): boolean {
  return chat.tags?.some((tag) => tag.slug === personalChatTagSlug && tag.source === 'manual' && tag.state === 'active') ?? false;
}

export function contactDisplayName(chat: Pick<ChatListItem, 'contact' | 'contact_id'>): string {
  return chat.contact?.name || `Контакт #${chat.contact_id}`;
}

export function mergeMessagesById<T extends { id: number }>(pages: T[][]): T[] {
  const messages = new Map<number, T>();
  pages
    .slice()
    .reverse()
    .flat()
    .forEach((message) => messages.set(message.id, message));
  return [...messages.values()];
}
