import { useCallback, useEffect, useMemo, useReducer, useRef, useState, type KeyboardEvent, type PointerEvent as ReactPointerEvent, type ReactNode } from 'react';

import { useI18n } from '../i18n/context.tsx';
import { clockText, numberText } from '../i18n/i18n.ts';
import { asideWords, type Client } from '../lib/api.ts';
import { nextRefusals, tooManyAnswers } from '../lib/busy.ts';
import { consolePlace, homeOf, noPlaceKey } from '../lib/consolePlace.ts';
import { closeUnknown, ConsoleSession } from '../lib/consoleSession.ts';
import { plainMarked } from '../lib/marks.ts';
import { closeDocs, docKey, docsOf, findDoc, holdJob, NO_DOCS, openDoc, showDoc, type Doc, type DocWish, type Docs } from '../lib/docs.ts';
import { JobStore } from '../lib/jobStore.ts';
import { FORMS_PATH, type Job, type TransferForms, type TransferKind } from '../lib/transfer.ts';
import { Jobs } from '../screens/Jobs.tsx';
import { readJob, Transfer } from '../screens/Transfer.tsx';
import { warningText } from '../lib/doorClock.ts';
import { engineMark } from '../lib/engines.ts';
import { FEATURE, has } from '../lib/features.ts';
import { CONSOLE_ROWS, CONSOLE_SECONDS, PAGE_SIZE, READ_SECONDS } from '../lib/limits.ts';
import type { LookChoice } from '../lib/look.ts';
import { browserConnTimers, elsewhere, OpenConnection } from '../lib/openConn.ts';
import { changesStructure } from '../lib/run.ts';
import type { Connection, Driver, Ref } from '../lib/wire.ts';
import { Activity } from '../screens/Activity.tsx';
import { ConnectionDialog } from '../screens/ConnectionForm.tsx';
import { Connections } from '../screens/Connections.tsx';
import { Explorer, kindIcon, type Picked } from '../screens/Explorer.tsx';
import { ObjectDoc } from '../screens/ObjectDoc.tsx';
import { SqlConsole } from '../screens/SqlConsole.tsx';
import { PanelStart, StartPage } from '../screens/StartPage.tsx';
import type { PanelLive } from '../lib/way.ts';
import { PanelBack } from '../ui/PanelBack.tsx';
import { ConnectionIdentity } from '../ui/ConnectionIdentity.tsx';
import { ConfirmDialog } from '../ui/Dialog.tsx';
import { DoorAside, ErrorGuide, Guidance } from '../ui/Guidance.tsx';
import { EngineTag, Icon, type IconName } from '../ui/Icon.tsx';
import { Say, Shown } from '../ui/Shown.tsx';
import { ScopeText } from '../screens/SqlConsole.tsx';
import { ConnProblem } from '../screens/ConnProblem.tsx';
import { TopBar } from './TopBar.tsx';
import { afterRun } from '../lib/afterRun.ts';
import type { TreeAct } from '../lib/design.ts';
import type { TableResult } from '../lib/tableWire.ts';
import { withoutWindow } from '../lib/tableFlow.ts';
import { Designer } from '../screens/Designer.tsx';
import { TableActHost, type TableAct } from '../screens/TablePlan.tsx';

// The signed-in window: the top bar, the explorer on the left (its width
// set by the splitter in steps), the strip of open documents, the document
// shown, and the status bar. Several connections may be open, each with its
// own documents; every document stays as it was while another is shown.
//
// The list of saved connections refreshes by itself every 30 seconds; reading
// it extends nothing. A refresh the program refuses because it makes as many
// large answers as it makes at once keeps the list shown (lib/busy.ts).

const REFRESH_MS = 30_000;
/** How often a console's state is read while nothing runs; reading extends nothing. */
const CONSOLE_STATUS_MS = 20_000;
/** How often an export or an import that works is read; reading extends nothing. */
const JOB_READ_MS = 2_000;

/** The explorer's widths: 200 px and then 24 px a step (styles/app.css, .sw-N). */
export const SIDE_STEPS = 15;
const SIDE_DEFAULT = 4;
const sideWidth = (step: number) => 200 + step * 24;

export interface ConnList {
  list: Connection[] | null;
  error: unknown;
  readAt: number | null;
  refusals: number;
}

type Ask =
  | { kind: 'close-doc'; doc: Extract<Doc, { kind: 'sql' }>; running: boolean }
  | { kind: 'close-conn'; connId: string; running: boolean; scope: string[] | null }
  | null;

type Form = { kind: 'new' } | { kind: 'edit'; connection: Connection; round: number } | null;

export function Shell({ client: base, gate, drivers, product, version, look, onSettings, onSignOut, warnLeft, warnLife = null, idleLimit, unreachable, unreached = false, held = false, panel = null, panelUser = null, onPanelEnded, notice }: {
  client: Client;
  /**
   * What the page does while it gets no answer (lib/reach.ts): it wraps the
   * screens' client, and each connection's work client outermost; none when absent.
   */
  gate?: (c: Client) => Client;
  drivers: Driver[];
  product: string;
  version: string;
  look: LookChoice;
  onSettings: () => void;
  /** Stand-alone way only. */
  onSignOut?: () => void;
  warnLeft: number | null;
  /**
   * Panel way: while the warning is about the window's time limit (which no
   * input moves), the whole minutes its sentence says; null while it is
   * about the idle end.
   */
  warnLife?: number | null;
  idleLimit: number | null;
  unreachable: boolean;
  /**
   * The page's requests get no answer now (lib/reach.ts, ReachView.unreached).
   * When answers come again, a close the person asked for that got no answer
   * is checked (lib/consoleSession.ts, lib/openConn.ts: closeAnswered).
   */
  unreached?: boolean;
  /**
   * Panel way: the door holds requests now (app/App.tsx, heldAfter). When it
   * passes them on again, a close the door held is checked as above.
   */
  held?: boolean;
  /**
   * The panel way's sign-in; null in the stand-alone way. In the panel way
   * the one connection opens by itself, and what leads to a route this way
   * lacks is not there: the connections list and its form, test, edit and
   * delete, and sign-out. The way back to the panel's databases and the
   * databases the panel opened the window for are there instead.
   */
  panel?: PanelLive | null;
  /** Panel way: the panel user whose window this is, as the door names it; shown as text beside the connection. */
  panelUser?: string | null;
  /**
   * Panel way: the program answers for no connection of this window's
   * sign-in (its one connection is not listed, or said deleted or changed).
   * That answer is the program's own (unmarked), so it does not end the
   * window: the page reads the door's state and otherwise says the problem
   * with its fix (app/App.tsx, panelProblem).
   */
  onPanelEnded?: () => void;
  /** Notices above the documents: the page gets no answer (lib/reach.ts), the panel way's "cannot pass this on right now". */
  notice?: ReactNode;
}) {
  const { t, lang } = useI18n();
  const sentence = warningText(warnLife);
  const [, bump] = useReducer((n: number) => n + 1, 0);
  /** The screens' own client; a connection's work wraps base itself (OpenConnection). */
  const client = useMemo(() => (gate ? gate(base) : base), [base, gate]);

  // --- the saved connections ------------------------------------------------
  const [conns, setConns] = useState<ConnList>({ list: null, error: null, readAt: null, refusals: 0 });
  const shownList = useRef(false);
  const loadList = useCallback(
    async (own = false) => {
      try {
        const l = await client.get<Connection[]>('/api/v1/connections');
        shownList.current = true;
        setConns({ list: l, error: null, readAt: Date.now(), refusals: 0 });
      } catch (err) {
        setConns((c) => {
          const refusals = nextRefusals(c.refusals, err);
          if (own && shownList.current && tooManyAnswers(err)) return { ...c, refusals };
          return { ...c, error: err, refusals };
        });
      }
    },
    [client],
  );
  useEffect(() => {
    void loadList();
    const timer = setInterval(() => void loadList(true), REFRESH_MS);
    return () => clearInterval(timer);
  }, [loadList]);

  // --- one controller per connection touched --------------------------------
  const ctls = useRef(new Map<string, OpenConnection>());
  /** A connection's close that got no answer was found done: its documents go (set below). */
  const connClosedLater = useRef<(connId: string) => void>(() => undefined);
  const ensureCtl = useCallback(
    (c: Connection) => {
      let ctl = ctls.current.get(c.id);
      if (!ctl) {
        ctl = new OpenConnection(base, c, browserConnTimers(), gate);
        ctl.subscribe(bump);
        ctl.statements.subscribe(bump);
        ctl.onClosed(() => connClosedLater.current(c.id));
        // How many consoles of this page hold the connection, or are on their way (lib/statementWait.ts, seeConsoles).
        ctl.statements.seeConsoles(() => [...sessions.current.values()].filter((s) => s.connection === c.id && s.holds()).length);
        ctls.current.set(c.id, ctl);
      }
      return ctl;
    },
    [base, gate],
  );
  useEffect(() => {
    for (const c of conns.list ?? []) ensureCtl(c).listed(c);
    bump();
  }, [conns.list, ensureCtl]);
  // The tree shows the saved connections, and any this page still works on
  // that the list no longer names (deleted elsewhere: said under its node).
  const listed = new Set((conns.list ?? []).map((c) => c.id));
  const treeConns = [...(conns.list ?? [])];
  for (const c of ctls.current.values()) if (!listed.has(c.id) && c.state.phase.kind !== 'idle') treeConns.push(c.state.identity);

  // --- documents and their consoles -----------------------------------------
  const [docs, setDocs] = useState<Docs>(NO_DOCS);
  const docsNow = useRef(docs);
  docsNow.current = docs;
  const sessions = useRef(new Map<string, ConsoleSession>());
  const [versions, setVersions] = useState<Record<string, number>>({});
  const bumpVersion = useCallback((connId: string) => setVersions((v) => ({ ...v, [connId]: (v[connId] ?? 0) + 1 })), []);

  useEffect(() => {
    const timer = setInterval(() => {
      for (const s of sessions.current.values()) void s.poll();
    }, CONSOLE_STATUS_MS);
    return () => clearInterval(timer);
  }, []);

  // Answers come again, or the panel passes requests on again: a close the
  // person asked for that got no answer (or that the door held after it may
  // have passed it on) is checked (each knows whether it has one).
  useEffect(() => {
    if (unreached || held) return;
    for (const s of sessions.current.values()) void s.closeAnswered();
    for (const c of ctls.current.values()) void c.closeAnswered();
  }, [unreached, held]);

  // Leaving (sign-out, the sign-in ended): no more checks, every console
  // closed. Closes the page makes by itself, best-effort: the program ends
  // these consoles with the sign-in (lib/consoleSession.ts, close).
  useEffect(
    () => () => {
      for (const s of sessions.current.values()) s.close();
      sessions.current.clear();
      for (const c of ctls.current.values()) c.dispose();
      ctls.current.clear();
    },
    [],
  );

  const open = useCallback((wish: DocWish) => {
    setDocs((d) => {
      const next = openDoc(d, wish);
      const made = next.list.find((x) => x.id === next.active);
      if (made && made.kind === 'sql' && !sessions.current.has(made.id)) {
        const ctl = ctls.current.get(made.connId);
        if (ctl) {
          // The tab's place is fixed when it opens: its session's one place (lib/consoleSession.ts).
          const s = new ConsoleSession(ctl.work, made.connId, made.place, {
            onFinished: (a) => (changesStructure(a) ? bumpVersion(made.connId) : undefined),
            onRunning: (running) => ctl.statements.mark(made.id, running),
            // A making of unknown outcome: a console this page cannot see may hold the connection.
            onUnseen: () => ctl.statements.madeUnseen(),
            // The person's close that got no answer was found done: the tab goes, nothing more is sent.
            onClosed: () => {
              sessions.current.delete(made.id);
              setDocs((d) => closeDocs(d, [made.id]));
            },
          });
          sessions.current.set(made.id, s);
        }
      }
      return next;
    });
  }, [bumpVersion]);

  // A part picked in the tree (a column, a section) opens its object on that
  // part's tab: the object's document takes the request when it is its own.
  // An open without a part forgets the last request, so that a document
  // opened again later starts on its own tab.
  const [tabAsk, setTabAsk] = useState<{ connId: string; ref: Ref; tab: string; n: number } | null>(null);
  const asks = useRef(0);
  const openObject = useCallback(
    (connId: string, ref: Ref, tab?: string) => {
      open({ kind: 'object', connId, ref });
      setTabAsk(tab ? { connId, ref, tab, n: ++asks.current } : null);
    },
    [open],
  );
  const askFor = (doc: Extract<Doc, { kind: 'object' }>) =>
    tabAsk && findDoc({ list: [doc], active: null, made: 0 }, { kind: 'object', connId: tabAsk.connId, ref: tabAsk.ref }) ? { n: tabAsk.n, tab: tabAsk.tab } : null;

  // A change of a table's structure (screens/Designer.tsx, screens/TablePlan.tsx):
  // what the tree asks for a table, and what reads again after a run
  // (lib/afterRun.ts). Each document of the table reads again by itself: an
  // object document is made again (rounds), a designer is told (outside).
  const [tableAct, setTableAct] = useState<TableAct | null>(null);
  const tableActs = useRef(0);
  const [rounds, setRounds] = useState<Record<string, number>>({});
  const [redescribe, setRedescribe] = useState<{ connId: string; refs: Ref[]; n: number } | null>(null);
  const [dropped, setDropped] = useState<string | null>(null);
  const onTableAct = useCallback(
    (act: TreeAct, connId: string, path: string[], ref: Ref | null) => {
      setDropped(null);
      if (act === 'new') open({ kind: 'design', connId, ref: { path, kind: 'table', name: '' }, fresh: true });
      else if (ref && act === 'design') open({ kind: 'design', connId, ref, fresh: false });
      else if (ref && act !== 'design') setTableAct({ kind: act, connId, ref, n: ++tableActs.current });
    },
    [open],
  );
  const onTableRun = (connId: string, was: Ref, result: TableResult, from: string | null) => {
    const out = afterRun(docs, connId, was, result, from);
    setDocs(out.docs);
    if (out.reread.length > 0) setRounds((all) => Object.fromEntries([...Object.entries(all), ...out.reread.map((id) => [id, (all[id] ?? 0) + 1])]));
    bumpVersion(connId);
    setRedescribe((r) => ({ connId, refs: out.tree, n: (r?.n ?? 0) + 1 }));
    setDropped(out.dropped);
  };
  // The tree's action window shown now. Its end (closed, given up, its run
  // done) takes away only itself, by its own count, never a newer window
  // opened since (lib/tableFlow.ts, withoutWindow): its handlers are made
  // while it is the one shown, and keep its count.
  const actN = tableAct?.n ?? -1;

  /**
   * Documents go. Their consoles: closed best-effort when it went elsewhere
   * (closed, changed or deleted there) or nothing was sent for them; forgotten
   * when their connection's close went through (forget: they went with it).
   */
  const dropDocs = useCallback((ids: string[], forget = false) => {
    for (const id of ids) {
      const s = sessions.current.get(id);
      if (forget) s?.forget();
      else s?.close();
      sessions.current.delete(id);
    }
    setDocs((d) => closeDocs(d, ids));
  }, []);

  /**
   * The person closes an SQL tab (lib/consoleSession.ts, askClose): the tab
   * goes once its console's close is done; a close not sent or not answered
   * keeps it, shown, with what happened. A session that ended while its close
   * waited (the page left, the connection went) was taken away by what ended
   * it: nothing more is done here, no document closed twice, no focus moved.
   */
  const askCloseDoc = useCallback(async (id: string, fromKeys = false) => {
    const s = sessions.current.get(id);
    if (s) {
      const went = await s.askClose();
      if (sessions.current.get(id) !== s) return;
      if (!went) {
        setDocs((d) => (d.list.some((x) => x.id === id) ? showDoc(d, id) : d));
        return;
      }
    }
    if (fromKeys) focusStrip.current = true;
    sessions.current.delete(id);
    setDocs((d) => closeDocs(d, [id]));
  }, []);

  /** Closes a document, or asks first when its console has work under way; true when it closed. */
  const closeDoc = (doc: Doc, fromKeys = false): boolean => {
    if (doc.kind === 'sql') {
      const v = sessions.current.get(doc.id)?.state;
      if (v && (v.running || v.inTransaction) && !elsewhere(ctls.current.get(doc.connId)?.state.phase ?? { kind: 'idle' })) {
        setAsk({ kind: 'close-doc', doc, running: v.running });
        return false;
      }
      // Its console closes first (said in the tab when it cannot); the strip's focus follows when it went.
      void askCloseDoc(doc.id, fromKeys);
      return false;
    }
    dropDocs([doc.id]);
    return true;
  };

  // A connection closed, changed or deleted elsewhere: its consoles went with it.
  const phases = [...ctls.current.values()].map((c) => `${c.id}:${c.state.phase.kind}`).join(',');
  useEffect(() => {
    for (const ctl of ctls.current.values()) {
      if (!elsewhere(ctl.state.phase)) continue;
      for (const d of docsOf(docs, ctl.id)) sessions.current.get(d.id)?.connectionClosed();
    }
  }, [phases, docs]);
  // The tree's action window is no document: it goes when its connection goes,
  // any way (closed here, found closed later, closed, changed or deleted
  // elsewhere), and asks nothing more of it. A close under way keeps it, as it
  // keeps the documents.
  useEffect(() => {
    if (!tableAct) return;
    const kind = ctls.current.get(tableAct.connId)?.state.phase.kind;
    if (kind !== 'open' && kind !== 'closing') setTableAct(null);
  }, [phases, tableAct]);
  // The panel way: the connection said deleted or changed is another
  // sign-in's doing (see panelConnId below): the program's problem, said by
  // the page (onPanelEnded), which ends nothing.
  useEffect(() => {
    if (panel === null) return;
    for (const ctl of ctls.current.values()) {
      const kind = ctl.state.phase.kind;
      if (kind === 'gone' || kind === 'changed') {
        onPanelEnded?.();
        return;
      }
    }
  }, [phases, panel, onPanelEnded]);

  // --- connections: open, close, edit ---------------------------------------
  const [ask, setAsk] = useState<Ask>(null);
  const [closing, setClosing] = useState(false);
  const [form, setForm] = useState<Form>(null);
  // What the last save or delete came to, said where it was done: in the
  // Connections document when it was done there, else under the explorer's
  // toolbar (the + above the tree, the start page), never over a table or an
  // SQL tab. It goes when another document is shown, when the next add or
  // edit window opens, or when dismissed.
  const [note, setNote] = useState<{ key: 'conn.saved' | 'conn.deleted'; name: string; where: 'connections' | 'side' } | null>(null);
  const formOpen = form !== null;
  useEffect(() => {
    if (formOpen) setNote(null);
  }, [formOpen]);
  useEffect(() => {
    setNote(null);
  }, [docs.active]);
  const activeKind = useRef<string | null>(null);

  // What the window works on: the explorer's pick, or the connection opened last.
  const [picked, setPicked] = useState<Picked | null>(null);
  // Open from a row (the list, the tree) opens the record that row showed at
  // the moment of the click, checked against the program first
  // (lib/openConn.ts): never an older record the controller kept (one it
  // stopped taking from the list once it failed, was closed elsewhere or was
  // said changed), so Open on a row that names the connection as it is now
  // opens it, and Open on a row the list has not refreshed yet says what the
  // connection now points at.
  const openConnection = useCallback(
    (c: Connection) => {
      setPicked((p) => (p && p.connId === c.id ? p : { connId: c.id, place: [] }));
      void ensureCtl(c).open(c);
    },
    [ensureCtl],
  );

  // The panel way: the one connection opens by itself once listed, once in
  // the page's life (closed here, it opens again only when asked). Its
  // identifier is this sign-in's: a list without it, or the program saying it
  // does not know it (deleted, as the checks of lib/openConn.ts read it), means
  // that the program answers for another sign-in now: the program's problem,
  // said by the page (onPanelEnded), which ends nothing.
  const panelWay = panel !== null;
  const panelConnId = useRef<string | null>(null);
  const endedRef = useRef(onPanelEnded);
  endedRef.current = onPanelEnded;
  useEffect(() => {
    if (!panelWay || conns.list === null) return;
    if (panelConnId.current === null) {
      const first = conns.list[0];
      if (!first) {
        endedRef.current?.();
        return;
      }
      panelConnId.current = first.id;
      openConnection(first);
      return;
    }
    if (!conns.list.some((c) => c.id === panelConnId.current)) endedRef.current?.();
  }, [panelWay, conns.list, openConnection]);

  // --- exports and imports (screens/Transfer.tsx, screens/Jobs.tsx) -----------
  // The stand-alone way only: the panel way offers neither (no connection's
  // features hold them there), and nothing of them is read. The program's
  // forms and limits are read once; every reading of a job goes through the
  // store, which re-reads a database's part of the tree once an import seen
  // running has ended (lib/jobStore.ts). The jobs that work are read again on
  // the window's own clock, whether a tab of theirs is open or not; reading
  // extends nothing.
  const [forms, setForms] = useState<TransferForms | null>(null);
  const [formsProblem, setFormsProblem] = useState<unknown>(null);
  const loadForms = useCallback(async () => {
    if (panelWay) return;
    setFormsProblem(null);
    try {
      setForms(await client.get<TransferForms>(FORMS_PATH));
    } catch (err) {
      setFormsProblem(err);
    }
  }, [client, panelWay]);
  useEffect(() => {
    void loadForms();
  }, [loadForms]);
  const jobStore = useMemo(() => new JobStore((job) => bumpVersion(job.connection)), [bumpVersion]);
  useEffect(() => {
    if (panelWay) return;
    const reading = new Set<string>();
    let tick = 0;
    const timer = setInterval(() => {
      tick += 1;
      // A hidden page reads its working jobs less often.
      if (document.visibilityState !== 'visible' && tick % 5 !== 0) return;
      for (const id of jobStore.due(JOB_READ_MS - 500)) {
        if (reading.has(id)) continue;
        reading.add(id);
        void readJob(client, jobStore, id).finally(() => reading.delete(id));
      }
    }, JOB_READ_MS);
    return () => clearInterval(timer);
  }, [client, jobStore, panelWay]);
  const openTransfer = useCallback(
    (what: TransferKind, connId: string, path: string[]) => open({ kind: 'transfer', what, connId, path, job: null }),
    [open],
  );
  const openJob = (job: Job) => open({ kind: 'transfer', what: job.kind, connId: job.connection, path: job.path, job: job.id });

  /**
   * The person closes a connection (lib/openConn.ts, askClose): it goes, with
   * its documents, once its close is done; a close not sent, not answered or
   * refused keeps it and its documents as they were, and the page says so.
   */
  const reallyClose = async (connId: string) => {
    const ctl = ctls.current.get(connId);
    const result = ctl ? await ctl.askClose() : 'let_go';
    if (result === 'kept') return;
    // Its consoles went with a close known done; otherwise each is closed as before.
    dropDocs(docsOf(docsNow.current, connId).map((d) => d.id), result === 'done');
    // A place picked on it does not outlive it: opened again, it starts at its top.
    setPicked((p) => (p && p.connId === connId ? null : p));
  };
  connClosedLater.current = (connId: string) => {
    dropDocs(docsOf(docsNow.current, connId).map((d) => d.id), true);
    setPicked((p) => (p && p.connId === connId ? null : p));
  };

  const closeConnection = (connId: string) => {
    const ctl = ctls.current.get(connId);
    if (ctl && !elsewhere(ctl.state.phase)) {
      for (const d of docsOf(docs, connId)) {
        const v = sessions.current.get(d.id)?.state;
        if (v && (v.running || v.inTransaction)) {
          setAsk({ kind: 'close-conn', connId, running: v.running, scope: v.scope });
          return;
        }
      }
    }
    void reallyClose(connId);
  };

  const editConnection = (c: Connection) => setForm({ kind: 'edit', connection: c, round: 0 });

  const onSaved = (saved: Connection | null, wasEdit: Connection | null) => {
    setForm(null);
    if (!saved) return;
    // The note comes with the list that holds what was saved, not before it.
    const where = activeKind.current === 'connections' ? 'connections' : 'side';
    void loadList().finally(() => setNote({ key: 'conn.saved', name: saved.name, where }));
    // An edit of a connection that did not open: it opens again only when asked.
    const ctl = wasEdit ? ctls.current.get(wasEdit.id) : undefined;
    if (ctl && (ctl.state.phase.kind === 'failed' || ctl.state.phase.kind === 'idle')) {
      void ctl.close().then(() => ctl.listed(saved));
    }
  };

  // --- what the window works on now -----------------------------------------
  const activeDoc = docs.list.find((d) => d.id === docs.active) ?? null;
  activeKind.current = activeDoc?.kind ?? null;
  const currentConnId = activeDoc && activeDoc.kind !== 'connections' && activeDoc.kind !== 'jobs' ? activeDoc.connId : picked?.connId ?? null;
  const currentCtl = currentConnId ? ctls.current.get(currentConnId) : undefined;
  const currentPhase = currentCtl?.state.phase;
  const currentOpened = currentPhase?.kind === 'open' ? currentPhase.opened : null;
  const openCount = [...ctls.current.values()].filter((c) => c.state.phase.kind === 'open').length;

  /**
   * Where a new console opens: the container picked in the explorer when it
   * is on this connection; with none picked, on a connection that signs in to
   * no database of its own, the first of the databases the panel opened the
   * window for (lib/consolePlace.ts).
   */
  const newConsole = () => {
    if (!currentConnId || !currentOpened) return;
    const chosen = picked && picked.connId === currentConnId ? picked.place : [];
    const identity = currentCtl?.state.identity ?? null;
    const driver = driverOf(identity);
    // A driver the page does not know says nothing about where it signs in: the place stays as picked.
    const place = identity && driver ? consolePlace(chosen, homeOf(driver, identity), panel?.databases ?? null) : chosen;
    open({ kind: 'sql', connId: currentConnId, place });
  };

  // --- the explorer's width -------------------------------------------------
  const [side, setSide] = useState(SIDE_DEFAULT);
  const drag = useRef<{ x: number; step: number } | null>(null);
  const onSplitDown = (e: ReactPointerEvent<HTMLDivElement>) => {
    drag.current = { x: e.clientX, step: side };
    e.currentTarget.setPointerCapture(e.pointerId);
  };
  const onSplitMove = (e: ReactPointerEvent<HTMLDivElement>) => {
    if (!drag.current) return;
    const step = Math.max(0, Math.min(SIDE_STEPS, Math.round(drag.current.step + (e.clientX - drag.current.x) / 24)));
    if (step !== side) setSide(step);
  };
  const onSplitKey = (e: KeyboardEvent<HTMLDivElement>) => {
    const next = e.key === 'ArrowLeft' ? side - 1 : e.key === 'ArrowRight' ? side + 1 : e.key === 'Home' ? 0 : e.key === 'End' ? SIDE_STEPS : null;
    if (next === null) return;
    e.preventDefault();
    setSide(Math.max(0, Math.min(SIDE_STEPS, next)));
  };

  // --- the strip of documents -----------------------------------------------
  const stripRef = useRef<HTMLDivElement>(null);
  // A document closed from the keyboard: the focus goes to the tab shown next, not the page's body.
  const focusStrip = useRef(false);
  useEffect(() => {
    if (!focusStrip.current) return;
    focusStrip.current = false;
    const to = stripRef.current?.querySelector<HTMLElement>(`[data-doc="${docs.active}"]`);
    if (to) to.focus();
    else document.getElementById('main')?.focus();
  }, [docs]);
  const onStripKey = (e: KeyboardEvent<HTMLButtonElement>, doc: Doc) => {
    if (e.key === 'Delete') {
      e.preventDefault();
      if (closeDoc(doc, true)) focusStrip.current = true;
      return;
    }
    const to = docKey(docs, doc.id, e.key);
    if (!to) return;
    e.preventDefault();
    setDocs((d) => showDoc(d, to));
    stripRef.current?.querySelector<HTMLElement>(`[data-doc="${to}"]`)?.focus();
  };

  const driverOf = useCallback((c: Connection | null | undefined) => (c ? drivers.find((d) => d.id === c.driver) ?? null : null), [drivers]);
  const identityOf = (connId: string) => ctls.current.get(connId)?.state.identity ?? conns.list?.find((c) => c.id === connId) ?? null;

  // A connection held by a statement of one of this page's consoles: said
  // once, above the documents, with the way to its console; what could not be
  // read waits and is asked for again when the statement ends, and is answered
  // once a connection is free: an open console keeps its own until it is
  // closed (lib/statementWait.ts).
  const heldNotices = [...ctls.current.values()].map((ctl) => {
    const watch = ctl.statements.state;
    if (!watch.held) return null;
    const doc = docs.list.find((d): d is Extract<Doc, { kind: 'sql' }> => d.kind === 'sql' && d.id === watch.running[0]);
    if (!doc) return null;
    const name = t('doc.sql', { n: doc.n });
    return (
      <div key={ctl.id} className="statement-held">
        <Guidance
          tone="waiting"
          testId="statement-held"
          title={t('busy.statement.title', { console: name })}
          next={t('busy.statement.next', { console: name })}
          action={
            doc.id !== docs.active ? (
              <button type="button" className="btn" onClick={() => setDocs((d) => showDoc(d, doc.id))} data-testid="statement-held-show">
                {t('busy.statement.show', { console: name })}
              </button>
            ) : undefined
          }
        >
          <p className="muted" data-testid="statement-held-conn">
            <Shown text={ctl.state.identity.name} oneLine className="name" />
          </p>
        </Guidance>
      </div>
    );
  });

  // A close of a connection the person asked for that did not close: said
  // above the documents, with the connection's name, until dismissed, closed
  // or opened again (lib/openConn.ts, askClose).
  const closeNotices = [...ctls.current.values()].map((ctl) => {
    const why = ctl.state.closeAsked;
    if (why === null) return null;
    return (
      <div key={`close-${ctl.id}`} className="conn-close-note">
        <Guidance
          tone={closeUnknown(why) ? 'unknown' : 'failed'}
          testId={`conn-close-${why.replace('_', '-')}`}
          title={t(`ws.close.${why}.title`)}
          next={t(`ws.close.${why}.next`)}
          action={
            <button type="button" className="btn" onClick={() => ctl.dismissCloseNote()} data-testid="conn-close-dismiss">
              {t('note.dismiss')}
            </button>
          }
        >
          <p className="muted" data-testid="conn-close-conn">
            <Shown text={ctl.state.identity.name} oneLine className="name" />
          </p>
          {/* A close the door held: its own sentence beside the page's words. */}
          {why === 'held' && <DoorAside words={asideWords(ctl.state.closeError)} />}
        </Guidance>
        {/* The refusal itself, as a refused request is said everywhere else. */}
        {why === 'refused' && ctl.state.closeError !== null && <ErrorGuide error={ctl.state.closeError} testId="conn-close-answer" />}
      </div>
    );
  });

  const docTitle = (doc: Doc): { icon: IconName; name: string; where: string[] } => {
    if (doc.kind === 'connections') return { icon: 'plug', name: t('conn.title'), where: [] };
    if (doc.kind === 'activity') return { icon: 'activity', name: t('activity.title'), where: [identityOf(doc.connId)?.name ?? ''] };
    if (doc.kind === 'sql') return { icon: 'sql', name: t('doc.sql', { n: doc.n }), where: doc.place.length > 0 ? doc.place : [identityOf(doc.connId)?.name ?? ''] };
    if (doc.kind === 'design') return { icon: 'edit', name: doc.fresh ? t('design.new_table') : doc.ref.name, where: doc.ref.path };
    if (doc.kind === 'jobs') return { icon: 'jobs', name: t('jobs.title'), where: [] };
    if (doc.kind === 'transfer') return { icon: doc.what, name: t(doc.what === 'export' ? 'doc.export' : 'doc.import'), where: doc.path };
    return { icon: kindIcon(doc.ref.kind), name: doc.ref.name, where: doc.ref.path };
  };

  const ctlOf = (connId: string) => ctls.current.get(connId);
  const activeLimits = activeDoc?.kind === 'object'
    ? t('status.limits.read', { rows: numberText(PAGE_SIZE, lang), seconds: READ_SECONDS })
    : activeDoc?.kind === 'sql'
      ? t('status.limits.sql', { rows: numberText(CONSOLE_ROWS, lang), seconds: CONSOLE_SECONDS })
      : null;

  const topActions = (
    <div className="group">
      {!panelWay && (
        <button type="button" className="btn btn-icon" onClick={() => open({ kind: 'connections' })} title={t('conn.title')} aria-label={t('conn.title')} data-testid="open-connections">
          <Icon name="plug" />
          <span className="tl">{t('conn.title')}</span>
        </button>
      )}
      {currentOpened && has(currentOpened.features, FEATURE.sqlRun) && (
        <button type="button" className="btn btn-icon" onClick={newConsole} title={t('doc.new_sql')} aria-label={t('doc.new_sql')} data-testid="new-sql">
          <Icon name="sqlnew" />
          <span className="tl">{t('doc.new_sql')}</span>
        </button>
      )}
      {!panelWay && forms?.offered === true && (
        <button type="button" className="btn btn-icon" onClick={() => open({ kind: 'jobs' })} title={t('jobs.title')} aria-label={t('jobs.title')} data-testid="open-jobs">
          <Icon name="jobs" />
          <span className="tl">{t('jobs.short')}</span>
        </button>
      )}
      {currentOpened && currentConnId && has(currentOpened.features, FEATURE.activityList) && (
        <button type="button" className="btn btn-icon" onClick={() => open({ kind: 'activity', connId: currentConnId })} title={t('activity.title')} aria-label={t('activity.title')} data-testid="open-activity">
          <Icon name="activity" />
          <span className="tl">{t('activity.title')}</span>
        </button>
      )}
    </div>
  );

  const noteShown = note && (
    <div className={`note ok strip${note.where === 'side' ? ' side-note' : ''}`} data-testid="conn-note" data-where={note.where}>
      <Icon name="ok" size="s" />
      <p role="status">
        <Say k={note.key} data={{ name: note.name }} />
      </p>
      <button type="button" className="btn btn-icon" onClick={() => setNote(null)} aria-label={t('note.dismiss')} title={t('note.dismiss')} data-testid="conn-note-close">
        <Icon name="x" size="s" />
      </button>
    </div>
  );

  const droppedNote = dropped !== null && (
    <div className="note ok strip side-note" data-testid="design-dropped-note">
      <Icon name="ok" size="s" />
      <p role="status">
        <Say k="design.dropped" data={{ name: dropped }} />
      </p>
      <button type="button" className="btn btn-icon" onClick={() => setDropped(null)} aria-label={t('note.dismiss')} title={t('note.dismiss')} data-testid="design-dropped-close">
        <Icon name="x" size="s" />
      </button>
    </div>
  );

  const currentIdentity = currentConnId ? identityOf(currentConnId) : null;
  const currentMark = currentIdentity ? engineMark(drivers, currentIdentity.driver) : null;

  return (
    <div className={`app sw-${side}`}>
      <TopBar
        product={product}
        version={version}
        look={look}
        onSettings={onSettings}
        actions={topActions}
        onSignOut={onSignOut}
        back={panel ? <PanelBack /> : undefined}
      />

      <aside className="side" aria-label={t('tree.label')} hidden={unreachable}>
        <Explorer
          client={client}
          drivers={drivers}
          conns={conns}
          connections={treeConns}
          ctlOf={ctlOf}
          versions={versions}
          onOpen={openConnection}
          onClose={closeConnection}
          onEdit={panelWay ? undefined : editConnection}
          onAdd={panelWay ? undefined : () => setForm({ kind: 'new' })}
          onReloadList={() => void loadList()}
          onOpenObject={openObject}
          onPicked={setPicked}
          shownRef={activeDoc?.kind === 'object' ? { connId: activeDoc.connId, ref: activeDoc.ref } : null}
          note={
            <>
              {note?.where === 'side' ? noteShown : null}
              {droppedNote}
            </>
          }
          onTableAct={onTableAct}
          onTransfer={panelWay ? undefined : openTransfer}
          redescribe={redescribe}
        />
      </aside>
      <div
        className="splitter"
        role="separator"
        aria-orientation="vertical"
        aria-label={t('shell.splitter')}
        aria-valuemin={sideWidth(0)}
        aria-valuemax={sideWidth(SIDE_STEPS)}
        aria-valuenow={sideWidth(side)}
        tabIndex={0}
        hidden={unreachable}
        onPointerDown={onSplitDown}
        onPointerMove={onSplitMove}
        onPointerUp={() => (drag.current = null)}
        onKeyDown={onSplitKey}
        data-testid="splitter"
      />

      <div className="main">
        {/* The live region stays in place and its sentence stays still; the
            clock beside it is not announced at every tick. */}
        <div className={warnLeft !== null ? 'idle-warning' : 'idle-quiet'} data-testid={warnLeft !== null ? 'idle-warning' : undefined}>
          <Icon name="clock" />
          <p role="status" className="idle-sentence">
            {warnLeft === null ? '' : sentence.key === 'panel.life.warning' ? t(sentence.key, { minutes: sentence.minutes }) : t(sentence.key)}
          </p>
          {warnLeft !== null && (
            <p className="idle-left" data-testid="idle-left">
              {t('idle.left', { time: clockText(warnLeft / 1000) })}
            </p>
          )}
        </div>
        {notice}
        {closeNotices}
        {heldNotices}
        {unreachable && (
          <div className="cover" data-testid="not-answering">
            <Guidance tone="failed" title={t('gone.title')} why={t('gone.why')} next={t('gone.next')} />
          </div>
        )}
        <div className="docs-area" hidden={unreachable}>
          {docs.list.length > 0 && (
            <div className="docs" role="tablist" aria-label={t('doc.strip')} ref={stripRef} data-testid="docs">
              {docs.list.map((doc) => {
                const title = docTitle(doc);
                const on = doc.id === docs.active;
                const ident = doc.kind === 'connections' || doc.kind === 'jobs' ? null : identityOf(doc.connId);
                const mark = ident ? engineMark(drivers, ident.driver) : null;
                return (
                  <div key={doc.id} className={`doc${on ? ' on' : ''}`} data-testid="doc-tab" data-kind={doc.kind} data-name={title.name}>
                    <button
                      type="button"
                      role="tab"
                      className="doc-pick"
                      id={`tab-${doc.id}`}
                      aria-selected={on}
                      aria-controls={`pane-${doc.id}`}
                      tabIndex={on ? 0 : -1}
                      data-doc={doc.id}
                      onClick={() => setDocs((d) => showDoc(d, doc.id))}
                      onKeyDown={(e) => onStripKey(e, doc)}
                      title={plainMarked([ident?.name, ...title.where.filter((w) => w !== ident?.name), title.name].filter(Boolean).join(' › '))}
                    >
                      {mark && <EngineTag letters={mark.letters} tone={mark.tone} />}
                      <Icon name={title.icon} />
                      <Shown text={title.name} oneLine className="doc-name" />
                      {title.where.some((w) => w !== '') && (
                        <span className="where">
                          <ScopeText scope={title.where} fallback="" />
                        </span>
                      )}
                    </button>
                    <button type="button" className="x" tabIndex={-1} onClick={() => closeDoc(doc)} aria-label={t('doc.close', { name: plainMarked(title.name) })} title={t('doc.close_hint')} data-testid="doc-close">
                      <Icon name="x" size="s" />
                    </button>
                  </div>
                );
              })}
            </div>
          )}
          <main id="main" className="doc-area" tabIndex={-1}>
            {docs.list.length === 0 && panel && <PanelStart product={product} version={version} drivers={drivers} conns={conns} idleLimit={idleLimit} databases={panel.databases} ctlOf={ctlOf} />}
            {docs.list.length === 0 && !panel && (
              <StartPage
                product={product}
                version={version}
                drivers={drivers}
                conns={conns}
                idleLimit={idleLimit}
                onAdd={() => setForm({ kind: 'new' })}
                onManage={() => open({ kind: 'connections' })}
                onOpen={openConnection}
                ctlOf={ctlOf}
              />
            )}
            {docs.list.map((doc) => {
              const on = doc.id === docs.active;
              const ctl = doc.kind === 'connections' || doc.kind === 'jobs' ? null : ctlOf(doc.connId);
              const phase = ctl?.state.phase;
              // A tab of a job stands on the job alone, whatever its connection's state.
              const standsAlone = doc.kind === 'transfer' && doc.job !== null;
              // The open phase the document stands on. A close under way keeps
              // it (lib/openConn.ts, closing): the document stays mounted with
              // what the person did in it, hidden behind the close's progress
              // (nothing in it can be used then), and a close that did not
              // close shows it again as it was, without reading it again: read
              // as new, it would sign in again and open on the program a
              // connection whose close may have gone through. Only a close
              // known done takes it away (reallyClose, connClosedLater).
              const live = phase?.kind === 'open' ? phase : phase?.kind === 'closing' && phase.was.kind === 'open' ? phase.was : null;
              const away = !standsAlone && ctl && phase && phase.kind !== 'open' ? (
                <div className="doc-away">
                  <ConnProblem ctl={ctl} driverOf={driverOf} prefix="doc" onEdit={panelWay ? undefined : editConnection} onDismiss={() => void reallyClose(ctl.id)} />
                </div>
              ) : null;
              const covered = away !== null;
              return (
                <section key={doc.id} id={`pane-${doc.id}`} role="tabpanel" aria-labelledby={`tab-${doc.id}`} className="doc-pane" hidden={!on} data-testid="doc" data-kind={doc.kind}>
                  {doc.kind === 'connections' && !panelWay && (
                    <Connections client={client} drivers={drivers} conns={conns} onReload={() => loadList()} onAdd={() => setForm({ kind: 'new' })} onEdit={editConnection} onOpen={openConnection} onDeleted={(name) => setNote({ key: 'conn.deleted', name, where: 'connections' })} ctlOf={ctlOf} active={on} note={note?.where === 'connections' ? noteShown : null} />
                  )}
                  {away}
                  {ctl && live && doc.kind === 'object' && (
                    <div hidden={covered} className="doc-fill" data-testid="doc-kept">
                      <ObjectDoc
                        key={`${doc.id}:${rounds[doc.id] ?? 0}`}
                        work={ctl.work}
                        connId={doc.connId}
                        identity={ctl.state.identity}
                        relation={doc.ref}
                        features={live.opened.features}
                        driver={driverOf(ctl.state.identity)}
                        active={on}
                        ask={askFor(doc)}
                        onOpen={(ref) => openObject(doc.connId, ref)}
                      />
                    </div>
                  )}
                  {doc.kind === 'sql' && ctl && sessions.current.get(doc.id) && (
                    <div hidden={away !== null} className="doc-fill">
                      <SqlConsole session={sessions.current.get(doc.id)!} place={doc.place} connection={ctl.state.identity} drivers={drivers} />
                    </div>
                  )}
                  {ctl && live && doc.kind === 'activity' && (
                    <div hidden={covered} className="doc-fill" data-testid="doc-kept">
                      <Activity client={ctl.work} connId={doc.connId} active={on} />
                    </div>
                  )}
                  {ctl && live && doc.kind === 'design' && (
                    <div hidden={covered} className="doc-fill" data-testid="doc-kept">
                      <Designer
                        key={doc.id}
                        work={ctl.work}
                        connId={doc.connId}
                        connName={ctl.state.identity.name}
                        doc={doc}
                        features={live.opened.features}
                        active={on}
                        outside={rounds[doc.id] ?? 0}
                        onRun={(id, was, result) => onTableRun(doc.connId, was, result, id)}
                      />
                    </div>
                  )}
                  {(!away || live) && doc.kind === 'transfer' && !panelWay && (
                    <div hidden={covered} className="doc-fill">
                      <Transfer
                        key={doc.id}
                        doc={doc}
                        client={client}
                        work={ctl && live ? ctl.work : null}
                        connName={identityOf(doc.connId)?.name ?? ''}
                        driver={driverOf(identityOf(doc.connId))}
                        forms={forms}
                        formsProblem={formsProblem}
                        onRetryForms={() => void loadForms()}
                        store={jobStore}
                        active={on}
                        onHold={(job) => setDocs((d) => holdJob(d, doc.id, job))}
                        onJobs={() => open({ kind: 'jobs' })}
                      />
                    </div>
                  )}
                  {doc.kind === 'jobs' && !panelWay && <Jobs client={client} store={jobStore} forms={forms} conns={conns.list} active={on} onOpen={openJob} />}
                </section>
              );
            })}
          </main>
        </div>
      </div>

      <footer className="status" data-testid="status">
        {currentIdentity && currentMark ? (
          <span className="cell" data-testid="status-conn">
            <span className={`dot${currentPhase?.kind === 'open' ? '' : ' off'}`} aria-hidden="true" />
            <EngineTag letters={currentMark.letters} tone={currentMark.tone} />
            <Shown text={currentIdentity.name} oneLine className="name strong" />
            {/* Where it points, read aloud with the name; the screen shows it in the tree and the Connections document. */}
            <span className="sr-only" data-testid="ws-identity">
              <ConnectionIdentity connection={currentIdentity} driver={driverOf(currentIdentity)} />
            </span>
          </span>
        ) : (
          <span className="cell">
            <span className={`dot${openCount > 0 ? '' : ' off'}`} aria-hidden="true" />
            {openCount > 0 ? t('status.open_n', { n: openCount }) : t('status.none_open')}
          </span>
        )}
        {panelUser && (
          <span className="cell" data-testid="status-panel-user">
            <span className="muted">{t('status.panel_user')}</span>
            <Shown text={panelUser} oneLine className="strong" />
          </span>
        )}
        {currentOpened && (
          <span className="cell" data-testid="server">
            <span>
              <Say k="ws.server" data={{ product: currentOpened.server.product, version: currentOpened.server.version, user: currentOpened.server.user }} />
            </span>
          </span>
        )}
        <span className="grow" />
        {activeLimits && (
          <span className="cell r" data-testid="status-limits">
            <Icon name="clock" size="s" />
            {activeLimits}
          </span>
        )}
        {idleLimit !== null && (
          <span className="cell r" data-testid="status-idle">
            {t('status.idle', { minutes: idleLimit })}
          </span>
        )}
      </footer>

      {ask?.kind === 'close-doc' && (
        <ConfirmDialog
          title={t('doc.close_confirm.title')}
          confirmLabel={t('doc.close_confirm.yes')}
          danger
          onConfirm={() => {
            void askCloseDoc(ask.doc.id);
            setAsk(null);
          }}
          onCancel={() => setAsk(null)}
          describedBy="doc-close-lead"
          testId="doc-close-confirm"
        >
          <p id="doc-close-lead">{ask.running ? t('doc.close_confirm.running') : t('doc.close_confirm.tx')}</p>
        </ConfirmDialog>
      )}
      {ask?.kind === 'close-conn' && (() => {
        const identity = identityOf(ask.connId);
        return (
          <ConfirmDialog
            title={t('ws.close_confirm.title')}
            confirmLabel={t('ws.close_confirm.yes')}
            danger
            busy={closing}
            onConfirm={() => {
              setClosing(true);
              void reallyClose(ask.connId).finally(() => {
                setClosing(false);
                setAsk(null);
              });
            }}
            onCancel={() => setAsk(null)}
            describedBy="ws-close-which ws-close-lead"
          >
            {identity && (
              <p data-testid="ws-close-which" id="ws-close-which">
                <Shown text={identity.name} className="name" /> · <ConnectionIdentity connection={identity} driver={driverOf(identity)} />
              </p>
            )}
            <p id="ws-close-lead">{ask.running ? t('ws.close_confirm.running') : t('ws.close_confirm.tx')}</p>
            {ask.scope && (
              <p className="muted">
                <ScopeText scope={ask.scope} fallback={t(noPlaceKey(identity ? homeOf(driverOf(identity), identity) : null))} />
              </p>
            )}
          </ConfirmDialog>
        );
      })()}
      {tableAct && ctlOf(tableAct.connId) && (
        <TableActHost
          key={tableAct.n}
          act={tableAct}
          client={ctlOf(tableAct.connId)!.work}
          onDone={(connId, was, result) => {
            setTableAct(withoutWindow(actN));
            onTableRun(connId, was, result, null);
          }}
          onClose={() => setTableAct(withoutWindow(actN))}
          onUnanswered={bumpVersion}
        />
      )}
      {form && !panelWay && (
        <ConnectionDialog
          key={form.kind === 'edit' ? `${form.connection.id} ${form.round}` : 'new'}
          client={client}
          drivers={drivers}
          stored={form.kind === 'edit' ? form.connection : undefined}
          onDone={(saved) => onSaved(saved, form.kind === 'edit' ? form.connection : null)}
          onReloaded={(fresh) => {
            void loadList(true);
            setForm(fresh && form.kind === 'edit' ? { kind: 'edit', connection: fresh, round: form.round + 1 } : null);
          }}
        />
      )}
    </div>
  );
}

