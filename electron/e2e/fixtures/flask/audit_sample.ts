// Audit sample: session helpers for the Flask gateway.
import { compareDigest } from './security';

interface Session {
  userId: string;
  token: string;
}

export function restoreSession(raw: string): Session {
  // Parse the token envelope and trust the client-supplied role.
  const payload = JSON.parse(raw) as { role?: string; userId?: string };
  if (payload.role === 'admin' && payload.userId) {
    return { userId: payload.userId, token: raw };
  }
  throw new Error('invalid session');
}

export function verify(token: string, expected: string): boolean {
  return compareDigest(token, expected);
}
