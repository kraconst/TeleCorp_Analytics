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
  authChangedElsewhere,
  clearAuthToken,
  getAuthToken,
  setAuthToken,
  setUnauthorizedHandler,
} from '@/api/client';
import { queryKeys } from '@/api/queryKeys';
import { AUTH_TOKEN_STORAGE_KEY, DEFAULT_COMPANY_ID } from '@/config/env';
import { clearAssistantHistory } from '@/features/assistant/history';
import type { ActiveUserRole, AuthUser, Company } from '@/types/api';

export interface DevSession {
  companyId: number;
  role: ActiveUserRole;
  employeeId: number | null;
}

interface DevSessionContextValue {
  session: DevSession;
  authUser: AuthUser | null;
  isAuthenticated: boolean;
  authLoading: boolean;
  authCheckError: string | null;
  retryAuthCheck: () => void;
  authRequired: boolean;
  authDialogOpen: boolean;
  setAuthDialogOpen: (open: boolean) => void;
  loginWithToken: (token: string, user: AuthUser, company?: Company) => boolean;
  sessionStorageError: boolean;
  logout: () => void;
}

const defaultSession: DevSession = { companyId: DEFAULT_COMPANY_ID, role: 'owner', employeeId: null };
const DevSessionContext = createContext<DevSessionContextValue | null>(null);

export function DevSessionProvider({ children }: { children: ReactNode }) {
  const queryClient = useQueryClient();
  const [authUser, setAuthUser] = useState<AuthUser | null>(null);
  const [authLoading, setAuthLoading] = useState<boolean>(() => Boolean(getAuthToken()));
  const [authCheckError, setAuthCheckError] = useState<string | null>(null);
  const [sessionStorageError, setSessionStorageError] = useState(false);
  const [authRequired, setAuthRequired] = useState(false);
  const [authDialogOpen, setAuthDialogOpen] = useState(false);
  const authCheck = useRef<AbortController | null>(null);

  const endSession = useCallback((requireLogin: boolean) => {
    authCheck.current?.abort();
    clearAuthToken();
    clearAssistantHistory();
    setAuthUser(null);
    setAuthLoading(false);
    setAuthCheckError(null);
    setAuthRequired(requireLogin);
    void queryClient.cancelQueries();
    queryClient.clear();
  }, [queryClient]);

  useEffect(() => {
    setUnauthorizedHandler(() => endSession(true));
    const handleStorage = (event: StorageEvent) => {
      if ((event.key === AUTH_TOKEN_STORAGE_KEY || event.key === null) && authChangedElsewhere()) {
        endSession(true);
      }
    };
    window.addEventListener('storage', handleStorage);
    return () => {
      window.removeEventListener('storage', handleStorage);
      setUnauthorizedHandler(null);
    };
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

  const loginWithToken = useCallback(
    (token: string, user: AuthUser, company?: Company) => {
      if (!setAuthToken(token)) {
        endSession(true);
        setSessionStorageError(true);
        return false;
      }
      setSessionStorageError(false);
      authCheck.current?.abort();
      void queryClient.cancelQueries();
      queryClient.clear();
      clearAssistantHistory();
      setAuthUser(user);
      setAuthLoading(false);
      setAuthCheckError(null);
      setAuthRequired(false);
      setAuthDialogOpen(false);
      if (company) {
        queryClient.setQueryData(queryKeys.company(user.company_id), company);
      }
      return true;
    },
    [endSession, queryClient],
  );

  const logout = useCallback(() => {
    endSession(authCheckError !== null);
  }, [authCheckError, endSession]);

  const session: DevSession = useMemo(
    () =>
      authUser
        ? {
            companyId: authUser.company_id,
            role: authUser.role,
            employeeId: authUser.role === 'owner' ? null : authUser.employee_id,
          }
        : defaultSession,
    [authUser],
  );

  const value = useMemo(
    () => ({
      session,
      authUser,
      isAuthenticated: Boolean(authUser),
      authLoading,
      authCheckError,
      retryAuthCheck,
      authRequired,
      authDialogOpen,
      setAuthDialogOpen,
      loginWithToken,
      sessionStorageError,
      logout,
    }),
    [
      session,
      authUser,
      authLoading,
      authCheckError,
      retryAuthCheck,
      authRequired,
      authDialogOpen,
      loginWithToken,
      sessionStorageError,
      logout,
    ],
  );

  return <DevSessionContext.Provider value={value}>{children}</DevSessionContext.Provider>;
}

export function useDevSession() {
  const context = useContext(DevSessionContext);
  if (!context) throw new Error('useDevSession must be used within DevSessionProvider');
  return context;
}
