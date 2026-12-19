// The explorer's tree, built from what the program answered: the saved
// connections at the top; below an open one, what the driver lists level by
// level (databases; schemas where the engine has them); below a level, its
// objects grouped by kind, the groups and their counts as the driver answers
// them (POST .../kinds: every kind the engine has at that place, in its order,
// 0 included; lib/structure.ts, groupsOf); below a table or a view, its parts:
// its columns, then the sections its outline names with their counts (POST
// .../outline). A group or a part exists only where the connected engine
// answered one: there is no greyed-out place for what an engine does not have.
// A group the engine has with no object in it is shown, dimmed, with 0. That
// holds for a container below the top with no object at all too (an empty
// database or schema): once the kinds answer names a kind there, it shows its
// groups as any container does, so that what can be made in it (a new table)
// is offered on its group. While that answer is asked for it says it loads;
// without one (not asked, failed, or naming no kind) it says it holds nothing.
//
// A container's listing holds the kinds that share its namespace; a kind
// listed apart (functions and procedures, whose names are kept apart from the
// tables') is not in it. A group the kinds answer counts and the listing holds
// nothing of is listed on its own (POST .../list with that kind), page by page.

import type { ConnPhase } from './openConn.ts';
import { groupsOf } from './structure.ts';
import type { TreeNode } from './treeModel.ts';
import type { Column, Connection, DbObject, Described, KindsAnswer, Level, OutlineAnswer, Ref } from './wire.ts';

/** A listing as loaded: its pages so far (lib/paging.ts), and the next page while it is asked for or after it failed. */
export type ListState =
  | { status: 'loading' }
  | { status: 'loaded'; objects: DbObject[]; more: boolean; pages?: number; loadingMore?: boolean; moreError?: unknown }
  | { status: 'failed'; error: unknown };
export type DescState = { status: 'loading' } | { status: 'loaded'; described: Described } | { status: 'failed'; error: unknown };
/** A kinds or an outline answer as loaded; a failed one leaves the tree as the listing or the description shows it. */
export type Answered<T> = { status: 'loading' } | { status: 'loaded'; answer: T } | { status: 'failed'; error: unknown };

/**
 * A request the page gave up before sending it (AbortError: its connection
 * is known not open here any more, or the page left; lib/guard.ts). It is no
 * failure, and the tree says none.
 */
export function givenUp(error: unknown): boolean {
  return error instanceof DOMException && error.name === 'AbortError';
}

/**
 * What the tree keeps of an entry (a listing, a description, kinds or an
 * outline) whose request was given up (givenUp): no failure and no failed
 * next page is stored. An entry still loading goes, so that nothing waits
 * for an answer that will never come: an entry that is not there is read as
 * new by the next expand of its node (screens/Explorer.tsx, setOpen) or by the
 * tree's own reads. A loaded one stays as it was, no longer loading its next
 * page; a failed one stays as it was.
 */
export function afterGivenUp<T extends { status: string; loadingMore?: boolean }>(all: Record<string, T>, key: string): Record<string, T> {
  const was = all[key];
  if (!was) return all;
  if (was.status === 'loading') {
    const rest = { ...all };
    delete rest[key];
    return rest;
  }
  if (was.loadingMore) return { ...all, [key]: { ...was, loadingMore: false } };
  return all;
}

/** The kinds the core itself knows as relations: a table or a view opens as a document. */
export const RELATION_KINDS: ReadonlySet<string> = new Set(['table', 'view']);

export type StatusWhat = 'opening' | 'closing' | 'problem' | 'loading' | 'failed' | 'empty' | 'more' | 'kinds_cut';

export type Item =
  | { t: 'conn'; connId: string }
  /** kind: the group whose own listing this is about. */
  | { t: 'status'; connId: string; what: StatusWhat; path?: string[]; ref?: Ref; kind?: string; error?: unknown }
  /** path: the container's own path, its name last. */
  | { t: 'container'; connId: string; path: string[]; obj: DbObject; level: Level | null }
  /** count: as the driver counted (null: only the listing says, more: the listing has more). */
  | { t: 'group'; connId: string; path: string[]; kind: string; count: number | null; listed: number; more: boolean }
  | { t: 'object'; connId: string; ref: Ref; obj: DbObject; opens: boolean }
  /** part: 'columns', or a section's feature; count null: not counted. */
  | { t: 'part'; connId: string; ref: Ref; part: string; count: number | null }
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
  /** The listings of single groups (a kind listed apart), by the group's key. */
  groupLists?: Record<string, ListState>;
  /** The kinds answers, by the container's list key. */
  kinds?: Record<string, Answered<KindsAnswer>>;
  /** The outline answers, by the object's key. */
  outlines?: Record<string, Answered<OutlineAnswer>>;
  /** The title of a group of objects of a kind (a plural: "Tables"), for a connection's driver. */
  groupTitle: (kind: string, connId: string) => string;
  /** The title of a part: Columns, or a section's; null for a section the connection's driver does not declare (no part). */
  partTitle: (part: string, connId: string) => string | null;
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
  const k = path.length > 0 ? input.kinds?.[at] : undefined;
  if (state.objects.length === 0) {
    // An empty container below the top: its groups once the kinds answer names
    // one, the loading row while it is asked for (so that "nothing here" does
    // not show before the groups), and nothing here without an answer.
    if (k?.status === 'loading') return [status(at, connId, 'loading', { path })];
    if (k?.status !== 'loaded' || k.answer.kinds.length === 0) return [status(at, connId, 'empty', { path })];
  }
  const more = state.more ? [status(at, connId, 'more', { path })] : [];
  if (path.length === 0) return [...state.objects.map((o) => objectNode(input, connId, path, o, levels)), ...more];
  const kinds = k?.status === 'loaded' ? k.answer : null;
  const groups = groupsOf(kinds, state.objects, byRank(levels)).map((g): Node => {
    const gk = groupKey(connId, path, g.kind);
    const own = input.groupLists?.[gk];
    const base = { key: gk, label: input.groupTitle(g.kind, connId) };
    if (own) {
      // Listed on its own: its objects, its pages, its own loading and failure.
      const children =
        own.status === 'loading'
          ? [status(gk, connId, 'loading', { path, kind: g.kind })]
          : own.status === 'failed'
            ? [status(gk, connId, 'failed', { path, kind: g.kind, error: own.error })]
            : [...own.objects.map((o) => objectNode(input, connId, path, o, levels)), ...(own.more ? [status(gk, connId, 'more', { path, kind: g.kind })] : [])];
      const listed = own.status === 'loaded' ? own.objects.length : 0;
      // An own listing that holds nothing, of a group counted 0, opens to nothing as
      // any group with nothing in it does (also in the moment before it is dropped:
      // staleGroupLists).
      if (own.status === 'loaded' && listed === 0 && !own.more && g.count === 0) {
        return { ...base, children: null, data: { t: 'group', connId, path, kind: g.kind, count: g.count, listed, more: false } };
      }
      return { ...base, children, data: { t: 'group', connId, path, kind: g.kind, count: g.count, listed, more: own.status === 'loaded' && own.more } };
    }
    return {
      ...base,
      // A group with nothing in it opens to nothing.
      children: g.count === 0 && g.objects.length === 0 ? null : g.objects.map((o) => objectNode(input, connId, path, o, levels)),
      data: { t: 'group', connId, path, kind: g.kind, count: g.count, listed: g.objects.length, more: state.more },
    };
  });
  const cut = kinds?.cut ? [status(at, connId, 'kinds_cut', { path })] : [];
  return [...groups, ...cut, ...more];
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

/**
 * The parts below a table or a view: its columns, once described, then the
 * sections its outline names (a section the driver does not declare has no
 * part). An outline that failed leaves the columns; its tab says why.
 */
function partsOf(input: TreeInput, connId: string, ref: Ref): Node[] {
  const key = refKey(connId, ref);
  const d = input.descs[key];
  const o = input.outlines?.[key];
  if (!d) return [];
  if (d.status === 'loading' || o?.status === 'loading') return [status(key, connId, 'loading', { ref })];
  if (d.status === 'failed') return [status(key, connId, 'failed', { ref, error: d.error })];
  const keys = new Set(d.described.key);
  const columns = d.described.columns;
  const pk = partKey(connId, ref, 'columns');
  const parts: Node[] = [
    {
      key: pk,
      label: input.partTitle('columns', connId) ?? '',
      children: columns.map((c) => ({ key: `${pk}${SEP}${c.name}`, label: c.name, children: null, data: { t: 'column', connId, ref, column: c, key: keys.has(c.name) } })),
      data: { t: 'part', connId, ref, part: 'columns', count: columns.length },
    },
  ];
  if (o?.status === 'loaded') {
    for (const p of o.answer.parts) {
      const label = input.partTitle(p.section, connId);
      if (label === null) continue;
      parts.push({ key: partKey(connId, ref, `s${SEP}${p.section}`), label, children: null, data: { t: 'part', connId, ref, part: p.section, count: p.count } });
    }
  }
  return parts;
}

/** A driver's own kind ("engine:materialized_view") said in words when the program gives no title for it. */
export function kindWords(kind: string): string {
  const own = kind.includes(':') ? kind.slice(kind.indexOf(':') + 1) : kind;
  return own.replace(/_/g, ' ');
}

/**
 * The kinds of a container that are listed on their own: those the kinds
 * answer counts and its listing holds nothing of (a kind listed apart).
 */
export function listedApart(kinds: KindsAnswer | null, list: ListState | undefined): string[] {
  if (!kinds || list?.status !== 'loaded') return [];
  const held = new Set(list.objects.map((o) => o.kind));
  return kinds.kinds.filter((k) => k.count > 0 && !held.has(k.kind)).map((k) => k.kind);
}

const GROUP_PART = `${SEP}g${SEP}`;

/**
 * The listings of single groups that are no longer listed apart, by the
 * group's key: those whose container has both its kinds answer and its
 * listing loaded, and whose kind listedApart no longer names. A group's own
 * listing exists only while the group is listed apart: one started from a
 * kinds answer and a listing that did not agree yet (a table dropped, whose
 * listing came before the new counts; a first table made, whose counts came
 * before the new listing) is dropped once both agree, so that no refresh asks
 * it again. It is dropped only where the group loses nothing by it: the kind
 * is counted 0 or not named, or the container's listing has no further page
 * and so holds every object of it; while a further page is still to come, the
 * own listing keeps the rows the person saw. Nothing is named while the kinds
 * or the listing are loading or failed, so that nothing flickers; a listing
 * still loading of its own is named as a loaded one is.
 */
export function staleGroupLists(kinds: Record<string, Answered<KindsAnswer>>, lists: Record<string, ListState>, groupLists: Record<string, unknown>): string[] {
  const out: string[] = [];
  for (const gk of Object.keys(groupLists)) {
    // A path is held as JSON, which writes no raw control character: the last separator is the group's.
    const i = gk.lastIndexOf(GROUP_PART);
    if (i < 0) continue;
    const at = gk.slice(0, i);
    const kind = gk.slice(i + GROUP_PART.length);
    const k = kinds[at];
    const list = lists[at];
    if (k?.status !== 'loaded' || list?.status !== 'loaded') continue;
    if (listedApart(k.answer, list).includes(kind)) continue;
    const count = k.answer.kinds.find((x) => x.kind === kind)?.count ?? 0;
    if (count === 0 || !list.more) out.push(gk);
  }
  return out;
}

/**
 * Moves the request counters of entries the tree drops on: an answer still
 * on its way was asked with the number it had, so it is no longer the latest
 * and is not taken (it would bring the entry back). A counter is never
 * deleted: the next request would count from 1 again and could take the
 * number of the one still on its way.
 */
export function forgetAsked(asked: Map<string, number>, keys: readonly string[]): void {
  for (const k of keys) asked.set(k, (asked.get(k) ?? 0) + 1);
}
