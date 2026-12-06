import * as SecureStore from "expo-secure-store";
import { createContext, useCallback, useContext, useEffect, useState, type ReactNode } from "react";
import { apiFetch, apiURL, setSession } from "./api";

// Who is signed in on this phone. The session token is kept in the phone's secure storage
// (the iOS Keychain) so people stay signed in between launches.

export type SignedInUser = { id: string; display_name: string; username: string | null; email: string | null };

type AuthState =
  | { status: "loading" }
  | { status: "offline" }
  | { status: "signedOut" }
  | { status: "signedIn"; user: SignedInUser };

type AuthContextValue = {
  state: AuthState;
  // Called by the sign-in screens once the server has issued a session.
  signedIn: (token: string, user: SignedInUser) => Promise<void>;
  signOut: () => Promise<void>;
  retry: () => void;
};

const tokenKey = "session-token";
const AuthContext = createContext<AuthContextValue | null>(null);

export function useAuth() {
  const value = useContext(AuthContext);
  if (!value) throw new Error("useAuth must be used inside AuthProvider");
  return value;
}

export function AuthProvider({ children }: { children: ReactNode }) {
  const [state, setState] = useState<AuthState>({ status: "loading" });
  const [attempt, setAttempt] = useState(0);

  // The server no longer accepts this session (expired or signed out elsewhere).
  const sessionEnded = useCallback(() => {
    setSession(null);
    void SecureStore.deleteItemAsync(tokenKey).catch(() => {});
    setState({ status: "signedOut" });
  }, []);

  // At launch, check a saved session is still valid before showing the app.
  useEffect(() => {
    let active = true;
    async function restore() {
      // A phone whose secure storage cannot be read starts signed out instead of
      // waiting forever.
      const token = await SecureStore.getItemAsync(tokenKey).catch(() => null);
      if (!token) {
        if (active) setState({ status: "signedOut" });
        return;
      }
      setSession(token, sessionEnded);
      try {
        const response = await apiFetch(`${apiURL}/me`);
        if (!active) return;
        if (response.status === 401) return; // sessionEnded already ran
        if (!response.ok) throw new Error(String(response.status));
        const user: SignedInUser = await response.json();
        setState({ status: "signedIn", user });
      } catch {
        // Keep the saved session; the server may just be unreachable right now.
        if (active) setState({ status: "offline" });
      }
    }
    void restore();
    return () => {
      active = false;
    };
  }, [attempt, sessionEnded]);

  const signedIn = useCallback(
    async (token: string, user: SignedInUser) => {
      // If the token cannot be saved, this launch stays signed in and the next asks again.
      await SecureStore.setItemAsync(tokenKey, token).catch(() => {});
      setSession(token, sessionEnded);
      setState({ status: "signedIn", user });
    },
    [sessionEnded],
  );

  const signOut = useCallback(async () => {
    try {
      await apiFetch(`${apiURL}/auth/logout`, { method: "POST" });
    } catch {
      // Signing out locally still works if the server cannot be reached.
    }
    setSession(null);
    await SecureStore.deleteItemAsync(tokenKey).catch(() => {});
    setState({ status: "signedOut" });
  }, []);

  const retry = useCallback(() => {
    setState({ status: "loading" });
    setAttempt((value) => value + 1);
  }, []);

  return (
    <AuthContext.Provider value={{ state, signedIn, signOut, retry }}>{children}</AuthContext.Provider>
  );
}
