import { useQueryClient } from '@tanstack/react-query';
import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useState,
  type ReactNode,
} from 'react';
import { getMe } from '@/api/auth';
import {
  clearAuthToken,
  getAuthToken,
  setAuthToken,
  setUnauthorizedHandler,
} from '@/api/client';
import { queryKeys } from '@/api/queryKeys';
import { DEFAULT_COMPANY_ID, DEV_SESSION_STORAGE_KEY } from '@/config/env';
import type { ActiveUserRole, AuthUser, Company } from '@/types/api';

export interface DevSession {
  companyId: number;
  role: ActiveUserRole;
  employeeId: number | null;
}

interface DevSessionContextValue {
  session: DevSession;
  updateSession: (patch: Partial<DevSession>) => void;
  authUser: AuthUser | null;
  isAuthenticated: boolean;
  authLoading: boolean;
  authRequired: boolean;
  authDialogOpen: boolean;
  setAuthDialogOpen: (open: boolean) => void;
  loginWithToken: (token: string, user: AuthUser, company?: Company) => void;
  logout: () => void;
  dismissAuthRequired: () => void;
}

const defaultSession: DevSession = { companyId: DEFAULT_COMPANY_ID, role: 'owner', employeeId: null };
const DevSessionContext = createContext<DevSessionContextValue | null>(null);

function loadSession(): DevSession {
  try {
    const parsed: unknown = JSON.parse(localStorage.getItem(DEV_SESSION_STORAGE_KEY) ?? 'null');
    if (!parsed || typeof parsed !== 'object') return defaultSession;
    const value = parsed as Partial<DevSession>;
    return {
      companyId: Number.isSafeInteger(value.companyId) && (value.companyId ?? 0) > 0 ? value.companyId! : 1,
      role: value.role === 'manager' ? 'manager' : 'owner',
      employeeId: Number.isSafeInteger(value.employeeId) && (value.employeeId ?? 0) > 0 ? value.employeeId! : null,
    };
  } catch {
    return defaultSession;
  }
}

export function DevSessionProvider({ children }: { children: ReactNode }) {
  const queryClient = useQueryClient();
  const [devSession, setDevSession] = useState<DevSession>(loadSession);
  const [authUser, setAuthUser] = useState<AuthUser | null>(null);
  const [authLoading, setAuthLoading] = useState<boolean>(() => Boolean(getAuthToken()));
  const [authRequired, setAuthRequired] = useState(false);
  const [authDialogOpen, setAuthDialogOpen] = useState(false);

  useEffect(() => {
    setUnauthorizedHandler(() => {
      clearAuthToken();
      setAuthUser(null);
      setAuthRequired(true);
      void queryClient.cancelQueries();
    });
    return () => setUnauthorizedHandler(null);
  }, [queryClient]);

  useEffect(() => {
    const token = getAuthToken();
    if (!token) return;
    const controller = new AbortController();
    getMe(controller.signal)
      .then((me) => {
        if (controller.signal.aborted) return;
        setAuthUser(me.user);
        setAuthRequired(false);
        queryClient.setQueryData(queryKeys.company(me.user.company_id), me.company);
      })
      .catch(() => {
        if (controller.signal.aborted) return;
        clearAuthToken();
        setAuthUser(null);
      })
      .finally(() => {
        if (!controller.signal.aborted) setAuthLoading(false);
      });
    return () => controller.abort();
  }, [queryClient]);

  const updateSession = useCallback(
    (patch: Partial<DevSession>) => {
      void queryClient.cancelQueries();
      queryClient.clear();
      setDevSession((current) => {
        const next = { ...current, ...patch };
        if (next.role === 'owner') next.employeeId = null;
        try {
          localStorage.setItem(DEV_SESSION_STORAGE_KEY, JSON.stringify(next));
        } catch {
          // The session remains usable when storage is blocked.
        }
        return next;
      });
    },
    [queryClient],
  );

  const loginWithToken = useCallback(
    (token: string, user: AuthUser, company?: Company) => {
      void queryClient.cancelQueries();
      queryClient.clear();
      setAuthToken(token);
      setAuthUser(user);
      setAuthRequired(false);
      setAuthDialogOpen(false);
      if (company) {
        queryClient.setQueryData(queryKeys.company(user.company_id), company);
      }
    },
    [queryClient],
  );

  const logout = useCallback(() => {
    void queryClient.cancelQueries();
    queryClient.clear();
    clearAuthToken();
    setAuthUser(null);
  }, [queryClient]);

  const dismissAuthRequired = useCallback(() => {
    void queryClient.cancelQueries();
    queryClient.clear();
    setAuthRequired(false);
  }, [queryClient]);

  const session: DevSession = useMemo(
    () =>
      authUser
        ? {
            companyId: authUser.company_id,
            role: authUser.role,
            employeeId: authUser.role === 'owner' ? null : authUser.employee_id,
          }
        : devSession,
    [authUser, devSession],
  );

  const value = useMemo(
    () => ({
      session,
      updateSession,
      authUser,
      isAuthenticated: Boolean(authUser),
      authLoading,
      authRequired,
      authDialogOpen,
      setAuthDialogOpen,
      loginWithToken,
      logout,
      dismissAuthRequired,
    }),
    [
      session,
      updateSession,
      authUser,
      authLoading,
      authRequired,
      authDialogOpen,
      loginWithToken,
      logout,
      dismissAuthRequired,
    ],
  );

  return <DevSessionContext.Provider value={value}>{children}</DevSessionContext.Provider>;
}

export function useDevSession() {
  const context = useContext(DevSessionContext);
  if (!context) throw new Error('useDevSession must be used within DevSessionProvider');
  return context;
}
