import { apiRequest, withCompany } from './client';
import type { ChatTag, TagColor } from '@/types/api';

export type TagFormValues = { name: string; color: TagColor };

export const listTags = (companyId: number, signal?: AbortSignal) =>
  apiRequest<ChatTag[]>(withCompany('/tags', companyId), { signal });

export const createTag = (companyId: number, body: TagFormValues) =>
  apiRequest<ChatTag>(withCompany('/tags', companyId), { method: 'POST', body });

export const updateTag = (companyId: number, tagId: number, body: TagFormValues) =>
  apiRequest<ChatTag>(withCompany(`/tags/${tagId}`, companyId), { method: 'PATCH', body });

export const deleteTag = (companyId: number, tagId: number) =>
  apiRequest<{ status: 'deleted' }>(withCompany(`/tags/${tagId}`, companyId), { method: 'DELETE' });

export const setChatTag = (companyId: number, chatId: number, tagId: number, attached: boolean) =>
  apiRequest<{ status: 'attached' | 'detached' }>(withCompany(`/chats/${chatId}/tags/${tagId}`, companyId), {
    method: attached ? 'PUT' : 'DELETE',
  });
