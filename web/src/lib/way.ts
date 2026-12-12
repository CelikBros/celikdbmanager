// The way the page runs, learnt from its first answer and from nothing else
// (no storage, no build flag), and kept for the page's whole life:
//
//   - with a start code (lib/windowKey.ts), the first request is POST
//     /.celikpanel/start. An answer marked as the door's (lib/door.ts) makes
//     this the panel way. An answer without the mark means no door is there:
//     the code is dropped and the page goes on as the stand-alone way;
//   - without one, the first request is GET /api/v1/state. A marked answer
//     means the page stands behind a door with no window (a reload, an address
//     typed in): the page goes to the door's page. An answer without the mark
//     is the stand-alone way, unchanged;
//   - no answer at all decides nothing: the page says so and asks again, the
//     code kept.
//
// A page that began one way never turns into the other (app/App.tsx).
//
// In the panel way the program's state answer (GET /api/v1/state, after the
// start) carries "panel": the sign-in's language, the databases the panel
// opened the window for and, from a later program, the number of connections
// the window may hold to the database (readPanel).

import { isLang, type Lang } from './look.ts';

export type Way = 'standalone' | 'panel';

/** What the first answer was. */
export type FirstAnswer = 'none' | 'marked' | 'unmarked';

export type Decision =
  | { way: Way; dropKey: boolean }
  /** Behind a door without a window: the door's page. */
  | { way: 'no_window' }
  /** No answer: nothing is decided yet. */
  | { way: 'undecided' };

/** hadCode: the page began with a start code; dropKey: the code (and any key) is dropped. */
export function decideWay(hadCode: boolean, first: FirstAnswer): Decision {
  if (first === 'none') return { way: 'undecided' };
  if (hadCode) return first === 'marked' ? { way: 'panel', dropKey: false } : { way: 'standalone', dropKey: true };
  return first === 'marked' ? { way: 'no_window' } : { way: 'standalone', dropKey: false };
}

/** The first request's address. */
export function firstAddress(hadCode: boolean): string {
  return hadCode ? '/.celikpanel/start' : '/api/v1/state';
}

/** What the program's state answer says of the panel way's sign-in. */
export interface PanelLive {
  /** The sign-in's language when the screens have it; null otherwise. */
  language: Lang | null;
  /** The databases the panel opened this window for. */
  databases: string[];
  /** How many connections to the database the window may hold; null when the answer does not say. */
  connections: number | null;
}

const strings = (v: unknown): string[] => (Array.isArray(v) ? v.filter((s): s is string => typeof s === 'string' && s !== '') : []);

/** The panel part of a state answer; null when the answer has none (no live sign-in, or not the panel way's). */
export function readPanel(state: unknown): PanelLive | null {
  if (!state || typeof state !== 'object' || Array.isArray(state)) return null;
  const s = state as { signed_in?: unknown; panel?: unknown };
  if (s.signed_in !== true || !s.panel || typeof s.panel !== 'object' || Array.isArray(s.panel)) return null;
  const p = s.panel as Record<string, unknown>;
  const n = p.connections;
  return {
    language: isLang(p.language) ? p.language : null,
    databases: strings(p.databases),
    connections: typeof n === 'number' && Number.isSafeInteger(n) && n > 0 ? n : null,
  };
}
