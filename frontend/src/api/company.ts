import { adaptCompany } from './adapters';
import { apiRequest } from './client';
import type { Company, CompanyPatch, CompanyRaw } from '@/types/api';

export const getCompany = async (companyId: number, signal?: AbortSignal): Promise<Company> => {
  const raw = await apiRequest<CompanyRaw>(`/companies/${companyId}`, { signal });
  return adaptCompany(raw);
};

export const updateCompany = async (
  companyId: number,
  patch: CompanyPatch,
  signal?: AbortSignal,
): Promise<Company> => {
  const raw = await apiRequest<CompanyRaw>(`/companies/${companyId}`, {
    method: 'PATCH',
    body: patch,
    signal,
  });
  return adaptCompany(raw);
};
