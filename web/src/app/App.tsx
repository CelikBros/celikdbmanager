import { useCallback, useEffect, useMemo, useRef, useState } from 'react';

import { I18nProvider } from '../i18n/context.tsx';
import { clockText, translate, type TextKey } from '../i18n/i18n.ts';
import { ApiError, Client, NO_ANSWER } from '../lib/api.ts';
import type { EndReason } from '../lib/idle.ts';
import { applyLook, chooseLang, chooseLook, followDevice, storedLang, storedLookChoice, type Lang, type LookChoice } from '../lib/look.ts';
import type { Connection, Driver, State } from '../lib/wire.ts';
import { Connections } from '../screens/Connections.tsx';
import { SignIn, type EndNote } from '../screens/SignIn.tsx';
import { Workspace } from '../screens/Workspace.tsx';
import { forgetPresence, sessionStore } from '../lib/watch.ts';
import { CoveredContext } from '../ui/Dialog.tsx';
import { Busy, ErrorGuide, Guidance } from '../ui/Guidance.tsx';
import { Shown } from '../ui/Shown.tsx';
import { installCopy } from '../ui/copy.ts';
import { useSessionWatch } from './session.ts';

type Phase = 'loading' | 'no_answer' | 'setup' | 'signin' | 'app';

export function App() {
  const client = useMemo(() => new Client(), []);
  const [lang, setLang] = useState<Lang>(storedLang);
  const [look, setLook] = useState<LookChoice>(storedLookChoice);
  const [state, setState] = useState<State | null>(null);
  const [phase, setPhase] = useState<Phase>('loading');
  const [endNote, setEndNote] = useState<EndNote | null>(null);
  const [drivers, setDrivers] = useState<Driver[] | null>(null);
  const [driverTexts, setDriverTexts] = useState<Record<string, string>>({});
  const [setupError, setSetupError] = useState<unknown>(null);
  const [open, setOpen] = useState<Connection | null>(null);
  /** A connection to edit first when the list shows (its stored record no longer opens). */
  const [editFirst, setEditFirst] = useState<Connection | null>(null);
  /** The sign-in began in this page, not before a reload. */
  const freshRef = useRef(false);
  /** After setup or sign-in, the focus goes to the first screen's heading once it shows. */
  const focusPending = useRef(false);
  /** The program did not answer two state readings in a row: what the page shows is covered. */
  const [unreachable, setUnreachable] = useState(false);

  useEffect(() => followDevice(), []);
  useEffect(() => installCopy(document), []);
  useEffect(() => {
    document.title = translate(lang, 'app.title');
  }, [lang]);

  const loadState = useCallback(async () => {
    setPhase('loading');
    try {
      const s = await client.get<State>('/api/v1/state');
      setState(s);
      setPhase(s.setup_required ? 'setup' : s.signed_in ? 'app' : 'signin');
      if (!s.signed_in) client.forgetKey();
    } catch {
      setPhase('no_answer');
    }
  }, [client]);

  useEffect(() => {
    void loadState();
  }, [loadState]);

  // The drivers and their texts in the chosen language, once signed in.
  useEffect(() => {
    if (phase !== 'app') return;
    let gone = false;
    setSetupError(null);
    Promise.all([client.get<Driver[]>('/api/v1/drivers'), client.get<Record<string, string>>(`/api/v1/texts/${lang}`)])
      .then(([d, texts]) => {
        if (gone) return;
        setDrivers(d);
        setDriverTexts(texts);
      })
      .catch((err: unknown) => {
        if (!gone && !(err instanceof ApiError && err.code === 'sign_in_required')) setSetupError(err);
      });
    return () => {
      gone = true;
    };
  }, [phase, lang, client]);

  // The sign-in ended: whatever the page showed goes with it.
  const onEnded = useCallback((reason: EndReason, minutes: number | null) => {
    setOpen(null);
    setEditFirst(null);
    setEndNote({ kind: reason, minutes });
    setUnreachable(false);
    setPhase('signin');
  }, []);
  const { warnLeft } = useSessionWatch(client, phase === 'app', () => freshRef.current, onEnded, setUnreachable);

  // The focus never stays on the page's body after setup or sign-in: it goes
  // to the main heading of the screen that shows, or its first control.
  useEffect(() => {
    if (!focusPending.current || phase !== 'app' || drivers === null) return;
    const main = document.getElementById('main');
    const target = main?.querySelector<HTMLElement>('h1') ?? main?.querySelector<HTMLElement>('button, input, select, textarea, a[href]');
    if (!target) return;
    focusPending.current = false;
    if (target.tagName === 'H1' && !target.hasAttribute('tabindex')) target.setAttribute('tabindex', '-1');
    target.focus();
  }, [phase, drivers, open]);

  // Closing a connection removes the control that had the focus: the focus
  // goes to the heading of the list that shows instead, never to the body.
  const hadOpen = useRef(false);
  useEffect(() => {
    if (open !== null) {
      hadOpen.current = true;
      return;
    }
    if (!hadOpen.current || phase !== 'app') return;
    hadOpen.current = false;
    const active = document.activeElement;
    if (active && active !== document.body && active.isConnected) return;
    document.getElementById('main')?.querySelector<HTMLElement>('h1')?.focus();
  }, [open, phase]);

  const signedIn = () => {
    freshRef.current = true;
    focusPending.current = true;
    setEndNote(null);
    setOpen(null);
    setEditFirst(null);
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
    setOpen(null);
    setEditFirst(null);
    setEndNote({ kind: done ? 'signed_out' : 'sign_out_failed', minutes: null });
    setPhase('signin');
  };

  const t = (key: TextKey, vars?: Record<string, string | number>) => translate(lang, key, vars);
  const product = state?.product ?? 'CelikDBManager';

  return (
    <I18nProvider lang={lang} driverTexts={driverTexts}>
      <CoveredContext.Provider value={phase === 'app' && unreachable}>
      <a className="skip" href="#main">
        {t('app.skip')}
      </a>
      <header className="top">
        <div className="top-left">
          <span className="product">{product}</span>
          {phase === 'app' && open && (
            <span className="top-place">
              <span className="sep" aria-hidden="true">
                /
              </span>
              <span data-testid="open-name">
                <Shown text={open.name} oneLine className="name" />
              </span>
            </span>
          )}
        </div>
        <div className="top-right">
          <label className="switch">
            <span className="switch-label">{t('switch.language')}</span>
            <select
              value={lang}
              data-testid="lang"
              onChange={(e) => {
                const next = e.target.value === 'tr' ? 'tr' : 'en';
                chooseLang(next);
                setLang(next);
              }}
            >
              <option value="en">English</option>
              <option value="tr">Türkçe</option>
            </select>
          </label>
          <label className="switch">
            <span className="switch-label">{t('switch.look')}</span>
            <select
              value={look}
              data-testid="look"
              onChange={(e) => {
                const v = e.target.value;
                const next: LookChoice = v === 'light' || v === 'dark' ? v : 'device';
                chooseLook(next);
                setLook(next);
                applyLook();
              }}
            >
              <option value="device">{t('look.device')}</option>
              <option value="light">{t('look.light')}</option>
              <option value="dark">{t('look.dark')}</option>
            </select>
          </label>
          {phase === 'app' && (
            <button type="button" className="btn btn-small" onClick={() => void signOut()} data-testid="sign-out">
              {t('action.sign_out')}
            </button>
          )}
        </div>
      </header>

      {/* The live region stays in place and its sentence stays still; the
          clock beside it is not announced at every tick. */}
      <div className={phase === 'app' && warnLeft !== null ? 'idle-warning' : 'idle-quiet'} data-testid={phase === 'app' && warnLeft !== null ? 'idle-warning' : undefined}>
        <p role="status" className="idle-sentence">
          {phase === 'app' && warnLeft !== null ? t('idle.warning') : ''}
        </p>
        {phase === 'app' && warnLeft !== null && (
          <p className="idle-left" data-testid="idle-left">
            {t('idle.left', { time: clockText(warnLeft / 1000) })}
          </p>
        )}
      </div>

      {phase === 'app' && unreachable && (
        <div className="narrow gone-cover" data-testid="not-answering">
          <Guidance tone="failed" title={t('gone.title')} why={t('gone.why')} next={t('gone.next')} />
        </div>
      )}
      <main id="main" className="main" tabIndex={-1} hidden={phase === 'app' && unreachable}>
        {phase === 'loading' && <Busy>{t('app.loading')}</Busy>}
        {phase === 'no_answer' && (
          <div className="narrow">
            <ErrorGuide
              error={new ApiError(0, { code: NO_ANSWER })}
              action={
                <button type="button" className="btn btn-primary" onClick={() => void loadState()}>
                  {t('action.try_again')}
                </button>
              }
            />
          </div>
        )}
        {(phase === 'setup' || phase === 'signin') && (
          <SignIn client={client} mode={phase} product={product} endNote={endNote} onSignedIn={signedIn} />
        )}
        {phase === 'app' && setupError !== null && (
          <div className="narrow">
            <ErrorGuide error={setupError} />
          </div>
        )}
        {phase === 'app' && setupError === null && drivers === null && <Busy>{t('app.loading')}</Busy>}
        {phase === 'app' && drivers !== null && !open && (
          <Connections client={client} drivers={drivers} onOpen={setOpen} editFirst={editFirst} onEditStarted={() => setEditFirst(null)} />
        )}
        {phase === 'app' && drivers !== null && open && (
          <Workspace
            key={open.id}
            client={client}
            connection={open}
            drivers={drivers}
            onIdentity={setOpen}
            onLeave={() => setOpen(null)}
            onEdit={() => {
              setEditFirst(open);
              setOpen(null);
            }}
          />
        )}
      </main>
      </CoveredContext.Provider>
    </I18nProvider>
  );
}
