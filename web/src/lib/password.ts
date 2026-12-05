// The program's rules for the administrator password
// (internal/core/standalone/auth.go): at least MIN_PASSWORD characters, at
// most MAX_PASSWORD_BYTES bytes of UTF-8.

import { ApiError } from './api.ts';

export const MIN_PASSWORD = 12;
export const MAX_PASSWORD_BYTES = 1024;

/** Whether a password is longer than the program takes. */
export function tooLong(password: string): boolean {
  return new TextEncoder().encode(password).length > MAX_PASSWORD_BYTES;
}

/**
 * The bound in bytes when the program refused the administrator password as
 * too long (422 password_too_long, field "password", with the bound as limit;
 * internal/core/httpapi/wire.go, fail); null for any other answer. The field
 * then says it as the page's own check does, with the program's number, or
 * MAX_PASSWORD_BYTES when the answer does not carry one.
 */
export function refusedTooLong(err: unknown): number | null {
  if (!(err instanceof ApiError) || err.code !== 'password_too_long') return null;
  return err.limit ?? MAX_PASSWORD_BYTES;
}
