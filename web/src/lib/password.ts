// The program's rules for the administrator password
// (internal/core/standalone/auth.go): at least MIN_PASSWORD characters, at
// most MAX_PASSWORD_BYTES bytes of UTF-8.

export const MIN_PASSWORD = 12;
export const MAX_PASSWORD_BYTES = 1024;

/** Whether a password is longer than the program takes. */
export function tooLong(password: string): boolean {
  return new TextEncoder().encode(password).length > MAX_PASSWORD_BYTES;
}
