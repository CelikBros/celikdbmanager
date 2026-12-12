// The stand-alone way's sign-in (POST /api/v1/sign-in, and the setup's when
// it answers one) answers how many wrong passwords were checked since the
// last right one, and when the last of them was:
// {"wrong_passwords": <number>, "last_wrong_password": "<RFC 3339>" | null}
// (internal/core/httpapi/standalone.go, wrongPasswordsJSON). An older program
// answers 204 with no body. The screens say it once, after the sign-in, when
// the count is above zero.

export interface WrongPasswords {
  count: number;
  /** When the last one was; null when the answer does not say. */
  last: Date | null;
}

const RFC3339 = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})$/;

/** What a sign-in's answer says of wrong passwords; null when there were none, or it says nothing usable. */
export function readWrongPasswords(data: unknown): WrongPasswords | null {
  if (!data || typeof data !== 'object' || Array.isArray(data)) return null;
  const d = data as Record<string, unknown>;
  const count = d.wrong_passwords;
  if (typeof count !== 'number' || !Number.isSafeInteger(count) || count <= 0) return null;
  const at = d.last_wrong_password;
  let last: Date | null = null;
  if (typeof at === 'string' && RFC3339.test(at)) {
    const t = Date.parse(at);
    if (Number.isFinite(t)) last = new Date(t);
  }
  return { count, last };
}

/** The time of the last wrong password in the browser's own time zone (timeZone only for the tests), in the screens' locale. */
export function localTime(at: Date, locale: string, timeZone?: string): string {
  return new Intl.DateTimeFormat(locale, { dateStyle: 'medium', timeStyle: 'short', ...(timeZone ? { timeZone } : {}) }).format(at);
}
