import { apiRequest, withCompany } from './client';
import type { AssistantAnswer, AssistantQueryRequest } from '@/types/api';

export const queryAssistant = (
  companyId: number,
  query: AssistantQueryRequest,
  signal?: AbortSignal,
) =>
  apiRequest<AssistantAnswer>(withCompany('/assistant/query', companyId), {
    method: 'POST',
    body: query,
    // ASSISTANT_TIMEOUT can be raised to 5 minutes on the API. Allow time for the response and proxy.
    timeoutMs: 315_000,
    signal,
  });
