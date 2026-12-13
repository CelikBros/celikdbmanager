// The open documents of the workspace without the screen: which are open, in
// which order, which one is shown, and what opening or closing one does. A
// document is a table or view of a connection, an SQL console, the running
// statements of a connection, the list of saved connections, a table's
// designer, an export or an import of a database, or the sign-in's jobs of
// export and import.
//
// An export's or an import's document is made for one database and one job.
// Until its job is made it belongs to its connection, as every other document
// (it closes with it); once it holds a job it stands on the job alone (the job
// lives in the sign-in, not in the connection opened on this page), and a job
// is shown in one document at most.

import type { TransferKind } from './transfer.ts';
import type { Ref } from './wire.ts';

export type DocKind = 'object' | 'sql' | 'activity' | 'connections' | 'design' | 'transfer' | 'jobs';

export type Doc =
  | { id: string; kind: 'object'; connId: string; ref: Ref }
  /** n: the console's number among the consoles of its connection, from 1. place: where its session opens. */
  | { id: string; kind: 'sql'; connId: string; place: string[]; n: number }
  | { id: string; kind: 'activity'; connId: string }
  | { id: string; kind: 'connections' }
  /** A table's designer (screens/Designer.tsx); fresh: a new table, ref its container and the name ''. */
  | { id: string; kind: 'design'; connId: string; ref: Ref; fresh: boolean }
  /** An export or an import of a database (screens/Transfer.tsx); job: its job's identifier once made, null before. */
  | { id: string; kind: 'transfer'; what: TransferKind; connId: string; path: string[]; job: string | null }
  /** The sign-in's jobs of export and import (screens/Jobs.tsx). */
  | { id: string; kind: 'jobs' };

export interface Docs {
  list: Doc[];
  /** The document shown; null when none is open. */
  active: string | null;
  /** Counts documents made, for their ids. */
  made: number;
}

export const NO_DOCS: Docs = { list: [], active: null, made: 0 };

export type DocWish =
  | { kind: 'object'; connId: string; ref: Ref }
  | { kind: 'sql'; connId: string; place: string[] }
  | { kind: 'activity'; connId: string }
  | { kind: 'connections' }
  | { kind: 'design'; connId: string; ref: Ref; fresh: boolean }
  /** job null: a new export or import of the database; a job's identifier: that job's document. */
  | { kind: 'transfer'; what: TransferKind; connId: string; path: string[]; job: string | null }
  | { kind: 'jobs' };

const samePath = (a: string[], b: string[]) => a.length === b.length && a.every((x, i) => x === b[i]);

/**
 * The open document that already shows what is wished for: one per object,
 * one Activity per connection, one list of connections, one list of jobs, one
 * document per job. Consoles and new exports and imports are never shared.
 */
export function findDoc(docs: Docs, wish: DocWish): Doc | null {
  for (const d of docs.list) {
    if (wish.kind === 'object' && d.kind === 'object' && d.connId === wish.connId && d.ref.kind === wish.ref.kind && d.ref.name === wish.ref.name && samePath(d.ref.path, wish.ref.path)) return d;
    if (wish.kind === 'activity' && d.kind === 'activity' && d.connId === wish.connId) return d;
    if (wish.kind === 'connections' && d.kind === 'connections') return d;
    if (wish.kind === 'jobs' && d.kind === 'jobs') return d;
    if (wish.kind === 'transfer' && wish.job !== null && d.kind === 'transfer' && d.job === wish.job) return d;
    // One designer per table; a new table's designer is never shared.
    if (wish.kind === 'design' && !wish.fresh && d.kind === 'design' && !d.fresh && d.connId === wish.connId && d.ref.name === wish.ref.name && samePath(d.ref.path, wish.ref.path)) return d;
  }
  return null;
}

/** Opens what is wished for, or shows the document that already shows it. */
export function openDoc(docs: Docs, wish: DocWish): Docs {
  const found = findDoc(docs, wish);
  if (found) return { ...docs, active: found.id };
  const made = docs.made + 1;
  const id = `d${made}`;
  let doc: Doc;
  if (wish.kind === 'sql') {
    const used = docs.list.filter((d): d is Extract<Doc, { kind: 'sql' }> => d.kind === 'sql' && d.connId === wish.connId).map((d) => d.n);
    let n = 1;
    while (used.includes(n)) n++;
    doc = { id, kind: 'sql', connId: wish.connId, place: [...wish.place], n };
  } else if (wish.kind === 'object') {
    doc = { id, kind: 'object', connId: wish.connId, ref: { path: [...wish.ref.path], kind: wish.ref.kind, name: wish.ref.name } };
  } else if (wish.kind === 'design') {
    doc = { id, kind: 'design', connId: wish.connId, ref: { path: [...wish.ref.path], kind: wish.ref.kind, name: wish.ref.name }, fresh: wish.fresh };
  } else if (wish.kind === 'activity') {
    doc = { id, kind: 'activity', connId: wish.connId };
  } else if (wish.kind === 'transfer') {
    doc = { id, kind: 'transfer', what: wish.what, connId: wish.connId, path: [...wish.path], job: wish.job };
  } else if (wish.kind === 'jobs') {
    doc = { id, kind: 'jobs' };
  } else {
    doc = { id, kind: 'connections' };
  }
  // A new document opens right after the one shown.
  const at = docs.list.findIndex((d) => d.id === docs.active);
  const list = [...docs.list];
  list.splice(at < 0 ? list.length : at + 1, 0, doc);
  return { list, active: id, made };
}

/** Closes documents; when the one shown goes, its right neighbour shows, else its left one. */
export function closeDocs(docs: Docs, ids: string[]): Docs {
  if (ids.length === 0) return docs;
  const gone = new Set(ids);
  const list = docs.list.filter((d) => !gone.has(d.id));
  let active = docs.active;
  if (active !== null && gone.has(active)) {
    const at = docs.list.findIndex((d) => d.id === active);
    const after = docs.list.slice(at + 1).find((d) => !gone.has(d.id));
    const before = docs.list.slice(0, at).reverse().find((d) => !gone.has(d.id));
    active = (after ?? before)?.id ?? null;
  }
  return { ...docs, list, active };
}

/** The documents that belong to a connection: not the lists, and not a document that stands on its job. */
export function docsOf(docs: Docs, connId: string): Doc[] {
  return docs.list.filter((d) => d.kind !== 'connections' && d.kind !== 'jobs' && d.connId === connId && !(d.kind === 'transfer' && d.job !== null));
}

/**
 * An export's or an import's document now holds its job. When another
 * document shows that job already, it is shown and this one stays as it was.
 */
export function holdJob(docs: Docs, docId: string, job: string): Docs {
  const other = docs.list.find((d) => d.kind === 'transfer' && d.job === job && d.id !== docId);
  if (other) return { ...docs, active: other.id };
  return { ...docs, list: docs.list.map((d) => (d.id === docId && d.kind === 'transfer' ? { ...d, job } : d)) };
}

export function showDoc(docs: Docs, id: string): Docs {
  return docs.list.some((d) => d.id === id) ? { ...docs, active: id } : docs;
}

/** The document a key moves to in the strip of documents: arrows go round, Home and End to the ends. */
export function docKey(docs: Docs, from: string, key: string): string | null {
  const at = docs.list.findIndex((d) => d.id === from);
  const n = docs.list.length;
  if (at < 0 || n === 0) return null;
  if (key === 'ArrowRight') return docs.list[(at + 1) % n]!.id;
  if (key === 'ArrowLeft') return docs.list[(at - 1 + n) % n]!.id;
  if (key === 'Home') return docs.list[0]!.id;
  if (key === 'End') return docs.list[n - 1]!.id;
  return null;
}
