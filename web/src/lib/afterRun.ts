// What reads again after a change of a table's structure ran, from what the
// program's answer names (POST .../tables/run: the container that lists the
// table, and the table as it is named now, null after a drop): the tree's
// lists of that connection and the table's own parts in it, and every open
// document of the table (its object documents and its designers). A renamed
// table's documents follow the new name; a dropped table's documents close,
// and the screen says so in a line.

import { closeDocs, type Doc, type Docs } from './docs.ts';
import type { TableResult } from './tableWire.ts';
import type { Ref } from './wire.ts';

const samePath = (a: string[], b: string[]) => a.length === b.length && a.every((x, i) => x === b[i]);

/** Whether two references name the same table (a reference opened by its name alone, kind '', names it too). */
export function sameTable(a: Ref, b: Ref): boolean {
  return a.name === b.name && samePath(a.path, b.path) && (a.kind === b.kind || a.kind === '' || b.kind === '');
}

/** The open documents of a table of a connection: its object documents and its designers (not a new table's). */
export function docsOfTable(docs: Docs, connId: string, ref: Ref): Doc[] {
  return docs.list.filter((d) => (d.kind === 'object' || (d.kind === 'design' && !d.fresh)) && d.connId === connId && sameTable(d.ref, ref));
}

export interface AfterRun {
  docs: Docs;
  /** The documents that read again (the one that ran reads again by itself). */
  reread: string[];
  /** The documents closed because their table was dropped. */
  closed: string[];
  /** The table's references the tree reads again: as it was, and as it is now. */
  tree: Ref[];
  /** Said in a line when the table was dropped: its name. */
  dropped: string | null;
}

/**
 * The documents after a run of a change of the table was, made from the
 * document from (null: from the tree). A new table's designer becomes the
 * designer of the table it made.
 */
export function afterRun(docs: Docs, connId: string, was: Ref, result: TableResult, from: string | null): AfterRun {
  const own = docsOfTable(docs, connId, was).filter((d) => d.id !== from);
  if (result.table === null) {
    const ids = docsOfTable(docs, connId, was).map((d) => d.id);
    return { docs: closeDocs(docs, ids), reread: [], closed: ids, tree: [was], dropped: was.name };
  }
  const now: Ref = { path: [...result.table.path], kind: result.table.kind || 'table', name: result.table.name };
  const moved = new Set([...own.map((d) => d.id), ...(from ? [from] : [])]);
  const list = docs.list.map((d): Doc => {
    if (!moved.has(d.id) || (d.kind !== 'object' && d.kind !== 'design')) return d;
    if (d.kind === 'design') return { ...d, ref: { ...now, path: [...now.path] }, fresh: false };
    // An object document keeps the kind it was opened with, unless it had none.
    return { ...d, ref: { path: [...now.path], kind: d.ref.kind || now.kind, name: now.name } };
  });
  return { docs: { ...docs, list }, reread: own.map((d) => d.id), closed: [], tree: sameTable(was, now) ? [was] : [was, now], dropped: null };
}
