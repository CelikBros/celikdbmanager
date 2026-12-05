import { useCallback, useEffect, useMemo, useRef, useState, type KeyboardEvent, type ReactNode } from 'react';

import type { ConnList } from '../app/Shell.tsx';
import { useI18n } from '../i18n/context.tsx';
import { numberText } from '../i18n/i18n.ts';
import { connectionPath, type Client } from '../lib/api.ts';
import { nextRefusals, saysBusy, tooManyAnswers } from '../lib/busy.ts';
import { engineMark } from '../lib/engines.ts';
import { FEATURE, has } from '../lib/features.ts';
import { buildTree, connKey, kindWords, listKey, refKey, type DescState, type Item, type ListState, type Node } from '../lib/explorer.ts';
import { plainMarked } from '../lib/marks.ts';
import { afterOf, firstPage, nextPage } from '../lib/paging.ts';
import type { OpenConnection } from '../lib/openConn.ts';
import { treeKey, typeAhead, visibleRows, type Row } from '../lib/treeModel.ts';
import type { Connection, DbObject, Described, Driver, ListAnswer, Ref } from '../lib/wire.ts';
import { Busy, ErrorGuide } from '../ui/Guidance.tsx';
import { EngineTag, Icon, type IconName } from '../ui/Icon.tsx';
import { Say, Shown } from '../ui/Shown.tsx';
import { ConnProblem } from './ConnProblem.tsx';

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

export function kindIcon(kind: string): IconName {
  if (kind === 'database') return 'db';
  if (kind === 'schema') return 'schema';
  if (kind === 'table') return 'table';
  if (kind === 'view') return 'view';
  if (kind.includes('materialized')) return 'matview';
  if (kind.includes('sequence')) return 'seq';
  return 'folder';
}

const DEFAULT_OPEN = new Set(['group', 'part']);

export function Explorer({ drivers, conns, connections, ctlOf, versions, onOpen, onClose, onEdit, onAdd, onReloadList, onOpenObject, onPicked, shownRef, note }: {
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
  onEdit: (c: Connection) => void;
  onAdd: () => void;
  onReloadList: () => void;
  onOpenObject: (connId: string, ref: Ref) => void;
  onPicked: (p: Picked | null) => void;
  /** The table or view the document shown is about. */
  shownRef: { connId: string; ref: Ref } | null;
  /** What a connection saved from here (the + above the tree, the start page) came to: shown under the toolbar. */
  note?: ReactNode;
}) {
  const { t, dt, lang, locale } = useI18n();
  const [lists, setLists] = useState<Record<string, ListState>>({});
  const [descs, setDescs] = useState<Record<string, DescState>>({});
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
  const load = useCallback(
    async (connId: string, path: string[], quiet = false) => {
      const ctl = ctlOf(connId);
      if (!ctl) return;
      const k = listKey(connId, path);
      const n = (asked.current.get(k) ?? 0) + 1;
      asked.current.set(k, n);
      if (!quiet) setLists((all) => ({ ...all, [k]: { status: 'loading' } }));
      try {
        const out = await ctl.work.post<ListAnswer>(connectionPath(connId, '/list'), { path });
        if (asked.current.get(k) !== n) return;
        setLists((all) => {
          const prev = all[k];
          const held = prev?.status === 'loaded' ? { objects: prev.objects, more: prev.more, pages: prev.pages ?? 1 } : null;
          return { ...all, [k]: { status: 'loaded', ...firstPage(held, out) } };
        });
        setRefusals((all) => (all[k] ? { ...all, [k]: 0 } : all));
      } catch (error) {
        if (asked.current.get(k) !== n) return;
        setRefusals((all) => ({ ...all, [k]: nextRefusals(all[k] ?? 0, error) }));
        // A refresh that fails keeps the list shown; one asked for shows why.
        setLists((all) => (quiet && all[k]?.status === 'loaded' ? all : { ...all, [k]: { status: 'failed', error } }));
      }
    },
    [ctlOf],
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
        setLists((all) => ({ ...all, [k]: { ...prev, loadingMore: false, moreError: error } }));
      }
    },
    [ctlOf, lists],
  );

  const describe = useCallback(
    async (connId: string, ref: Ref) => {
      const ctl = ctlOf(connId);
      if (!ctl) return;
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
        setDescs((all) => ({ ...all, [k]: { status: 'failed', error } }));
      }
    },
    [ctlOf],
  );

  // A connection that opened lists its top level and shows it open; one
  // that is no longer open forgets what it listed.
  const phaseOf = useRef(new Map<string, string>());
  const phaseKey = shownConns.map((c, i) => `${c.id}:${ctlStates[i]?.phase.kind ?? 'idle'}`).join(',');
  useEffect(() => {
    for (const c of shownConns) {
      const now = ctlOf(c.id)?.state.phase.kind ?? 'idle';
      const was = phaseOf.current.get(c.id);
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
    },
    [lists, toggled, ctlOf, load],
  );
  const refreshRef = useRef(refreshOpen);
  refreshRef.current = refreshOpen;

  // The refresh the tree makes on its own must not open a connection by
  // itself. A listing signs in on first use (the program's work.Call), so
  // after a close from another window it would open the connection again.
  // Where the driver has the activity list, which the program answers only
  // for a connection that is open (work.CallOpen), the tree asks it first:
  // not open, the connection says it was closed (lib/guard.ts) and nothing
  // is listed. A driver without it is listed as before.
  const autoRefresh = useCallback(async () => {
    const ids = new Set<string>();
    for (const k of Object.keys(lists)) {
      const connId = k.split('\u0001')[1];
      if (connId) ids.add(connId);
    }
    for (const connId of ids) {
      const ctl = ctlOf(connId);
      const phase = ctl?.state.phase;
      if (!ctl || phase?.kind !== 'open') continue;
      if (has(phase.opened.features, FEATURE.activityList)) {
        try {
          await ctl.work.get(connectionPath(connId, '/activity'));
        } catch (err) {
          // Refused because the program makes as many large answers as it
          // makes at once: the lists are asked as before, so that they are
          // refused at their own place and the tree counts it (lib/busy.ts);
          // a busy program refuses a listing before it does anything. Not
          // open (the connection says so itself) or failed: nothing is listed.
          if (!tooManyAnswers(err)) continue;
        }
        if (ctl.state.phase.kind !== 'open') continue;
      }
      refreshRef.current(connId);
    }
  }, [lists, ctlOf]);
  const autoRef = useRef(autoRefresh);
  autoRef.current = autoRefresh;
  useEffect(() => {
    const timer = setInterval(() => void autoRef.current(), TREE_REFRESH_MS);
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

  // --- the rows -------------------------------------------------------------
  const groupTitle = useCallback(
    (kind: string) => {
      if (kind === 'database') return t('group.database');
      if (kind === 'schema') return t('group.schema');
      if (kind === 'table') return t('group.table');
      if (kind === 'view') return t('group.view');
      const own = dt(kind);
      if (own !== kind) return own;
      const words = kindWords(kind);
      return words.charAt(0).toLocaleUpperCase(locale) + words.slice(1);
    },
    [t, dt, locale],
  );
  const roots = useMemo(
    () =>
      buildTree({
        conns: shownConns.map((c) => ({ connection: ctlOf(c.id)?.state.phase.kind === 'idle' ? c : (ctlOf(c.id)?.state.identity ?? c), phase: ctlOf(c.id)?.state.phase ?? { kind: 'idle' } })),
        lists,
        descs,
        groupTitle,
        partTitle: () => t('part.columns'),
      }),
    // The controllers' states are read through phaseKey and the identities they hold.
    [connections, phaseKey, lists, descs, groupTitle, t, ctlStates.map((s) => s?.identity.version).join(',')],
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
      if (ctl && ctl.state.phase.kind === 'idle') onOpen(ctl.state.identity);
    }
    // Opened again, a list is listed again at once; what it showed stays until the answer comes.
    if (d.t === 'container') void load(d.connId, d.path, lists[listKey(d.connId, d.path)]?.status === 'loaded');
    if (d.t === 'object' && d.opens && descs[refKey(d.connId, d.ref)]?.status !== 'loading') void describe(d.connId, d.ref);
  };

  const toggle = (row: Row<Item>) => setOpen(row.node, !row.expanded);

  const activate = (row: Row<Item>) => {
    const d = row.node.data;
    if (d.t === 'object' && d.opens) onOpenObject(d.connId, d.ref);
    else if (d.t === 'column') onOpenObject(d.connId, d.ref);
    else if (row.node.children !== null) toggle(row);
  };

  const focusRow = (key: string) => {
    setSelected(key);
    const row = rows.find((r) => r.node.key === key);
    if (row) pick(row);
    rowRefs.current.get(key)?.focus();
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

  const kindName = (kind: string) => (kind === 'table' ? t('kind.table') : kind === 'view' ? t('kind.view') : groupTitle(kind));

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
        <button type="button" className="btn btn-icon" onClick={onAdd} title={t('conn.add')} aria-label={t('conn.add')} data-testid="tree-add">
          <Icon name="plus" />
        </button>
      </div>
      {note}
      {pickedGone && shownRef && (
        <p className="tree-note warn" role="status" data-testid="tree-gone">
          <Say k="tree.gone" data={{ name: shownRef.ref.name }} vars={{ kind: kindName(shownRef.ref.kind) }} />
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
        {rows.map((row) => (
          <TreeRow
            key={row.node.key}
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
          >
            <RowBody
              row={row}
              drivers={drivers}
              ctlOf={ctlOf}
              kindName={kindName}
              onClose={onClose}
              onEdit={onEdit}
              onRetry={(d) => (d.path ? void load(d.connId, d.path) : d.ref ? void describe(d.connId, d.ref) : undefined)}
              listOf={(connId, path) => lists[listKey(connId, path)]}
              onMore={(connId, path) => void loadMore(connId, path)}
              onOpenByName={(connId, path, name) => onOpenObject(connId, { path, kind: '', name })}
            />
          </TreeRow>
        ))}
      </div>
      {/* Said once for the whole tree, whichever open lists were refused. */}
      {Object.values(refusals).some(saysBusy) && (
        <p className="tree-note muted" role="status" data-testid="tree-busy">
          {t('tree.busy')}
        </p>
      )}
      <Parts row={selRow} lists={lists} descs={descs} ctlOf={ctlOf} groupTitle={groupTitle} lang={lang} />
    </div>
  );
}

function TreeRow({ row, focusable, selected, refFn, onPick, onToggle, onActivate, children }: {
  row: Row<Item>;
  focusable: boolean;
  selected: boolean;
  refFn: (el: HTMLDivElement | null) => void;
  onPick: () => void;
  onToggle: () => void;
  onActivate: () => void;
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
      data-testid={testId}
      data-name={name}
      data-kind={d.t === 'group' ? d.kind : d.t === 'object' ? d.ref.kind : undefined}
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

function RowBody({ row, drivers, ctlOf, kindName, onClose, onEdit, onRetry, listOf, onMore, onOpenByName }: {
  row: Row<Item>;
  drivers: Driver[];
  ctlOf: (id: string) => OpenConnection | undefined;
  kindName: (kind: string) => string;
  onClose: (connId: string) => void;
  onEdit: (c: Connection) => void;
  onRetry: (d: Extract<Item, { t: 'status' }>) => void;
  listOf: (connId: string, path: string[]) => ListState | undefined;
  onMore: (connId: string, path: string[]) => void;
  onOpenByName: (connId: string, path: string[], name: string) => void;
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
          <span className="sr-only">{open ? t('tree.conn_open') : t('tree.conn_closed')}</span>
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
        </>
      );
    case 'group':
      return (
        <>
          <Icon name={kindIcon(d.kind)} className={`k-${d.kind === 'view' ? 'view' : d.kind === 'schema' ? 'schema' : 'table'}`} />
          <span className="lb">{row.node.label}</span>
          <span className="ct">
            {numberText(d.count, lang)}
            {d.more ? '+' : ''}
          </span>
        </>
      );
    case 'object':
      return (
        <>
          <Icon name={kindIcon(d.ref.kind)} className={`k-${d.ref.kind === 'view' ? 'view' : 'table'}`} />
          <span className="lb" title={itemTitle(d.obj)}>
            <Shown text={d.obj.name} oneLine className="name" />
            {!d.opens && <small>{kindName(d.ref.kind)}</small>}
          </span>
        </>
      );
    case 'part':
      return (
        <>
          <Icon name="column" className="k-column" />
          <span className="lb">{row.node.label}</span>
          <span className="ct">{numberText(d.count, lang)}</span>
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
      if (d.what === 'more') {
        const path = d.path ?? [];
        const state = listOf(d.connId, path);
        const loaded = state?.status === 'loaded' ? state : null;
        // A table or view past the loaded pages still opens by its name.
        const byName = loaded !== null && path.length > 0 && loaded.objects.some((o) => !o.container);
        return (
          <div className="more-row" data-testid="tree-more">
            <button type="button" className="btn btn-line" disabled={loaded?.loadingMore === true} onClick={() => onMore(d.connId, path)} data-testid="tree-more-load">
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
      const driver = drivers.find((x) => x.id === ctl.state.identity.driver) ?? null;
      return <ConnProblem ctl={ctl} driver={driver} prefix="ws" compact onEdit={onEdit} onDismiss={() => onClose(d.connId)} />;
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
function Parts({ row, lists, descs, ctlOf, groupTitle, lang }: {
  row: Row<Item> | null;
  lists: Record<string, ListState>;
  descs: Record<string, DescState>;
  ctlOf: (id: string) => OpenConnection | undefined;
  groupTitle: (kind: string) => string;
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
    if (state?.status === 'loaded') {
      const kinds = [...new Set(state.objects.map((o) => o.kind))];
      body = (
        <ul className="plist" data-testid="parts-kinds">
          {kinds.map((k) => (
            <li key={k} className="prow">
              <Icon name={kindIcon(k)} size="s" />
              <span className="n">{groupTitle(k)}</span>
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
    title = groupTitle(d.kind);
    count = `${numberText(d.count, lang)}${d.more ? '+' : ''}`;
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
