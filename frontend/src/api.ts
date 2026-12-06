// Every request to our API goes through apiFetch, which adds the signed-in session.
// The session token lives here in memory; auth.tsx loads it from the phone's secure
// storage at launch and clears it on sign-out.

export const apiURL = process.env.EXPO_PUBLIC_API_URL ?? "http://localhost:8080";

let token: string | null = null;
let onSessionEnded: (() => void) | null = null;

// Sets (or clears) the token, and what to do if the server later says it is no longer valid.
export function setSession(nextToken: string | null, ended: (() => void) | null = null) {
  token = nextToken;
  onSessionEnded = ended;
}

// The header that proves who is asking. Used by apiFetch and by the realtime connection.
export function authHeaders(): Record<string, string> {
  return token ? { Authorization: `Bearer ${token}` } : {};
}

export async function apiFetch(url: string, init: RequestInit = {}): Promise<Response> {
  const headers = new Headers(init.headers);
  for (const [name, value] of Object.entries(authHeaders())) headers.set(name, value);
  const sentWith = token;
  const response = await fetch(url, { ...init, headers });
  // The session expired or was signed out elsewhere: return to the sign-in screen.
  if (response.status === 401 && sentWith && sentWith === token) onSessionEnded?.();
  return response;
}
