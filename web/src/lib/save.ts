// Hands a file the page fetched to the browser's own saving (an export's file,
// screens/Transfer.tsx). The file route needs the page key in a header
// (lib/api.ts), so a plain link cannot fetch it: the page fetches it whole
// (Client.download), then points a hidden link of its own at the fetched
// bytes, which never left the page, and clicks it. The browser saves the file
// as it saves any download; no window of the page's own asks where.
//
// This is the one address the page sets from code (safety.test.ts checks
// that): an object URL the browser made for these bytes, never one from data.
// It is given back a minute later, when the browser has taken the file.

import { jobPath, safeFileName, type Job } from './transfer.ts';

/** How long the bytes stay reachable for the browser's saving. */
export const KEEP_MS = 60_000;

export interface SaveTimers {
  setTimeout: (fn: () => void, ms: number) => unknown;
}

export interface SaveUrls {
  createObjectURL: (blob: Blob) => string;
  revokeObjectURL: (url: string) => void;
}

/** The names a finished export is saved under when neither the answer nor the job offers one the rule takes: a plain file, a compressed one. */
export const FALLBACK_NAME = 'export.sql';
export const FALLBACK_GZIP_NAME = 'export.sql.gz';

/** The page's own name for an export's file, true to its bytes: compressed when the job says its file is (or, without a file, that it was asked so). */
export function fallbackName(job: Pick<Job, 'file' | 'compress'>): string {
  return (job.file?.compressed ?? job.compress) ? FALLBACK_GZIP_NAME : FALLBACK_NAME;
}

/**
 * Fetches a finished export's file (get: the client's download of the file
 * route, stoppable by signal) and saves it through link. The name is the one
 * the answer offers; without one, the job's own file name through the same
 * rule; without either, the page's own (fallbackName).
 */
export async function saveExport(
  get: (path: string, signal: AbortSignal) => Promise<{ blob: Blob; name: string }>,
  link: HTMLAnchorElement,
  job: Pick<Job, 'id' | 'file' | 'compress'>,
  signal: AbortSignal,
  urls: SaveUrls = URL,
  timers: SaveTimers = globalThis,
): Promise<string> {
  const got = await get(jobPath(job.id, '/file'), signal);
  const name = safeFileName(got.name) || safeFileName(job.file?.name ?? '') || fallbackName(job);
  saveBlob(link, got.blob, name, urls, timers);
  return name;
}

/** Saves blob under name through link, a hidden anchor of the page's own. */
export function saveBlob(link: HTMLAnchorElement, blob: Blob, name: string, urls: SaveUrls = URL, timers: SaveTimers = globalThis): void {
  const url = urls.createObjectURL(blob);
  link.download = name;
  link.href = url;
  link.click();
  timers.setTimeout(() => {
    link.removeAttribute('href');
    urls.revokeObjectURL(url);
  }, KEEP_MS);
}
