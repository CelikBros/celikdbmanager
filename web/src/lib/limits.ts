// The limits the program applies, as the screens say them. The program does
// not send them (yet): these are its own values, read in its source, and the
// screens only tell the person which limits are in force. Change them with the
// program's.

/** A listing, a read, a count and a description: internal/core/httpapi/routes.go, engineTimeout. */
export const READ_SECONDS = 30;

/** Rows a page of a table asks for, and the most it may ask: routes.go, pageSize and maxPageSize. */
export const PAGE_SIZE = 100;
export const MAX_PAGE_SIZE = 500;
export const PAGE_SIZES = [50, 100, 200, 500] as const;

/** A console statement's time limit and the rows a result keeps: routes.go, consoleLimits. */
export const CONSOLE_SECONDS = 60;
export const CONSOLE_ROWS = 1000;
