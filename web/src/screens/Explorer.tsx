import { Fragment, useCallback, useEffect, useMemo, useRef, useState, type KeyboardEvent, type ReactNode } from 'react';

import type { ConnList } from '../app/Shell.tsx';
import { useI18n } from '../i18n/context.tsx';
import { numberText } from '../i18n/i18n.ts';
import { connectionPath, type Client } from '../lib/api.ts';
import { nextRefusals, saysBusy } from '../lib/busy.ts';
import { engineMark } from '../lib/engines.ts';
import { has } from '../lib/features.ts';
import { afterGivenUp, buildTree, connKey, forgetAsked, givenUp, groupKey, listedApart, listKey, refKey, staleGroupLists, type Answered, type DescState, type Item, type ListState, type Node } from '../lib/explorer.ts';
import { plainMarked } from '../lib/marks.ts';
import { afterOf, firstPage, nextPage } from '../lib/paging.ts';
import { readBody } from '../lib/refresh.ts';
import { groupTitle as kindGroupTitle, kindTitle, sectionInfo, sectionTitle, STRUCTURE_READ, type Texts } from '../lib/structure.ts';
import { offersOpen, stateWords, type OpenConnection } from '../lib/openConn.ts';
import { treeKey, typeAhead, visibleRows, type Row } from '../lib/treeModel.ts';
import type { Connection, DbObject, Described, Driver, KindsAnswer, ListAnswer, OutlineAnswer, Ref } from '../lib/wire.ts';
import { Busy, ErrorGuide } from '../ui/Guidance.tsx';
import { EngineTag, Icon, type IconName } from '../ui/Icon.tsx';
import { Say, Shown } from '../ui/Shown.tsx';
import { ConnProblem } from './ConnProblem.tsx';
import { rowButtonAct, treeActs, type TreeAct } from '../lib/design.ts';
import { transferActs, type TransferKind } from '../lib/transfer.ts';
import { TreeActButton, TreeMenu, TreeMenuButton, type RowAct } from './TreeMenu.tsx';

// The explorer: every saved connection, and below an open one what its
// driver lists (lib/explorer.ts), loaded when a node is opened (POST
// .../list, .../describe; the path travels in the body). Names are shown
// exactly as the engine stores them (ui/Shown.tsx). The tree follows the
// WAI-ARIA tree pattern (lib/treeModel.ts): one Tab stop, arrows, Home, End,
// Enter, and typing a name's first letters. A click picks a row; a double
// click or Enter opens it (a connection signs in, a table or view opens as a
// document). The search box keeps the rows that match among what is loaded.
//
// The open lists refresh by themselves every 30 seconds while what is shown
// stays in place, and at once when a node is opened again. A refresh that
// fails keeps the list shown; when the program refused one a few times in a
// row because it makes as many large answers as it makes at once, the tree
// says so, once (lib/busy.ts). Reading the lists extends nothing (lib/api.ts).

/** How often the open lists are listed again. */
export const TREE_REFRESH_MS = 30_000;

/** What the explorer has picked: the connection and the container a new console opens in. */
export interface Picked {
  connId: string;
  place: string[];
}

/** What a tree item's title says: the whole name, then the database's comment. */
export function itemTitle(o: Pick<DbObject, 'name' | 'comment'>): string {
  return o.comment ? `${plainMarked(o.name)}\n${plainMarked(o.comment)}` : plainMarked(o.name);
}

/** Whether a listing still holds the object a document shows. */
export function stillListed(objects: { name: string; kind: string }[], ref: { name: string; kind: string }): boolean {
  return objects.some((o) => o.name === ref.name && o.kind === ref.kind);
}

/** The icon of a kind the core knows; a driver's own kind has the plain one. */
/** The colour class of a kind's icon. */
export function kindClass(kind: string): string {
  if (kind === 'view' || kind === 'schema') return `k-${kind}`;
  if (kind === 'function' || kind === 'procedure') return 'k-func';
  return 'k-table';
}

export function kindIcon(kind: string): IconName {
  if (kind === 'database') return 'db';
  if (kind === 'schema') return 'schema';
  if (kind === 'table' || kind === '') return 'table';
  if (kind === 'view') return 'view';
  if (kind === 'sequence') return 'seq';
  if (kind === 'function' || kind === 'procedure') return 'func';
  return 'folder';
}

const DEFAULT_OPEN = new Set(['group', 'part']);

export function Explorer({ drivers, conns, connections, ctlOf, versions, onOpen, onClose, onEdit, onAdd, onReloadList, onOpenObject, onPicked, shownRef, note, onTableAct, onTransfer, redescribe }: {
  client: Client;
  drivers: Driver[];
  conns: ConnList;
  /** The connections the tree shows. */
  connections: Connection[];
  ctlOf: (id: string) => OpenConnection | undefined;
  /** Changes when a run may have changed what a connection lists: its open lists are listed again. */
  versions: Record<string, number>;
  onOpen: (c: Connection) => void;
  onClose: (connId: string) => void;
  /** Absent in the panel way, where a connection is never edited: no Edit is offered. */
  onEdit?: (c: Connection) => void;
  /** Absent in the panel way, where no connection is added: no + is shown. */
  onAdd?: () => void;
  onReloadList: () => void;
  /** Opens an object as a document, on the tab of a part when one is named ('columns' or a section's feature). */
  onOpenObject: (connId: string, ref: Ref, tab?: string) => void;
  onPicked: (p: Picked | null) => void;
  /** The table or view the document shown is about. */
  shownRef: { connId: string; ref: Ref } | null;
  /** What a connection saved from here (the + above the tree, the start page) came to: shown under the toolbar. */
  note?: ReactNode;
  /** An action on a group of tables (its container's path) or a table, where the connection changes tables (lib/design.ts). */
  onTableAct?: (act: TreeAct, connId: string, path: string[], ref: Ref | null) => void;
  /** An export or an import of a database, where the connection offers it (lib/transfer.ts); absent in the panel way. */
  onTransfer?: (what: TransferKind, connId: string, path: string[]) => void;
  /** Tables whose parts the tree describes again (after a change of their structure), where it shows them. */
  redescribe?: { connId: string; refs: Ref[]; n: number } | null;
}) {
  const { t, dt, lang, locale } = useI18n();
  const [menuFor, setMenuFor] = useState<string | null>(null);
  const [lists, setLists] = useState<Record<string, ListState>>({});
  const [descs, setDescs] = useState<Record<string, DescState>>({});
  const [kinds, setKinds] = useState<Record<string, Answered<KindsAnswer>>>({});
  const [groupLists, setGroupLists] = useState<Record<string, ListState>>({});
  const [outlines, setOutlines] = useState<Record<string, Answered<OutlineAnswer>>>({});
  const [toggled, setToggled] = useState<Set<string>>(() => new Set());
  const [selected, setSelected] = useState<string | null>(null);
  const [query, setQuery] = useState('');
  /** Each list's refreshes refused in a row for being busy (lib/busy.ts). */
  const [refusals, setRefusals] = useState<Record<string, number>>({});
  const asked = useRef(new Map<string, number>());
  const rowRefs = useRef(new Map<string, HTMLDivElement>());
  const typed = useRef<{ text: string; at: number }>({ text: '', at: 0 });

  // The connections: the saved list, and any this page still works on that
  // the list no longer names (deleted elsewhere, said under its node).
  const shownConns = connections;
  const ctlStates = shownConns.map((c) => ctlOf(c.id)?.state);

  // --- loading ---------------------------------------------------------------
  /** Whether a connection's session offers the structure reads (the groups' counts, an object's parts). */
  const structured = useCallback((connId: string) => {
    const phase = ctlOf(connId)?.state.phase;
    return phase?.kind === 'open' && has(phase.opened.features, STRUCTURE_READ);
  }, [ctlOf]);

  // A quiet load is one the page makes by itself (the 30-second refresh, the
  // refresh after a run): it says open_only and never signs in
  // (lib/refresh.ts). One the person asks for is sent as it is.

  /** The groups of a container with their counts; a refresh that fails keeps what is shown. */
  const loadKinds = useCallback(
    async (connId: string, path: string[], quiet: boolean) => {
      const ctl = ctlOf(connId);
      if (!ctl || !structured(connId)) return;
      const k = `${listKey(connId, path)}\u0001kinds`;
      const n = (asked.current.get(k) ?? 0) + 1;
      asked.current.set(k, n);
      const at = listKey(connId, path);
      if (!quiet) setKinds((all) => ({ ...all, [at]: { status: 'loading' } }));
      try {
        const answer = await ctl.work.post<KindsAnswer>(connectionPath(connId, '/kinds'), readBody({ path }, quiet));
        if (asked.current.get(k) !== n) return;
        setKinds((all) => ({ ...all, [at]: { status: 'loaded', answer } }));
      } catch (error) {
        if (asked.current.get(k) !== n) return;
        // Given up by the page: no failure (lib/explorer.ts, afterGivenUp).
        if (givenUp(error)) return setKinds((all) => afterGivenUp(all, at));
        // Without the counts the groups come from the listing, as they did.
        setKinds((all) => (quiet && all[at]?.status === 'loaded' ? all : { ...all, [at]: { status: 'failed', error } }));
      }
    },
    [ctlOf, structured],
  );

  const load = useCallback(
    async (connId: string, path: string[], quiet = false) => {
      const ctl = ctlOf(connId);
      if (!ctl) return;
      if (path.length > 0) void loadKinds(connId, path, quiet);
      const k = listKey(connId, path);
      const n = (asked.current.get(k) ?? 0) + 1;
      asked.current.set(k, n);
      if (!quiet) setLists((all) => ({ ...all, [k]: { status: 'loading' } }));
      try {
        const out = await ctl.work.post<ListAnswer>(connectionPath(connId, '/list'), readBody({ path }, quiet));
        if (asked.current.get(k) !== n) return;
        setLists((all) => {
          const prev = all[k];
          const held = prev?.status === 'loaded' ? { objects: prev.objects, more: prev.more, pages: prev.pages ?? 1 } : null;
          return { ...all, [k]: { status: 'loaded', ...firstPage(held, out) } };
        });
        setRefusals((all) => (all[k] ? { ...all, [k]: 0 } : all));
      } catch (error) {
        if (asked.current.get(k) !== n) return;
        if (givenUp(error)) return setLists((all) => afterGivenUp(all, k));
        setRefusals((all) => ({ ...all, [k]: nextRefusals(all[k] ?? 0, error) }));
        // A refresh that fails keeps the list shown; one asked for shows why.
        setLists((all) => (quiet && all[k]?.status === 'loaded' ? all : { ...all, [k]: { status: 'failed', error } }));
      }
    },
    [ctlOf, loadKinds],
  );

  /** The next page of a listing that has more: asked after the last name loaded. */
  const loadMore = useCallback(
    async (connId: string, path: string[]) => {
      const ctl = ctlOf(connId);
      const k = listKey(connId, path);
      const prev = lists[k];
      if (!ctl || prev?.status !== 'loaded' || prev.loadingMore) return;
      const held = { objects: prev.objects, more: prev.more, pages: prev.pages ?? 1 };
      const n = (asked.current.get(k) ?? 0) + 1;
      asked.current.set(k, n);
      setLists((all) => ({ ...all, [k]: { ...prev, loadingMore: true, moreError: undefined } }));
      try {
        const out = await ctl.work.post<ListAnswer>(connectionPath(connId, '/list'), { path, after: afterOf(held) });
        if (asked.current.get(k) !== n) return;
        setLists((all) => ({ ...all, [k]: { status: 'loaded', ...nextPage(held, out) } }));
      } catch (error) {
        if (asked.current.get(k) !== n) return;
        if (givenUp(error)) return setLists((all) => afterGivenUp(all, k));
        setLists((all) => ({ ...all, [k]: { ...prev, loadingMore: false, moreError: error } }));
      }
    },
    [ctlOf, lists],
  );

  /**
   * A group listed on its own (a kind listed apart from its container's
   * listing): its first page, or its next. self: the page asks by itself (a
   * refresh, or the first page asked once the counts came), so open_only.
   */
  const loadGroup = useCallback(
    async (connId: string, path: string[], kind: string, how: 'first' | 'quiet' | 'more' = 'first', self = how === 'quiet') => {
      const ctl = ctlOf(connId);
      if (!ctl) return;
      const k = groupKey(connId, path, kind);
      const prev = groupLists[k];
      if (how === 'more' && (prev?.status !== 'loaded' || prev.loadingMore)) return;
      const n = (asked.current.get(k) ?? 0) + 1;
      asked.current.set(k, n);
      if (how === 'first') setGroupLists((all) => ({ ...all, [k]: { status: 'loading' } }));
      if (how === 'more' && prev?.status === 'loaded') setGroupLists((all) => ({ ...all, [k]: { ...prev, loadingMore: true, moreError: undefined } }));
      const held = prev?.status === 'loaded' ? { objects: prev.objects, more: prev.more, pages: prev.pages ?? 1 } : null;
      try {
        const out = await ctl.work.post<ListAnswer>(connectionPath(connId, '/list'), readBody(how === 'more' && held ? { path, kinds: [kind], after: afterOf(held) } : { path, kinds: [kind] }, self));
        if (asked.current.get(k) !== n) return;
        setGroupLists((all) => {
          const was = all[k];
          const keep = was?.status === 'loaded' ? { objects: was.objects, more: was.more, pages: was.pages ?? 1 } : null;
          return { ...all, [k]: { status: 'loaded', ...(how === 'more' && held ? nextPage(held, out) : firstPage(keep, out)) } };
        });
      } catch (error) {
        if (asked.current.get(k) !== n) return;
        if (givenUp(error)) return setGroupLists((all) => afterGivenUp(all, k));
        setGroupLists((all) => {
          const was = all[k];
          if (how === 'more' && was?.status === 'loaded') return { ...all, [k]: { ...was, loadingMore: false, moreError: error } };
          return how === 'quiet' && was?.status === 'loaded' ? all : { ...all, [k]: { status: 'failed', error } };
        });
      }
    },
    [ctlOf, groupLists],
  );

  // A kind the kinds answer counts and the listing holds nothing of is listed on its own.
  useEffect(() => {
    for (const [at, k] of Object.entries(kinds)) {
      if (k.status !== 'loaded') continue;
      const [, connId, , pathJson] = at.split('\u0001');
      if (!connId || pathJson === undefined) continue;
      const path = JSON.parse(pathJson) as string[];
      for (const kind of listedApart(k.answer, lists[at])) {
        if (!groupLists[groupKey(connId, path, kind)]) void loadGroup(connId, path, kind, 'first', true);
      }
    }
  }, [kinds, lists, groupLists, loadGroup]);

  // A group's own listing exists only while the group is listed apart
  // (lib/explorer.ts, staleGroupLists): one no longer listed apart goes, so no
  // refresh asks it again, and its request counter moves on, so that an answer
  // still on its way is not taken and does not bring it back.
  useEffect(() => {
    const stale = staleGroupLists(kinds, lists, groupLists);
    if (stale.length === 0) return;
    forgetAsked(asked.current, stale);
    setGroupLists((all) => {
      const rest = { ...all };
      for (const gk of stale) delete rest[gk];
      return rest;
    });
  }, [kinds, lists, groupLists]);

  /** The sections an object has, with their counts: its parts after the columns. */
  const loadOutline = useCallback(
    async (connId: string, ref: Ref) => {
      const ctl = ctlOf(connId);
      if (!ctl || !structured(connId)) return;
      const k = refKey(connId, ref);
      const ask = `${k}\u0001outline`;
      const n = (asked.current.get(ask) ?? 0) + 1;
      asked.current.set(ask, n);
      setOutlines((all) => ({ ...all, [k]: all[k]?.status === 'loaded' ? all[k] : { status: 'loading' } }));
      try {
        const answer = await ctl.work.post<OutlineAnswer>(connectionPath(connId, '/outline'), ref);
        if (asked.current.get(ask) !== n) return;
        setOutlines((all) => ({ ...all, [k]: { status: 'loaded', answer } }));
      } catch (error) {
        if (asked.current.get(ask) !== n) return;
        if (givenUp(error)) return setOutlines((all) => afterGivenUp(all, k));
        setOutlines((all) => ({ ...all, [k]: { status: 'failed', error } }));
      }
    },
    [ctlOf, structured],
  );

  const describe = useCallback(
    async (connId: string, ref: Ref) => {
      const ctl = ctlOf(connId);
      if (!ctl) return;
      void loadOutline(connId, ref);
      const k = refKey(connId, ref);
      const n = (asked.current.get(k) ?? 0) + 1;
      asked.current.set(k, n);
      setDescs((all) => ({ ...all, [k]: { status: 'loading' } }));
      try {
        const d = await ctl.work.post<Described>(connectionPath(connId, '/describe'), ref);
        if (asked.current.get(k) !== n) return;
        setDescs((all) => ({ ...all, [k]: { status: 'loaded', described: d } }));
      } catch (error) {
        if (asked.current.get(k) !== n) return;
        if (givenUp(error)) return setDescs((all) => afterGivenUp(all, k));
        setDescs((all) => ({ ...all, [k]: { status: 'failed', error } }));
      }
    },
    [ctlOf, loadOutline],
  );

  // A connection that opened lists its top level and shows it open; one
  // that is no longer open forgets what it listed. A close the person asked
  // for that is under way (closing) changes nothing here: a close that did not
  // close (not sent, refused, or of an outcome not known) keeps the tree as it
  // was, and lists nothing again. A listing asked for then would sign in
  // again (it is not quiet) and open again on the program a connection whose
  // close may have gone through (lib/openConn.ts, askClose and closeAnswered);
  // one the person asks for after such a close is not sent before the close is
  // settled by one question, and fails in place when that question decides
  // nothing (lib/openConn.ts, closeSettled).
  const phaseOf = useRef(new Map<string, string>());
  const phaseKey = shownConns.map((c, i) => `${c.id}:${ctlStates[i]?.phase.kind ?? 'idle'}`).join(',');
  useEffect(() => {
    for (const c of shownConns) {
      const was = phaseOf.current.get(c.id);
      const kind = ctlOf(c.id)?.state.phase.kind ?? 'idle';
      const now = kind === 'closing' ? (was ?? 'idle') : kind;
      phaseOf.current.set(c.id, now);
      if (now === was) continue;
      if (now === 'open') {
        setToggled((s) => new Set(s).add(connKey(c.id)));
        void load(c.id, []);
      } else if (was === 'open') {
        const prefix = `${connKey(c.id)}\u0001`;
        const keep = <T,>(all: Record<string, T>) => Object.fromEntries(Object.entries(all).filter(([k]) => !k.startsWith(prefix)));
        setLists((all) => keep(all));
        setDescs((all) => keep(all));
        setKinds((all) => keep(all));
        setGroupLists((all) => keep(all));
        setOutlines((all) => keep(all));
        setToggled((s) => new Set([...s].filter((k) => !k.startsWith(prefix))));
      }
      if (now !== 'idle' && now !== 'open') setToggled((s) => new Set(s).add(connKey(c.id)));
    }
    // The phases are what changes; the list of connections comes with them.
  }, [phaseKey]);

  /** Lists again every open list of the open connections (or of one). */
  const refreshOpen = useCallback(
    (only?: string) => {
      for (const k of Object.keys(lists)) {
        const [, connId, , pathJson] = k.split('\u0001');
        if (!connId || pathJson === undefined || (only && connId !== only)) continue;
        if (ctlOf(connId)?.state.phase.kind !== 'open') continue;
        const path = JSON.parse(pathJson) as string[];
        const open = path.length === 0 || toggled.has(k);
        if (open) void load(connId, path, true);
      }
      // The groups listed on their own, where their container is open.
      for (const k of Object.keys(groupLists)) {
        const [, connId, , pathJson, , kind] = k.split('\u0001');
        if (!connId || pathJson === undefined || kind === undefined || (only && connId !== only)) continue;
        if (ctlOf(connId)?.state.phase.kind !== 'open') continue;
        const path = JSON.parse(pathJson) as string[];
        if (toggled.has(listKey(connId, path))) void loadGroup(connId, path, kind, 'quiet');
      }
    },
    [lists, groupLists, toggled, ctlOf, load, loadGroup],
  );
  const refreshRef = useRef(refreshOpen);
  refreshRef.current = refreshOpen;

  // The refresh the tree makes on its own: its reads say open_only, so a
  // connection closed elsewhere is said closed and never opened again.
  const autoRefresh = useCallback(() => {
    const ids = new Set<string>();
    for (const k of Object.keys(lists)) {
      const connId = k.split('\u0001')[1];
      if (connId) ids.add(connId);
    }
    for (const connId of ids) {
      const ctl = ctlOf(connId);
      const phase = ctl?.state.phase;
      if (!ctl || phase?.kind !== 'open') continue;
      refreshRef.current(connId);
    }
  }, [lists, ctlOf]);
  const autoRef = useRef(autoRefresh);
  autoRef.current = autoRefresh;
  useEffect(() => {
    const timer = setInterval(() => autoRef.current(), TREE_REFRESH_MS);
    return () => clearInterval(timer);
  }, []);

  // After a run that may have changed the structure, list that connection's open lists again.
  const seen = useRef<Record<string, number>>({});
  useEffect(() => {
    for (const [connId, v] of Object.entries(versions)) {
      if (seen.current[connId] === v) continue;
      seen.current[connId] = v;
      refreshRef.current(connId);
    }
  }, [versions]);
  // After a change of a table's structure, its parts shown in the tree are described again.
  useEffect(() => {
    if (!redescribe) return;
    for (const ref of redescribe.refs) if (descs[refKey(redescribe.connId, ref)]) void describe(redescribe.connId, ref);
  }, [redescribe?.n]);

  // --- the rows -------------------------------------------------------------
  const texts = useMemo<Texts>(() => ({ t, dt, lang, locale }), [t, dt, lang, locale]);
  const driverOf = useCallback(
    (connId: string) => {
      const id = ctlOf(connId)?.state.identity.driver;
      return drivers.find((x) => x.id === id) ?? null;
    },
    [ctlOf, drivers],
  );
  const groupTitle = useCallback((kind: string, connId: string) => kindGroupTitle(kind, driverOf(connId), texts), [driverOf, texts]);
  const partTitle = useCallback(
    (part: string, connId: string) => {
      if (part === 'columns') return t('part.columns');
      const info = sectionInfo(driverOf(connId), part);
      return info ? sectionTitle(info, texts) : null;
    },
    [driverOf, texts, t],
  );
  const roots = useMemo(
    () =>
      buildTree({
        conns: shownConns.map((c) => ({ connection: ctlOf(c.id)?.state.phase.kind === 'idle' ? c : (ctlOf(c.id)?.state.identity ?? c), phase: ctlOf(c.id)?.state.phase ?? { kind: 'idle' } })),
        lists,
        descs,
        kinds,
        groupLists,
        outlines,
        groupTitle,
        partTitle,
      }),
    // The controllers' states are read through phaseKey and the identities they hold.
    [connections, phaseKey, lists, descs, kinds, groupLists, outlines, groupTitle, partTitle, ctlStates.map((s) => s?.identity.version).join(',')],
  );
  const isOpen = useCallback((n: Node) => (DEFAULT_OPEN.has(n.data.t) ? !toggled.has(n.key) : toggled.has(n.key)), [toggled]);
  const rows = useMemo(() => visibleRows(roots, isOpen, query, lang === 'tr' ? 'tr' : 'en'), [roots, isOpen, query, lang]);
  const focusKey = rows.some((r) => r.node.key === selected) ? selected : (rows[0]?.node.key ?? null);

  const pick = (row: Row<Item>) => {
    setSelected(row.node.key);
    const d = row.node.data;
    const place = d.t === 'container' || d.t === 'group' ? d.path : d.t === 'object' || d.t === 'part' || d.t === 'column' ? d.ref.path : d.t === 'status' ? (d.path ?? d.ref?.path ?? []) : [];
    onPicked({ connId: d.connId, place });
    if (d.t === 'object' && d.opens && !descs[refKey(d.connId, d.ref)]) void describe(d.connId, d.ref);
  };

  const setOpen = (node: Node, open: boolean) => {
    const d = node.data;
    const defaultOpen = DEFAULT_OPEN.has(d.t);
    setToggled((s) => {
      const next = new Set(s);
      if (open !== defaultOpen) next.add(node.key);
      else next.delete(node.key);
      return next;
    });
    if (!open) return;
    if (d.t === 'conn') {
      const ctl = ctlOf(d.connId);
      // Only a connection not opened here opens by this (lib/openConn.ts, offersOpen).
      if (ctl && ctl.state.phase.kind === 'idle' && offersOpen(ctl.state.phase.kind, driverOf(d.connId) !== null)) onOpen(ctl.state.identity);
    }
    // Opened again, a list is listed again at once; what it showed stays until the answer comes.
    if (d.t === 'container') void load(d.connId, d.path, lists[listKey(d.connId, d.path)]?.status === 'loaded');
    if (d.t === 'object' && d.opens && descs[refKey(d.connId, d.ref)]?.status !== 'loading') void describe(d.connId, d.ref);
  };

  const toggle = (row: Row<Item>) => setOpen(row.node, !row.expanded);

  const activate = (row: Row<Item>) => {
    const d = row.node.data;
    if (d.t === 'object' && d.opens) onOpenObject(d.connId, d.ref);
    // Any other object opens as a document of its properties and sections where the session reads them.
    else if (d.t === 'object' && structured(d.connId)) onOpenObject(d.connId, d.ref);
    else if (d.t === 'column') onOpenObject(d.connId, d.ref, 'columns');
    else if (d.t === 'part' && d.part !== 'columns') onOpenObject(d.connId, d.ref, d.part);
    else if (row.node.children !== null) toggle(row);
    else if (d.t === 'part') onOpenObject(d.connId, d.ref, d.part);
  };

  const focusRow = (key: string) => {
    setSelected(key);
    const row = rows.find((r) => r.node.key === key);
    if (row) pick(row);
    rowRefs.current.get(key)?.focus();
  };

  /** What the tree offers on a row (nothing where the connection does not change tables). */
  const actsOf = (row: Row<Item> | undefined): RowAct[] => {
    if (!row) return [];
    const d = row.node.data;
    const phase = ctlOf(d.connId)?.state.phase;
    if (phase?.kind !== 'open') return [];
    // A database: its export and import, each where the connection offers it (lib/transfer.ts).
    if (d.t === 'container') return onTransfer ? transferActs(phase.opened.features, d.path) : [];
    if (!onTableAct) return [];
    if (d.t === 'group') return treeActs(phase.opened.features, { t: 'group', kind: d.kind });
    if (d.t === 'object') return treeActs(phase.opened.features, { t: 'object', kind: d.ref.kind });
    return [];
  };
  const doAct = (row: Row<Item>, act: RowAct) => {
    const d = row.node.data;
    setMenuFor(null);
    rowRefs.current.get(row.node.key)?.focus();
    if (act === 'export' || act === 'import') {
      if (d.t === 'container') onTransfer?.(act, d.connId, d.path);
      return;
    }
    if (d.t === 'group') onTableAct?.(act, d.connId, d.path, null);
    else if (d.t === 'object') onTableAct?.(act, d.connId, d.ref.path, d.ref);
  };

  const onKey = (e: KeyboardEvent<HTMLDivElement>) => {
    if (e.target instanceof HTMLElement && e.target.closest('button, input, select, textarea') && e.target.getAttribute('role') !== 'treeitem') return;
    if (e.key.length === 1 && !e.ctrlKey && !e.metaKey && !e.altKey && e.key !== ' ') {
      const now = Date.now();
      const text = now - typed.current.at < 700 ? typed.current.text + e.key : e.key;
      typed.current = { text, at: now };
      const to = typeAhead(rows, focusKey, text, lang === 'tr' ? 'tr' : 'en');
      if (to) {
        e.preventDefault();
        focusRow(to);
      }
      return;
    }
    if ((e.key === 'ContextMenu' || (e.shiftKey && e.key === 'F10')) && focusKey && actsOf(rows.find((r) => r.node.key === focusKey)).length > 0) {
      e.preventDefault();
      setMenuFor(focusKey);
      return;
    }
    const action = treeKey(rows, focusKey, e.key);
    if (!action) return;
    e.preventDefault();
    const row = rows.find((r) => r.node.key === action.key);
    if (!row) return;
    if (action.kind === 'focus') focusRow(action.key);
    else if (action.kind === 'expand') setOpen(row.node, true);
    else if (action.kind === 'collapse') setOpen(row.node, false);
    else activate(row);
  };

  // --- the picked object and the parts panel ---------------------------------
  const selRow = rows.find((r) => r.node.key === selected) ?? null;
  const pickedGone = (() => {
    if (!shownRef) return false;
    const listed = lists[listKey(shownRef.connId, shownRef.ref.path)];
    return listed?.status === 'loaded' && !listed.more && !stillListed(listed.objects, shownRef.ref);
  })();

  const kindName = (kind: string, connId: string) => kindTitle(kind, driverOf(connId), texts);

  return (
    <div className="explorer">
      <div className="panel-head">
        <label className="search">
          <Icon name="search" size="s" />
          <span className="sr-only">{t('tree.search')}</span>
          <input type="search" value={query} onChange={(e) => setQuery(e.target.value)} placeholder={t('tree.search')} spellCheck={false} data-testid="tree-search" />
        </label>
        <button
          type="button"
          className="btn btn-icon"
          onClick={() => {
            onReloadList();
            refreshOpen();
          }}
          title={t('tree.refresh')}
          aria-label={t('tree.refresh')}
          data-testid="tree-refresh"
        >
          <Icon name="refresh" />
        </button>
        {onAdd && (
          <button type="button" className="btn btn-icon" onClick={onAdd} title={t('conn.add')} aria-label={t('conn.add')} data-testid="tree-add">
            <Icon name="plus" />
          </button>
        )}
      </div>
      {note}
      {pickedGone && shownRef && (
        <p className="tree-note warn" role="status" data-testid="tree-gone">
          <Say k="tree.gone" data={{ name: shownRef.ref.name }} vars={{ kind: kindName(shownRef.ref.kind, shownRef.connId) }} />
        </p>
      )}
      {conns.error !== null && conns.list === null && (
        <div className="tree-note">
          <ErrorGuide
            error={conns.error}
            action={
              <button type="button" className="btn btn-line" onClick={onReloadList}>
                {t('action.try_again')}
              </button>
            }
          />
        </div>
      )}
      {conns.list === null && conns.error === null && <Busy>{t('conn.loading')}</Busy>}
      {conns.list !== null && shownConns.length === 0 && (
        <p className="tree-note muted" data-testid="tree-no-connections">
          {t('tree.no_connections')}
        </p>
      )}
      {query.trim() !== '' && Object.values(lists).some((l) => l.status === 'loaded' && l.more) && (
        <p className="tree-note muted" role="status" data-testid="tree-search-partial">
          {t('tree.search_partial')}
        </p>
      )}
      <div className="tree" role="tree" aria-label={t('tree.label')} onKeyDown={onKey} data-testid="tree">
        {rows.map((row) => {
          const acts = actsOf(row);
          // The action the row shows at all times, beside its menu (lib/design.ts, rowButtonAct).
          const quick = rowButtonAct(acts);
          return (
          <Fragment key={row.node.key}>
          <TreeRow
            row={row}
            focusable={row.node.key === focusKey}
            selected={row.node.key === selected}
            refFn={(el) => {
              if (el) rowRefs.current.set(row.node.key, el);
              else rowRefs.current.delete(row.node.key);
            }}
            onPick={() => pick(row)}
            onToggle={() => toggle(row)}
            onActivate={() => activate(row)}
            onMenu={acts.length > 0 ? () => setMenuFor(row.node.key) : undefined}
          >
            <RowBody
              row={row}
              drivers={drivers}
              ctlOf={ctlOf}
              kindName={kindName}
              onClose={onClose}
              onEdit={onEdit}
              onRetry={(d) => (d.path && d.kind ? void loadGroup(d.connId, d.path, d.kind) : d.path ? void load(d.connId, d.path) : d.ref ? void describe(d.connId, d.ref) : undefined)}
              listOf={(connId, path, kind) => (kind ? groupLists[groupKey(connId, path, kind)] : lists[listKey(connId, path)])}
              onMore={(connId, path, kind) => void (kind ? loadGroup(connId, path, kind, 'more') : loadMore(connId, path))}
              onOpenByName={(connId, path, name) => onOpenObject(connId, { path, kind: '', name })}
              act={
                acts.length > 0 ? (
                  <>
                    {quick && <TreeActButton act={quick} onAct={() => doAct(row, quick)} />}
                    <TreeMenuButton open={menuFor === row.node.key} onOpen={() => setMenuFor(menuFor === row.node.key ? null : row.node.key)} label={row.node.data.t === 'container' ? t('xfer.act.menu') : undefined} />
                  </>
                ) : null
              }
            />
          </TreeRow>
          {menuFor === row.node.key && acts.length > 0 && (
            <TreeMenu
              acts={acts}
              label={row.node.data.t === 'container' ? t('xfer.act.menu') : t('design.act.menu')}
              onAct={(a) => doAct(row, a)}
              onClose={() => {
                setMenuFor(null);
                rowRefs.current.get(row.node.key)?.focus();
              }}
            />
          )}
          </Fragment>
          );
        })}
      </div>
      {/* Said once for the whole tree, whichever open lists were refused. */}
      {Object.values(refusals).some(saysBusy) && (
        <p className="tree-note muted" role="status" data-testid="tree-busy">
          {t('tree.busy')}
        </p>
      )}
      <Parts row={selRow} lists={lists} descs={descs} kinds={kinds} ctlOf={ctlOf} groupTitle={groupTitle} lang={lang} />
    </div>
  );
}

function TreeRow({ row, focusable, selected, refFn, onPick, onToggle, onActivate, onMenu, children }: {
  row: Row<Item>;
  focusable: boolean;
  selected: boolean;
  refFn: (el: HTMLDivElement | null) => void;
  onPick: () => void;
  onToggle: () => void;
  onActivate: () => void;
  /** Opens the row's menu of actions, where it has one: the other mouse button opens it as its button does. */
  onMenu?: () => void;
  children: ReactNode;
}) {
  const d = row.node.data;
  const opens = row.node.children !== null;
  const guides: ReactNode[] = [];
  for (let i = 0; i < row.depth; i++) guides.push(<span key={i} className="g" aria-hidden="true" />);
  const testId =
    d.t === 'conn' ? 'tree-conn' : d.t === 'container' ? 'tree-container' : d.t === 'group' ? 'tree-group' : d.t === 'object' ? (d.opens ? 'tree-relation' : 'tree-object') : d.t === 'part' ? 'tree-part' : d.t === 'column' ? 'tree-column' : undefined;
  const name = d.t === 'container' ? d.obj.name : d.t === 'object' ? d.obj.name : d.t === 'column' ? d.column.name : d.t === 'conn' ? row.node.label : undefined;
  return (
    <div
      ref={refFn}
      role="treeitem"
      aria-level={row.depth + 1}
      aria-setsize={row.size}
      aria-posinset={row.pos}
      aria-expanded={opens ? row.expanded : undefined}
      aria-selected={selected}
      tabIndex={focusable ? 0 : -1}
      className={`tr tr-${d.t}${selected ? ' sel' : ''}${d.t === 'status' ? ' tr-status' : ''}`}
      onClick={(e) => {
        if (d.t === 'status' && e.target instanceof HTMLElement && e.target.closest('button')) return;
        onPick();
      }}
      onDoubleClick={(e) => {
        if (e.target instanceof HTMLElement && e.target.closest('button')) return;
        onActivate();
      }}
      onFocus={(e) => {
        if (e.target === e.currentTarget && !selected) onPick();
      }}
      onContextMenu={
        onMenu
          ? (e) => {
              // A row without actions keeps the browser's own menu.
              e.preventDefault();
              onMenu();
            }
          : undefined
      }
      data-testid={testId}
      data-name={name}
      data-kind={d.t === 'group' ? d.kind : d.t === 'object' ? d.ref.kind : undefined}
      data-part={d.t === 'part' ? d.part : undefined}
    >
      {guides}
      {opens ? (
        <span
          className="tw"
          aria-hidden="true"
          onClick={(e) => {
            e.stopPropagation();
            onPick();
            onToggle();
          }}
          data-testid="tree-twisty"
        >
          <Icon name={row.expanded ? 'chev-d' : 'chev-r'} size="s" />
        </span>
      ) : (
        <span className="tw" aria-hidden="true" />
      )}
      {children}
    </div>
  );
}

function RowBody({ row, drivers, ctlOf, kindName, onClose, onEdit, onRetry, listOf, onMore, onOpenByName, act }: {
  row: Row<Item>;
  drivers: Driver[];
  ctlOf: (id: string) => OpenConnection | undefined;
  kindName: (kind: string, connId: string) => string;
  onClose: (connId: string) => void;
  onEdit?: (c: Connection) => void;
  onRetry: (d: Extract<Item, { t: 'status' }>) => void;
  listOf: (connId: string, path: string[], kind?: string) => ListState | undefined;
  onMore: (connId: string, path: string[], kind?: string) => void;
  onOpenByName: (connId: string, path: string[], name: string) => void;
  /** The button of the row's actions on tables, where there are any. */
  act: ReactNode;
}) {
  const { t, lang } = useI18n();
  const d = row.node.data;
  switch (d.t) {
    case 'conn': {
      const ctl = ctlOf(d.connId);
      const state = ctl?.state;
      const identity = state?.identity;
      const mark = identity ? engineMark(drivers, identity.driver) : null;
      const driver = identity ? drivers.find((x) => x.id === identity.driver) : undefined;
      const open = state?.phase.kind === 'open' ? state.phase.opened : null;
      const about = open ? `${open.server.product} ${open.server.version}` : (driver?.name ?? '');
      return (
        <>
          {mark && <EngineTag letters={mark.letters} tone={mark.tone} />}
          {/* One line: the name is whole; what follows it is cut first, and whole in the title. */}
          <span className="lb" title={plainMarked(about ? `${row.node.label} · ${about}` : row.node.label)}>
            <Shown text={row.node.label} oneLine className="name" />
            <small>{about}</small>
          </span>
          <span className={`state${open ? '' : ' off'}`} aria-hidden="true" />
          <span className="sr-only">{t(stateWords(state?.phase ?? { kind: 'idle' }))}</span>
          {open && (
            <button
              type="button"
              className="btn btn-icon row-act"
              tabIndex={-1}
              onClick={(e) => {
                e.stopPropagation();
                // The button goes with the open state: the focus stays on the connection's row.
                const item = e.currentTarget.closest<HTMLElement>('[role="treeitem"]');
                onClose(d.connId);
                item?.focus();
              }}
              title={t('ws.close')}
              aria-label={t('ws.close')}
              data-testid="ws-close"
            >
              <Icon name="unplug" size="s" />
            </button>
          )}
        </>
      );
    }
    case 'container':
      return (
        <>
          <Icon name={kindIcon(d.obj.kind)} className={`k-${d.obj.kind === 'database' ? 'db' : d.obj.kind === 'schema' ? 'schema' : 'table'}`} />
          <span className="lb" title={itemTitle(d.obj)}>
            <Shown text={d.obj.name} oneLine className="name" />
          </span>
          {act}
        </>
      );
    case 'group':
      // The count is the driver's where it answered one; otherwise what is listed, with a + when more follow.
      return (
        <>
          <Icon name={kindIcon(d.kind)} className={kindClass(d.kind)} />
          <span className={`lb${d.count === 0 ? ' dim' : ''}`}>{row.node.label}</span>
          <span className={`ct${d.count === 0 ? ' dim' : ''}`} data-testid="tree-group-count">
            {d.count !== null ? numberText(d.count, lang) : `${numberText(d.listed, lang)}${d.more ? '+' : ''}`}
          </span>
          {act}
        </>
      );
    case 'object':
      return (
        <>
          <Icon name={kindIcon(d.ref.kind)} className={kindClass(d.ref.kind)} />
          <span className="lb" title={itemTitle(d.obj)}>
            <Shown text={d.obj.name} oneLine className="name" />
            {!d.opens && <small>{kindName(d.ref.kind, d.connId)}</small>}
          </span>
          {act}
        </>
      );
    case 'part':
      // A section the engine does not count cheaply has no number, never a 0.
      return (
        <>
          <Icon name={d.part === 'columns' ? 'column' : 'props'} className="k-column" />
          <span className="lb">{row.node.label}</span>
          {d.count !== null && <span className="ct">{numberText(d.count, lang)}</span>}
        </>
      );
    case 'column':
      return (
        <>
          <Icon name={d.key ? 'key' : 'column'} className={d.key ? 'k-key' : 'k-column'} />
          <span className="lb">
            <Shown text={d.column.name} oneLine className="name" />
            <small>
              <Shown text={d.column.type} oneLine />
            </small>
          </span>
        </>
      );
    case 'status': {
      if (d.what === 'loading') return <Busy testId="tree-loading">{t('tree.loading')}</Busy>;
      if (d.what === 'empty') return <span className="muted" data-testid="tree-empty">{t('tree.empty')}</span>;
      if (d.what === 'kinds_cut') return <span className="muted" data-testid="tree-kinds-cut">{t('tree.kinds_cut')}</span>;
      if (d.what === 'more') {
        const path = d.path ?? [];
        const state = listOf(d.connId, path, d.kind);
        const loaded = state?.status === 'loaded' ? state : null;
        // A table or view past the loaded pages still opens by its name.
        const byName = d.kind === undefined && loaded !== null && path.length > 0 && loaded.objects.some((o) => !o.container);
        return (
          <div className="more-row" data-testid="tree-more">
            <button type="button" className="btn btn-line" disabled={loaded?.loadingMore === true} onClick={() => onMore(d.connId, path, d.kind)} data-testid="tree-more-load">
              <Icon name="chev-d" size="s" />
              {loaded?.loadingMore ? t('tree.loading') : t('tree.more_load', { n: numberText(loaded?.objects.length ?? 0, lang) })}
            </button>
            {loaded?.moreError !== undefined && (
              <div className="problem compact">
                <ErrorGuide error={loaded.moreError} testId="tree-more-failed" />
              </div>
            )}
            {byName && <OpenByName onOpen={(name) => onOpenByName(d.connId, path, name)} />}
          </div>
        );
      }
      if (d.what === 'failed') {
        return (
          <div className="problem compact">
            <ErrorGuide
              error={d.error}
              testId="tree-failed"
              action={
                <button type="button" className="btn btn-line" onClick={() => onRetry(d)}>
                  {t('action.try_again')}
                </button>
              }
            />
          </div>
        );
      }
      const ctl = ctlOf(d.connId);
      if (!ctl) return null;
      return <ConnProblem ctl={ctl} driverOf={(c) => drivers.find((x) => x.id === c.driver) ?? null} prefix="ws" compact onEdit={onEdit} onDismiss={() => onClose(d.connId)} />;
    }
  }
}

/** Opens a table or view by its exact name, for a list cut into pages. */
function OpenByName({ onOpen }: { onOpen: (name: string) => void }) {
  const { t } = useI18n();
  const [name, setName] = useState('');
  return (
    <form
      className="by-name"
      onSubmit={(e) => {
        e.preventDefault();
        if (name !== '') onOpen(name);
      }}
    >
      <input type="text" value={name} onChange={(e) => setName(e.target.value)} aria-label={t('tree.by_name')} placeholder={t('tree.by_name')} spellCheck={false} data-testid="tree-by-name" />
      <button type="submit" className="btn btn-line" disabled={name === ''} data-testid="tree-by-name-open">
        {t('action.open')}
      </button>
    </form>
  );
}

/** Under the tree: the picked object's columns, or what the picked container holds. */
function Parts({ row, lists, descs, kinds, ctlOf, groupTitle, lang }: {
  row: Row<Item> | null;
  lists: Record<string, ListState>;
  descs: Record<string, DescState>;
  kinds: Record<string, Answered<KindsAnswer>>;
  ctlOf: (id: string) => OpenConnection | undefined;
  groupTitle: (kind: string, connId: string) => string;
  lang: 'en' | 'tr';
}) {
  const { t } = useI18n();
  const d = row?.node.data;
  let title: ReactNode = t('parts.title');
  let count: ReactNode = null;
  let body: ReactNode = <p className="muted parts-empty">{t('parts.pick')}</p>;
  if (d && (d.t === 'object' || d.t === 'part' || d.t === 'column') && (d.t !== 'object' || d.opens)) {
    const ref = d.ref;
    title = <ScopeName path={[...ref.path.slice(1), ref.name]} />;
    const state = descs[refKey(d.connId, ref)];
    if (state?.status === 'loaded') {
      const keys = new Set(state.described.key);
      count = t('parts.columns', { n: numberText(state.described.columns.length, lang) });
      body = (
        <ul className="plist" data-testid="parts-columns">
          {state.described.columns.map((c) => (
            <li key={c.name} className="prow">
              <Icon name={keys.has(c.name) ? 'key' : 'column'} size="s" className={keys.has(c.name) ? 'k-key' : 'k-column'} />
              <Shown text={c.name} oneLine className="n" />
              <Shown text={c.type} oneLine className="t" />
            </li>
          ))}
        </ul>
      );
    } else if (state?.status === 'failed') body = <p className="muted parts-empty">{t('parts.failed')}</p>;
    else body = <Busy>{t('tree.loading')}</Busy>;
  } else if (d && (d.t === 'container' || d.t === 'conn')) {
    const path = d.t === 'container' ? d.path : [];
    title = d.t === 'container' ? <ScopeName path={d.path} /> : <Shown text={ctlOf(d.connId)?.state.identity.name ?? ''} oneLine />;
    const state = lists[listKey(d.connId, path)];
    const counted = kinds[listKey(d.connId, path)];
    if (counted?.status === 'loaded' && path.length > 0) {
      body = (
        <ul className="plist" data-testid="parts-kinds">
          {counted.answer.kinds.map((k) => (
            <li key={k.kind} className={`prow${k.count === 0 ? ' dim' : ''}`}>
              <Icon name={kindIcon(k.kind)} size="s" />
              <span className="n">{groupTitle(k.kind, d.connId)}</span>
              <span className="t">{numberText(k.count, lang)}</span>
            </li>
          ))}
        </ul>
      );
    } else if (state?.status === 'loaded') {
      const listedKinds = [...new Set(state.objects.map((o) => o.kind))];
      body = (
        <ul className="plist" data-testid="parts-kinds">
          {listedKinds.map((k) => (
            <li key={k} className="prow">
              <Icon name={kindIcon(k)} size="s" />
              <span className="n">{groupTitle(k, d.connId)}</span>
              <span className="t">
                {numberText(state.objects.filter((o) => o.kind === k).length, lang)}
                {state.more ? '+' : ''}
              </span>
            </li>
          ))}
        </ul>
      );
    } else if (state?.status === 'loading') body = <Busy>{t('tree.loading')}</Busy>;
  } else if (d && d.t === 'group') {
    title = groupTitle(d.kind, d.connId);
    count = d.count !== null ? numberText(d.count, lang) : `${numberText(d.listed, lang)}${d.more ? '+' : ''}`;
    body = (
      <ul className="plist">
        {(row?.node.children ?? []).slice(0, 50).map((c) => (
          <li key={c.key} className="prow">
            <Icon name={kindIcon(d.kind)} size="s" />
            <Shown text={c.label} oneLine className="n" />
            <span className="t" />
          </li>
        ))}
      </ul>
    );
  }
  return (
    <section className="parts" aria-label={t('parts.title')} data-testid="parts">
      <div className="panel-head">
        <span className="title">{title}</span>
        {count && <span className="muted">{count}</span>}
      </div>
      {body}
    </section>
  );
}

function ScopeName({ path }: { path: string[] }) {
  return (
    <>
      {path.map((p, i) => (
        <span key={i}>
          {i > 0 && '.'}
          <Shown text={p} oneLine className="name" />
        </span>
      ))}
    </>
  );
}
