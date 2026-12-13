import { useQueryClient } from '@tanstack/react-query';
import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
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
  authCheckError: string | null;
  retryAuthCheck: () => void;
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
  const [authCheckError, setAuthCheckError] = useState<string | null>(null);
  const [authRequired, setAuthRequired] = useState(false);
  const [authDialogOpen, setAuthDialogOpen] = useState(false);
  const authCheck = useRef<AbortController | null>(null);

  const endSession = useCallback((requireLogin: boolean) => {
    authCheck.current?.abort();
    clearAuthToken();
    setAuthUser(null);
    setAuthLoading(false);
    setAuthCheckError(null);
    setAuthRequired(requireLogin);
    void queryClient.cancelQueries();
    queryClient.clear();
  }, [queryClient]);

  useEffect(() => {
    setUnauthorizedHandler(() => endSession(true));
    return () => setUnauthorizedHandler(null);
  }, [endSession]);

  const verifyAuth = useCallback(() => {
    authCheck.current?.abort();
    const controller = new AbortController();
    authCheck.current = controller;
    void getMe(controller.signal)
      .then((me) => {
        if (controller.signal.aborted) return;
        setAuthUser(me.user);
        setAuthRequired(false);
        queryClient.setQueryData(queryKeys.company(me.user.company_id), me.company);
      })
      .catch((error: unknown) => {
        if (controller.signal.aborted) return;
        setAuthCheckError(error instanceof Error ? error.message : 'Сервер не подтвердил сессию.');
      })
      .finally(() => {
        if (!controller.signal.aborted) setAuthLoading(false);
      });
  }, [queryClient]);

  useEffect(() => {
    if (getAuthToken()) verifyAuth();
    return () => authCheck.current?.abort();
  }, [verifyAuth]);

  const retryAuthCheck = useCallback(() => {
    if (!getAuthToken()) {
      endSession(true);
      return;
    }
    setAuthLoading(true);
    setAuthCheckError(null);
    verifyAuth();
  }, [endSession, verifyAuth]);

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
      authCheck.current?.abort();
      void queryClient.cancelQueries();
      queryClient.clear();
      setAuthToken(token);
      setAuthUser(user);
      setAuthLoading(false);
      setAuthCheckError(null);
      setAuthRequired(false);
      setAuthDialogOpen(false);
      if (company) {
        queryClient.setQueryData(queryKeys.company(user.company_id), company);
      }
    },
    [queryClient],
  );

  const logout = useCallback(() => {
    endSession(authCheckError !== null);
  }, [authCheckError, endSession]);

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
      authCheckError,
      retryAuthCheck,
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
      authCheckError,
      retryAuthCheck,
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
