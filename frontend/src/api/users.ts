import { apiRequest, withCompany } from './client';
import type { AuthUser } from '@/types/api';

/** Only an owner may list the users of the company. */
export const listUsers = (companyId: number, signal?: AbortSignal) =>
  apiRequest<AuthUser[]>(withCompany('/users', companyId), { signal }).then((data) => data ?? []);
