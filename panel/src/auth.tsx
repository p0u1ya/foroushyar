import { createContext, useCallback, useContext, useEffect, useMemo, useState, type ReactNode } from "react";
import { api, getToken, setToken } from "./api";
import type { AuthResponse, Business, User } from "./types";

interface AuthValue {
  user: User | null;
  business: Business | null;
  ready: boolean;
  isOwner: boolean;
  signIn: (res: AuthResponse) => void;
  signOut: () => void;
}

const AuthContext = createContext<AuthValue | null>(null);

export function AuthProvider({ children }: { children: ReactNode }) {
  const [user, setUser] = useState<User | null>(null);
  const [business, setBusiness] = useState<Business | null>(null);
  const [ready, setReady] = useState(false);

  const signOut = useCallback(() => {
    setToken(null);
    setUser(null);
    setBusiness(null);
  }, []);

  const signIn = useCallback((res: AuthResponse) => {
    setToken(res.token);
    setUser(res.user);
    setBusiness(res.business);
  }, []);

  useEffect(() => {
    let cancelled = false;
    async function boot() {
      if (!getToken()) {
        setReady(true);
        return;
      }
      try {
        const me = await api.me();
        if (cancelled) return;
        setUser(me.user);
        setBusiness(me.business);
      } catch {
        if (!cancelled) signOut();
      } finally {
        if (!cancelled) setReady(true);
      }
    }
    void boot();
    return () => {
      cancelled = true;
    };
  }, [signOut]);

  useEffect(() => {
    const onUnauthorized = () => signOut();
    window.addEventListener("fy:unauthorized", onUnauthorized);
    return () => window.removeEventListener("fy:unauthorized", onUnauthorized);
  }, [signOut]);

  const value = useMemo<AuthValue>(
    () => ({ user, business, ready, isOwner: user?.role === "owner", signIn, signOut }),
    [user, business, ready, signIn, signOut],
  );

  return <AuthContext.Provider value={value}>{children}</AuthContext.Provider>;
}

export function useAuth(): AuthValue {
  const ctx = useContext(AuthContext);
  if (!ctx) throw new Error("useAuth must be used inside AuthProvider");
  return ctx;
}
