// The explorer's tree, built from what the program answered: the saved
// connections at the top; below an open one, what the driver lists level by
// level (databases; schemas where the engine has them); below a level, its
// objects grouped by kind with a count; below a table or a view, its columns.
// A group or a part exists only where the connected engine listed one: there
// is no empty or greyed-out place for what an engine does not have. The parts
// below an object are a list (today only its columns), so that the parts a
// later program names per object can join it.

import type { ConnPhase } from './openConn.ts';
import type { TreeNode } from './treeModel.ts';
import type { Column, Connection, DbObject, Described, Level, Ref } from './wire.ts';

/** A listing as loaded: its pages so far (lib/paging.ts), and the next page while it is asked for or after it failed. */
export type ListState =
  | { status: 'loading' }
  | { status: 'loaded'; objects: DbObject[]; more: boolean; pages?: number; loadingMore?: boolean; moreError?: unknown }
  | { status: 'failed'; error: unknown };
export type DescState = { status: 'loading' } | { status: 'loaded'; described: Described } | { status: 'failed'; error: unknown };

/** The kinds the core itself knows as relations: a table or a view opens as a document. */
export const RELATION_KINDS: ReadonlySet<string> = new Set(['table', 'view']);

export type StatusWhat = 'opening' | 'closing' | 'problem' | 'loading' | 'failed' | 'empty' | 'more';

export type Item =
  | { t: 'conn'; connId: string }
  | { t: 'status'; connId: string; what: StatusWhat; path?: string[]; ref?: Ref; error?: unknown }
  /** path: the container's own path, its name last. */
  | { t: 'container'; connId: string; path: string[]; obj: DbObject; level: Level | null }
  | { t: 'group'; connId: string; path: string[]; kind: string; count: number; more: boolean }
  | { t: 'object'; connId: string; ref: Ref; obj: DbObject; opens: boolean }
  | { t: 'part'; connId: string; ref: Ref; part: 'columns'; count: number }
  | { t: 'column'; connId: string; ref: Ref; column: Column; key: boolean };

export type Node = TreeNode<Item>;

const SEP = '\u0001';
export const connKey = (connId: string) => `c${SEP}${connId}`;
export const listKey = (connId: string, path: string[]) => `${connKey(connId)}${SEP}p${SEP}${JSON.stringify(path)}`;
export const groupKey = (connId: string, path: string[], kind: string) => `${listKey(connId, path)}${SEP}g${SEP}${kind}`;
export const refKey = (connId: string, ref: Ref) => `${connKey(connId)}${SEP}o${SEP}${JSON.stringify([ref.path, ref.kind, ref.name])}`;
export const partKey = (connId: string, ref: Ref, part: string) => `${refKey(connId, ref)}${SEP}${part}`;

export interface ConnInput {
  connection: Connection;
  phase: ConnPhase;
}

export interface TreeInput {
  conns: ConnInput[];
  lists: Record<string, ListState>;
  descs: Record<string, DescState>;
  /** The title of a group of objects of a kind (a plural: "Tables"). */
  groupTitle: (kind: string) => string;
  partTitle: (part: 'columns') => string;
}

/** The order of groups: the driver's levels first, then tables, views, then the driver's own kinds by name. */
export function kindRank(kind: string, levels: Level[]): [number, string] {
  const level = levels.findIndex((l) => l.kind === kind);
  if (level >= 0) return [level, ''];
  if (kind === 'table') return [100, ''];
  if (kind === 'view') return [101, ''];
  return [200, kind];
}

function byRank(levels: Level[]) {
  return (a: string, b: string) => {
    const [ra, na] = kindRank(a, levels);
    const [rb, nb] = kindRank(b, levels);
    return ra !== rb ? ra - rb : na < nb ? -1 : na > nb ? 1 : 0;
  };
}

const status = (parent: string, connId: string, what: StatusWhat, extra: Partial<Extract<Item, { t: 'status' }>> = {}): Node => ({
  key: `${parent}${SEP}s${SEP}${what}`,
  label: '',
  children: null,
  status: true,
  data: { t: 'status', connId, what, ...extra },
});

export function buildTree(input: TreeInput): Node[] {
  return input.conns.map(({ connection, phase }) => {
    const id = connection.id;
    const key = connKey(id);
    let children: Node[];
    switch (phase.kind) {
      case 'idle':
        children = [];
        break;
      case 'opening':
        children = [status(key, id, 'opening')];
        break;
      case 'closing':
        children = [status(key, id, 'closing')];
        break;
      case 'open':
        children = listChildren(input, id, [], phase.opened.levels);
        break;
      default:
        children = [status(key, id, 'problem')];
    }
    return { key, label: connection.name, children, data: { t: 'conn', connId: id } };
  });
}

/** What a listed container holds: at the top the databases themselves, below them groups by kind. */
function listChildren(input: TreeInput, connId: string, path: string[], levels: Level[]): Node[] {
  const at = listKey(connId, path);
  const state = input.lists[at];
  if (!state || state.status === 'loading') return [status(at, connId, 'loading', { path })];
  if (state.status === 'failed') return [status(at, connId, 'failed', { path, error: state.error })];
  if (state.objects.length === 0) return [status(at, connId, 'empty', { path })];
  const more = state.more ? [status(at, connId, 'more', { path })] : [];
  if (path.length === 0) return [...state.objects.map((o) => objectNode(input, connId, path, o, levels)), ...more];
  const kinds = [...new Set(state.objects.map((o) => o.kind))].sort(byRank(levels));
  const groups = kinds.map((kind): Node => {
    const objects = state.objects.filter((o) => o.kind === kind);
    return {
      key: groupKey(connId, path, kind),
      label: input.groupTitle(kind),
      children: objects.map((o) => objectNode(input, connId, path, o, levels)),
      data: { t: 'group', connId, path, kind, count: objects.length, more: state.more },
    };
  });
  return [...groups, ...more];
}

function objectNode(input: TreeInput, connId: string, path: string[], o: DbObject, levels: Level[]): Node {
  if (o.container) {
    const own = [...path, o.name];
    const level = levels[path.length] ?? null;
    const listed = input.lists[listKey(connId, own)];
    return {
      key: listKey(connId, own),
      label: o.name,
      children: listed ? listChildren(input, connId, own, levels) : [],
      data: { t: 'container', connId, path: own, obj: o, level },
    };
  }
  const ref: Ref = { path, kind: o.kind, name: o.name };
  const opens = RELATION_KINDS.has(o.kind);
  const key = refKey(connId, ref);
  if (!opens) return { key, label: o.name, children: null, data: { t: 'object', connId, ref, obj: o, opens } };
  return { key, label: o.name, children: partsOf(input, connId, ref), data: { t: 'object', connId, ref, obj: o, opens } };
}

/** The parts below a table or a view: its columns, once described. */
function partsOf(input: TreeInput, connId: string, ref: Ref): Node[] {
  const key = refKey(connId, ref);
  const d = input.descs[key];
  if (!d) return [];
  if (d.status === 'loading') return [status(key, connId, 'loading', { ref })];
  if (d.status === 'failed') return [status(key, connId, 'failed', { ref, error: d.error })];
  const keys = new Set(d.described.key);
  const columns = d.described.columns;
  const pk = partKey(connId, ref, 'columns');
  return [
    {
      key: pk,
      label: input.partTitle('columns'),
      children: columns.map((c) => ({ key: `${pk}${SEP}${c.name}`, label: c.name, children: null, data: { t: 'column', connId, ref, column: c, key: keys.has(c.name) } })),
      data: { t: 'part', connId, ref, part: 'columns', count: columns.length },
    },
  ];
}

/** A driver's own kind ("engine:materialized_view") said in words when the program gives no title for it. */
export function kindWords(kind: string): string {
  const own = kind.includes(':') ? kind.slice(kind.indexOf(':') + 1) : kind;
  return own.replace(/_/g, ' ');
}
