import { useCallback, useEffect, useMemo, useRef, useState, useSyncExternalStore } from 'react';
import { flushSync } from 'react-dom';

import { I18nProvider } from '../i18n/context.tsx';
import { translate } from '../i18n/i18n.ts';
import { ApiError, Client, NO_ANSWER, PANEL_IN_FLIGHT } from '../lib/api.ts';
import { DOOR_BACK, DOOR_ENDED, doorSentence, goToDoorPage, heldAfter, heldBy, heldForm, readDoor, type DoorReading, type Held } from '../lib/door.ts';
import { endReason, readClock, readPanelUser, type DoorClockAnswer, type PanelEndReason } from '../lib/doorClock.ts';
import type { EndReason } from '../lib/idle.ts';
import { doorQuestion, programQuestion, Reach } from '../lib/reach.ts';
import {
  applyLook,
  chooseDensity,
  chooseLang,
  chooseLook,
  followOtherWindows,
  followDevice,
  langChosen,
  signinLang,
  storedDensity,
  storedLang,
  storedLookChoice,
  type Density,
  type Lang,
  type LookChoice,
} from '../lib/look.ts';
import { decideWay, firstAddress, readPanel, type PanelLive, type Way } from '../lib/way.ts';
import { dropKey, END_ROUTE, hasKey, hasStart, panelWayDecided, setKey, startAnswered, startHeaders } from '../lib/windowKey.ts';
import type { Driver, State } from '../lib/wire.ts';
import { PanelEnd, PanelProblem, type PanelProblemKind } from '../screens/PanelOut.tsx';
import { SignIn, WrongPasswordsNote, type EndNote } from '../screens/SignIn.tsx';
import type { WrongPasswords } from '../lib/wrongPasswords.ts';
import { browserTimers, forgetPresence, sessionStore } from '../lib/watch.ts';
import { CoveredContext } from '../ui/Dialog.tsx';
import { Busy, DoorAside, ErrorGuide, Guidance } from '../ui/Guidance.tsx';
import { PanelInfo } from '../ui/panelInfo.ts';
import { Shown } from '../ui/Shown.tsx';
import { installCopy } from '../ui/copy.ts';
import { clockRead, useDoorClock } from './doorWatch.ts';
import { useSessionWatch } from './session.ts';
import { Settings, type Prefs } from './Settings.tsx';
import { ReachNotice } from './ReachNotice.tsx';
import { Shell } from './Shell.tsx';
import { TopBar } from './TopBar.tsx';

// The page. Its way is learnt from its first answer (lib/way.ts) and kept for
// the page's whole life: a page that began one way never turns into the other.
//
//   - Stand-alone: setup, sign-in, the workspace, sign-out, as it always was.
//   - The panel way (a start code in the address, traded for the window's key
//     by the first request, POST /.celikpanel/start, and the door's mark on
//     its answer): the workspace at once, its one connection opening by
//     itself, the panel user the door names beside it. The time left is the
//     door's (app/doorWatch.ts). A marked refusal leaves for the door's page;
//     a marked 429, or a marked 503 with Retry-After, is said in place with
//     the door's sentence and Try again, and the page stays (lib/door.ts).
//     The way back to the panel ends the window at the door first. Only a
//     marked answer decides that a window is over: the program's own 401
//     (unmarked) is its problem, said in place with its fix, and nothing
//     leaves or ends; the door's state is read once, and a marked refusal
//     there is followed. So is an answer of the program that it no longer
//     holds this window's sign-in or its connection (a state without the
//     panel's sign-in, the connection said deleted or changed, a list without
//     it): the door's state is read once and a marked refusal followed;
//     otherwise the program's problem is said with its fix and the way back
//     (screens/PanelOut.tsx, PanelProblem), the workspace and its data are
//     taken off the screen, and nothing ends the window but the way back, if
//     the person takes it, or the page going away. The end the page counts
//     itself (the door's clock at zero) shows the screens' own end page
//     (screens/PanelOut.tsx), the window is ended at the door, and
//     everything the page held of the sign-in is dropped: nothing turns it
//     back into the workspace, and a late answer changes nothing. Nothing
//     goes to session storage, and local storage holds only the look, the
//     language and the density.
//   - Behind a door with no window (no start code, and a marked first answer;
//     a reload, an address typed in): the door's page.

/** How long the way back waits for the door's end. */
const BACK_WAIT_MS = 3_000;

type Phase = 'loading' | 'no_answer' | 'setup' | 'signin' | 'app' | 'panel_end' | 'panel_problem' | 'door_hold' | 'leaving';

export function App() {
  const client = useMemo(() => new Client(), []);
  /**
   * The page while its requests get no answer (lib/reach.ts): one notice,
   * reads wait, nothing else is sent. Its question is asked by askRef, which
   * the way decides; the screens use the gated client.
   */
  const askRef = useRef<() => Promise<boolean>>(async () => false);
  const reach = useMemo(() => new Reach(client, { timers: browserTimers(), ask: () => askRef.current() }), [client]);
  const screens = useMemo(() => reach.client(client), [reach, client]);
  const gate = useCallback((c: Client) => reach.client(c), [reach]);
  const reachView = useSyncExternalStore(reach.subscribe, () => reach.state);
  const [lang, setLang] = useState<Lang>(storedLang);
  const [look, setLook] = useState<LookChoice>(storedLookChoice);
  const [density, setDensity] = useState<Density>(storedDensity);
  const [settingsOpen, setSettingsOpen] = useState(false);
  const [state, setState] = useState<State | null>(null);
  const [phase, setPhaseState] = useState<Phase>('loading');
  const phaseRef = useRef<Phase>('loading');
  const setPhase = useCallback((p: Phase) => {
    phaseRef.current = p;
    setPhaseState(p);
  }, []);
  const [endNote, setEndNote] = useState<EndNote | null>(null);
  /** Stand-alone: the wrong passwords the last sign-in's answer counted, said once until closed. */
  const [wrongNote, setWrongNote] = useState<WrongPasswords | null>(null);
  const [drivers, setDrivers] = useState<Driver[] | null>(null);
  const [driverTexts, setDriverTexts] = useState<Record<string, string>>({});
  const [setupError, setSetupError] = useState<unknown>(null);
  /** The panel way's start: the program's own refusal of its state, said in place of "no answer". */
  const [startError, setStartError] = useState<ApiError | null>(null);
  /** Counts the readings of the drivers asked again with Try again. */
  const [driversAsked, setDriversAsked] = useState(0);
  /** The way, fixed by the first answer; null before it. */
  const [way, setWay] = useState<Way | null>(null);
  const wayRef = useRef<Way | null>(null);
  /** The panel way's sign-in, as the program's state answer gives it. */
  const [panel, setPanel] = useState<PanelLive | null>(null);
  const signinLangRef = useRef<Lang | null>(null);
  /** The door's first clock answer, which starts the page's count. */
  const [doorFirst, setDoorFirst] = useState<DoorClockAnswer | null>(null);
  const [panelEnd, setPanelEnd] = useState<{ reason: PanelEndReason; minutes: number | null }>({ reason: 'ended', minutes: null });
  /** What the program's unmarked answer said it no longer holds, in the panel way. */
  const [problem, setProblem] = useState<PanelProblemKind>('connection');
  /**
   * The panel cannot pass requests on right now (a marked 429, or 503 with
   * Retry-After): said in place, with the door's sentence, until Try again
   * finds the door passing, or a request sent after it passes the door
   * (lib/door.ts, heldAfter). In its second form once a hold left an
   * outcome not known: a request that may change something, which the door
   * did not say it kept back (lib/door.ts, heldForm).
   */
  const [held, setHeld] = useState<Held | null>(null);
  /** The panel user the door names for this window (its state object's panel_user). */
  const [panelUser, setPanelUser] = useState<string | null>(null);
  const leaving = useRef(false);
  /** The sign-in began in this page, not before a reload. */
  const freshRef = useRef(false);
  /** After setup or sign-in, the focus goes to the workspace once it shows. */
  const focusPending = useRef(false);
  /** The program did not answer two state readings in a row: what the page shows is covered. */
  const [unreachable, setUnreachable] = useState(false);
  /** Counts sign-ins: the workspace starts empty after each. */
  const [round, setRound] = useState(0);

  useEffect(() => followDevice(), []);
  useEffect(
    () =>
      followOtherWindows(() => {
        setLang(wayRef.current === 'panel' ? signinLang(signinLangRef.current) : storedLang());
        setLook(storedLookChoice());
        setDensity(storedDensity());
      }),
    [],
  );
  useEffect(() => installCopy(document), []);
  useEffect(() => {
    document.title = translate(lang, 'app.title');
  }, [lang]);

  /** A marked refusal: the window is over; the page leaves for the door's page, once. */
  const leave = useCallback(
    (to: string) => {
      if (leaving.current) return;
      leaving.current = true;
      client.close();
      dropKey();
      setPhase('leaving');
      goToDoorPage(to);
    },
    [client, setPhase],
  );

  /**
   * The way back to the panel: the window ends at the door (its end route,
   * the key in its header), then the page goes to the door's way back. When
   * the door does not confirm, the key is kept for the end beacon the page
   * sends as it goes (src/boot.ts).
   */
  const backToPanel = useCallback(async () => {
    if (leaving.current) return;
    leaving.current = true;
    setPhase('leaving');
    // The door is waited for a few seconds at most: the page goes either way.
    const ended = await Promise.race([
      client.raw('POST', END_ROUTE, { noBody: true, keepalive: true }),
      new Promise<null>((resolve) => window.setTimeout(() => resolve(null), BACK_WAIT_MS)),
    ]);
    if (ended?.status === 204) dropKey();
    client.close();
    goToDoorPage(DOOR_BACK);
  }, [client, setPhase]);

  /** The door's reading of a marked answer to a request of the screens. */
  const onDoor = useCallback(
    (r: DoorReading) => {
      if (r.kind === 'leave') leave(r.to);
    },
    [leave],
  );
  useEffect(() => client.onDoor(onDoor), [client, onDoor]);
  // Every answer to a request of the screens: a hold says it, and a request
  // the door passes on after it takes it away again.
  useEffect(() => client.onAnswer((r, sent, sentSoFar, changes) => setHeld((h) => heldAfter(h, r, sent, sentSoFar, changes))), [client]);

  /** The panel way's sign-in is over for this page: its own end page; everything held of it goes. */
  const endPanel = useCallback(
    (reason: PanelEndReason, minutes: number | null) => {
      if (phaseRef.current === 'panel_end' || leaving.current) return;
      // The window is over for this page: it is ended at the door too (the
      // request goes before the client closes), and the key goes.
      void client.raw('POST', END_ROUTE, { noBody: true, keepalive: true, evenClosed: true });
      client.close();
      dropKey();
      signinLangRef.current = null;
      setPanel(null);
      setPanelUser(null);
      setDoorFirst(null);
      setDrivers(null);
      setDriverTexts({});
      setSetupError(null);
      setHeld(null);
      setSettingsOpen(false);
      setPanelEnd({ reason, minutes });
      setPhase('panel_end');
    },
    [client, setPhase],
  );

  /**
   * The program's own answer (unmarked) says it no longer holds this
   * window's sign-in or its connection. Only a marked answer decides that a
   * window is over: the workspace and its data leave the screen at once, the
   * door's state is read once and a marked refusal there is followed (the
   * page leaves for the door's page); otherwise the program's problem is said
   * with its fix and the way back. Nothing is sent to end the window here:
   * the way back ends it when the person takes it, and the end beacon when
   * the page goes away.
   */
  const panelProblem = useCallback(
    async (kind: PanelProblemKind) => {
      if (leaving.current || phaseRef.current === 'panel_end' || phaseRef.current === 'panel_problem') return;
      setProblem(kind);
      setDrivers(null);
      setDriverTexts({});
      setSetupError(null);
      setHeld(null);
      setSettingsOpen(false);
      setPhase('panel_problem');
      clockRead(await client.raw('GET', '/.celikpanel/state'), leave);
    },
    [client, leave, setPhase],
  );

  /** The stand-alone way's start, as it always was. */
  const loadStandalone = useCallback(async () => {
    setPhase('loading');
    try {
      const s = await client.get<State>('/api/v1/state');
      setState(s);
      setPhase(s.setup_required ? 'setup' : s.signed_in ? 'app' : 'signin');
      if (!s.signed_in) client.forgetKey();
    } catch {
      if (!leaving.current) setPhase('no_answer');
    }
  }, [client, setPhase]);

  /** The panel way's start, after the door's state: the program's state, then the workspace at once. */
  const loadPanel = useCallback(
    async (clock: DoorClockAnswer) => {
      let s: State;
      try {
        s = await client.get<State>('/api/v1/state');
      } catch (err) {
        if (leaving.current) return;
        // Only a marked answer ends a window in the panel way: the program's
        // own 401 is its problem, said in place with Try again, which asks
        // the door's state first (begin): a marked refusal there leaves.
        setStartError(err instanceof ApiError && err.status !== 0 ? err : null);
        setPhase('no_answer');
        return;
      }
      setStartError(null);
      const live = readPanel(s);
      if (!live) {
        await panelProblem('signin');
        return;
      }
      signinLangRef.current = live.language;
      focusPending.current = true;
      // The sign-in's language is known from this answer on: the html
      // element's language and the screen change together, in this same task,
      // so that no frame shows the browser's language once the page knows
      // the sign-in's (flushSync: the render is not left for a later task).
      flushSync(() => {
        setState(s);
        setLang(signinLang(live.language));
        setPanel(live);
        setDoorFirst(clock);
        setRound((n) => n + 1);
        setPhase('app');
      });
    },
    [client, panelProblem, setPhase],
  );

  /** The first answer decides the way (lib/way.ts); Try again asks again in the way decided. */
  const begin = useCallback(async () => {
    if (leaving.current || phaseRef.current === 'panel_end') return;
    if (wayRef.current === 'standalone') {
      await loadStandalone();
      return;
    }
    if (wayRef.current !== 'panel' && !hasStart()) {
      // GET /api/v1/state, as today; a marked answer is the door's with no
      // window (a reload, an address typed in), and leaves for its page (the
      // client's door reading, onDoor).
      wayRef.current = 'standalone';
      setWay('standalone');
      await loadStandalone();
      return;
    }
    setPhase('loading');
    // The start code, once: the first request, before any other. A page of
    // the panel way that holds neither a code nor a key has no window left.
    let first;
    if (hasStart()) first = await client.raw('POST', firstAddress(true), { headers: startHeaders(), noBody: true });
    else if (hasKey()) first = await client.raw('GET', '/.celikpanel/state');
    else {
      leave(DOOR_ENDED);
      return;
    }
    const d = decideWay(true, first.status === 0 ? 'none' : first.marked ? 'marked' : 'unmarked');
    if (d.way === 'undecided') {
      setPhase('no_answer');
      return;
    }
    if (d.way === 'standalone') {
      dropKey();
      wayRef.current = 'standalone';
      setWay('standalone');
      await loadStandalone();
      return;
    }
    if (d.way === 'no_window') {
      leave(DOOR_ENDED);
      return;
    }
    if (wayRef.current !== 'panel') {
      wayRef.current = 'panel';
      setWay('panel');
      panelWayDecided();
      // Nothing an earlier run of the stand-alone way on this origin kept in
      // this tab's session storage is used or left here.
      client.memoryOnly();
      client.inFlightLimit(PANEL_IN_FLIGHT);
      forgetPresence(sessionStore());
    }
    const r = readDoor(first.status, first.marked, first.retryAfter, first.data);
    // A passing answer keeps the start code for Try again; any other answer
    // of the door's spends it.
    startAnswered(r.kind === 'hold');
    if (r.kind === 'hold') {
      // The start's own hold: the door's route, nothing is passed on to the program.
      setHeld(heldBy(null, r.words, 'no', client.sent()));
      setPhase('door_hold');
      return;
    }
    if (r.kind === 'leave') {
      leave(r.to);
      return;
    }
    if (!hasKey() && !setKey((first.data as { window?: unknown } | null)?.window)) {
      leave(DOOR_ENDED);
      return;
    }
    const clock = readClock(first.data);
    if (!clock) {
      setPhase('no_answer');
      return;
    }
    setPanelUser(readPanelUser(first.data));
    setHeld(null);
    await loadPanel(clock);
  }, [client, leave, loadPanel, loadStandalone, setPhase]);

  useEffect(() => {
    void begin();
  }, [begin]);

  // The page's question whether anything answers, in its way; neither
  // extends a sign-in (lib/reach.ts).
  askRef.current =
    way === 'panel'
      ? doorQuestion(client, { leave, hold: (words) => setHeld((h) => heldBy(h, words, 'no', client.sent())) })
      : programQuestion(client, browserTimers());

  // Heard only while the signed-in screens show: it asks nothing before or after.
  useEffect(() => {
    if (phase !== 'app') return;
    reach.start();
    return () => reach.stop();
  }, [phase, reach]);

  // The drivers and their texts in the chosen language, once signed in. Read
  // again (another language) while the workspace shows, they go through the
  // gate: they wait while the page gets no answer, and the workspace stays.
  const driversRef = useRef<Driver[] | null>(null);
  driversRef.current = drivers;
  useEffect(() => {
    if (phase !== 'app') return;
    let gone = false;
    setSetupError(null);
    const via = driversRef.current !== null ? screens : client;
    Promise.all([via.get<Driver[]>('/api/v1/drivers'), via.get<Record<string, string>>(`/api/v1/texts/${lang}`)])
      .then(([d, texts]) => {
        if (gone) return;
        setDrivers(d);
        setDriverTexts(texts);
      })
      .catch((err: unknown) => {
        // Stand-alone, the sign-in watch ends the screens on a 401; in the
        // panel way the program's own 401 is said here, in place.
        if (gone || (err instanceof DOMException && err.name === 'AbortError')) return;
        if (wayRef.current === 'panel' || !(err instanceof ApiError && err.code === 'sign_in_required')) setSetupError(err);
      });
    return () => {
      gone = true;
    };
  }, [phase, lang, client, screens, driversAsked]);

  // The stand-alone way's watch over its sign-in (app/session.ts).
  const onEnded = useCallback(
    (reason: EndReason, minutes: number | null) => {
      setEndNote({ kind: reason, minutes });
      setWrongNote(null);
      setUnreachable(false);
      setPhase('signin');
    },
    [setPhase],
  );
  const standalone = useSessionWatch(client, phase === 'app' && way === 'standalone', () => freshRef.current, onEnded, setUnreachable);

  // The panel way's: the door's clock (app/doorWatch.ts), and the program's
  // own end (an unmarked 401).
  const door = useDoorClock(client, phase === 'app' && way === 'panel' ? doorFirst : null, leave, (cause, minutes) => endPanel(endReason(cause), minutes));
  /**
   * An unmarked 401 of the program. In the panel way only a marked answer
   * decides that a window is over (the panel's door as built): the 401 is the
   * program's own problem, said in place by what asked (its error, with its
   * fix), and nothing leaves or ends. The door may have ended the window an
   * instant before, so its state is read once: a marked refusal there is
   * followed (the page leaves for the door's page).
   */
  const confirming = useRef(false);
  const programEnded = useCallback(async () => {
    if (confirming.current || leaving.current || phaseRef.current === 'panel_end') return;
    confirming.current = true;
    try {
      clockRead(await client.raw('GET', '/.celikpanel/state'), leave);
    } finally {
      confirming.current = false;
    }
  }, [client, leave]);
  useEffect(() => {
    if (phase !== 'app' || way !== 'panel') return;
    return client.onSignInEnded(() => void programEnded());
  }, [phase, way, client, programEnded]);

  /**
   * Try again (Ask the panel again, in the notice's second form), while the
   * panel cannot pass requests on: the door's state is read; a fine answer
   * takes the notice away. Nothing of the screens is sent again.
   */
  const retryHeld = async () => {
    const a = await client.raw('GET', '/.celikpanel/state');
    const r = readDoor(a.status, a.marked, a.retryAfter, a.data);
    if (r.kind === 'leave') leave(r.to);
    else if (r.kind === 'door') setHeld(null);
    // A read of the door's own state passes nothing on to the program.
    else if (r.kind === 'hold') setHeld((h) => heldBy(h, r.words, 'no', client.sent()));
  };

  // The focus never stays on the page's body after setup or sign-in: it goes
  // to the start page's heading, or the workspace's first control.
  useEffect(() => {
    if (!focusPending.current || phase !== 'app' || drivers === null) return;
    const main = document.getElementById('main');
    const target = main?.querySelector<HTMLElement>('h1') ?? main?.querySelector<HTMLElement>('button, input, select, textarea, a[href]');
    if (!target) return;
    focusPending.current = false;
    if (target.tagName === 'H1' && !target.hasAttribute('tabindex')) target.setAttribute('tabindex', '-1');
    target.focus();
  }, [phase, drivers]);

  const signedIn = (wrong: WrongPasswords | null) => {
    freshRef.current = true;
    focusPending.current = true;
    setEndNote(null);
    setWrongNote(wrong);
    setRound((n) => n + 1);
    setPhase('app');
  };

  const signOut = async () => {
    let done = true;
    try {
      await client.post('/api/v1/sign-out');
    } catch {
      // The page forgets its key either way; the screen says that the
      // program did not confirm it.
      done = false;
    }
    client.forgetKey();
    forgetPresence(sessionStore());
    setEndNote({ kind: done ? 'signed_out' : 'sign_out_failed', minutes: null });
    setWrongNote(null);
    setPhase('signin');
  };

  const saveSettings = (p: Prefs) => {
    // In the panel way the sign-in's language is shown until a language is
    // chosen here: Save keeps a language only when it was changed, or when
    // one was chosen before.
    if (wayRef.current !== 'panel' || p.lang !== lang || langChosen()) chooseLang(p.lang);
    setLang(p.lang);
    chooseLook(p.look);
    setLook(p.look);
    applyLook();
    chooseDensity(p.density);
    setDensity(p.density);
    setSettingsOpen(false);
  };

  const panelWay = way === 'panel';
  const panelConnections = panel?.connections ?? null;
  // The way back ends the window while it lives: in the workspace, and on
  // the program's problem page, where the window still lives at the door.
  const problemShown = phase === 'panel_problem';
  const panelInfo = useMemo(
    () => (panelWay && (panel || problemShown) ? { connections: panelConnections, back: () => void backToPanel() } : null),
    [panelWay, panel, problemShown, panelConnections, backToPanel],
  );
  const product = state?.product ?? 'CelikDBManager';
  const version = state?.version ?? '';
  const t = (key: Parameters<typeof translate>[1]) => translate(lang, key);
  const settings = settingsOpen && <Settings value={{ lang, look, density }} onSave={saveSettings} onCancel={() => setSettingsOpen(false)} />;
  const app = phase === 'app' && drivers !== null && setupError === null;
  // First form (no hold since the notice came up left an outcome not known,
  // and the start's own hold): the door's own sentence, as text, in the
  // page's language; the page's own words when the door gives none in it, or
  // when it said it passed its request on (a read or a plan: its sentence
  // speaks of a request that may have been done). Second form (a hold of a
  // request that may change something, which the door did not say it kept
  // back): the page's own words always, nothing is sent again by itself, and
  // the door's sentence beside them only when the latest hold was of such a
  // request and said it passed it on (lib/door.ts, heldForm). A first form
  // after a hold that said it passed its read or plan on takes the second
  // form's title (the panel cannot pass requests on right now: it did pass
  // this one) with the first form's next step and Try again.
  const heldShape = held !== null && phase !== 'door_hold' ? heldForm(held) : { form: 'first' as const, words: held?.words ?? null, passed: false };
  const heldWords = heldShape.form === 'first' ? doorSentence(heldShape.words, lang) : '';
  const heldNotice = (
    <Guidance
      tone="waiting"
      title={heldWords !== '' ? <Shown text={heldWords} /> : t(heldShape.form === 'second' || heldShape.passed ? 'door.hold.unsure.title' : 'door.hold.title')}
      next={heldWords !== '' ? undefined : t(heldShape.form === 'second' ? 'door.hold.unsure.next' : 'door.hold.next')}
      testId="door-hold"
      action={
        <button type="button" className="btn btn-primary" onClick={() => void (phase === 'door_hold' ? begin() : retryHeld())} data-testid="door-hold-retry">
          {t(heldShape.form === 'second' ? 'door.hold.ask_again' : 'action.try_again')}
        </button>
      }
    >
      {heldShape.form === 'second' && <DoorAside words={heldShape.aside} />}
    </Guidance>
  );

  return (
    <I18nProvider lang={lang} driverTexts={driverTexts} way={way ?? 'standalone'}>
      <CoveredContext.Provider value={phase === 'app' && unreachable}>
        <PanelInfo.Provider value={panelInfo}>
          <a className="skip" href="#main">
            {t('app.skip')}
          </a>
          {app ? (
            <Shell
              key={round}
              client={client}
              gate={gate}
              drivers={drivers}
              product={product}
              version={version}
              look={look}
              onSettings={() => setSettingsOpen(true)}
              onSignOut={panelWay ? undefined : () => void signOut()}
              warnLeft={panelWay ? door.warnLeft : standalone.warnLeft}
              warnLife={panelWay && door.warnKind === 'life' ? door.warnMinutes : null}
              idleLimit={panelWay ? door.minutes : standalone.limit}
              unreachable={!panelWay && unreachable}
              unreached={reachView.unreached}
              held={held !== null}
              panel={panelWay ? panel : null}
              panelUser={panelWay ? panelUser : null}
              onPanelEnded={() => void panelProblem('connection')}
              notice={
                <>
                  {reachView.unreached && !(unreachable && !panelWay) && <ReachNotice view={reachView} onTryAgain={() => void reach.askNow()} />}
                  {panelWay ? (
                    held ? <div className="door-hold">{heldNotice}</div> : undefined
                  ) : wrongNote ? (
                    <div className="sign-in-notice">
                      <WrongPasswordsNote wrong={wrongNote} onClose={() => setWrongNote(null)} />
                    </div>
                  ) : undefined}
                </>
              }
            />
          ) : (
            <div className="frame">
              <TopBar product={product} version={version} look={look} onSettings={() => setSettingsOpen(true)} onSignOut={phase === 'app' && !panelWay ? () => void signOut() : undefined} />
              <main id="main" className="frame-main" tabIndex={-1}>
                {(phase === 'loading' || (phase === 'app' && setupError === null && drivers === null)) && <Busy>{t('app.loading')}</Busy>}
                {phase === 'leaving' && <Busy testId="leaving">{t('door.leaving')}</Busy>}
                {phase === 'no_answer' && (
                  <div className="narrow">
                    <ErrorGuide
                      error={startError ?? new ApiError(0, { code: NO_ANSWER })}
                      testId="no-answer"
                      action={
                        <button type="button" className="btn btn-primary" onClick={() => void begin()} data-testid="no-answer-retry">
                          {t('action.try_again')}
                        </button>
                      }
                    />
                  </div>
                )}
                {phase === 'door_hold' && <div className="narrow">{heldNotice}</div>}
                {(phase === 'setup' || phase === 'signin') && <SignIn client={client} mode={phase} product={product} codeRequired={state?.setup_code_required !== false} endNote={endNote} onSignedIn={signedIn} />}
                {phase === 'panel_end' && <PanelEnd reason={panelEnd.reason} minutes={panelEnd.minutes} />}
                {phase === 'panel_problem' && <PanelProblem kind={problem} />}
                {phase === 'app' && setupError !== null && (
                  <div className="narrow">
                    <ErrorGuide
                      error={setupError}
                      action={
                        <button type="button" className="btn btn-primary" onClick={() => setDriversAsked((n) => n + 1)} data-testid="setup-try-again">
                          {t('action.try_again')}
                        </button>
                      }
                    />
                  </div>
                )}
              </main>
            </div>
          )}
          {settings}
        </PanelInfo.Provider>
      </CoveredContext.Provider>
    </I18nProvider>
  );
}
