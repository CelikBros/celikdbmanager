import { useCallback, useEffect, useMemo, useRef, useState } from 'react';

import { I18nProvider } from '../i18n/context.tsx';
import { translate } from '../i18n/i18n.ts';
import { ApiError, Client, NO_ANSWER } from '../lib/api.ts';
import type { EndReason } from '../lib/idle.ts';
import {
  applyLook,
  chooseDensity,
  chooseLang,
  chooseLook,
  followOtherWindows,
  followDevice,
  storedDensity,
  storedLang,
  storedLookChoice,
  type Density,
  type Lang,
  type LookChoice,
} from '../lib/look.ts';
import type { Driver, State } from '../lib/wire.ts';
import { SignIn, type EndNote } from '../screens/SignIn.tsx';
import { forgetPresence, sessionStore } from '../lib/watch.ts';
import { CoveredContext } from '../ui/Dialog.tsx';
import { Busy, ErrorGuide } from '../ui/Guidance.tsx';
import { installCopy } from '../ui/copy.ts';
import { useSessionWatch } from './session.ts';
import { Settings, type Prefs } from './Settings.tsx';
import { Shell } from './Shell.tsx';
import { TopBar } from './TopBar.tsx';

type Phase = 'loading' | 'no_answer' | 'setup' | 'signin' | 'app';

export function App() {
  const client = useMemo(() => new Client(), []);
  const [lang, setLang] = useState<Lang>(storedLang);
  const [look, setLook] = useState<LookChoice>(storedLookChoice);
  const [density, setDensity] = useState<Density>(storedDensity);
  const [settingsOpen, setSettingsOpen] = useState(false);
  const [state, setState] = useState<State | null>(null);
  const [phase, setPhase] = useState<Phase>('loading');
  const [endNote, setEndNote] = useState<EndNote | null>(null);
  const [drivers, setDrivers] = useState<Driver[] | null>(null);
  const [driverTexts, setDriverTexts] = useState<Record<string, string>>({});
  const [setupError, setSetupError] = useState<unknown>(null);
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
        setLang(storedLang());
        setLook(storedLookChoice());
        setDensity(storedDensity());
      }),
    [],
  );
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
    setEndNote({ kind: reason, minutes });
    setUnreachable(false);
    setPhase('signin');
  }, []);
  const { warnLeft, limit } = useSessionWatch(client, phase === 'app', () => freshRef.current, onEnded, setUnreachable);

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

  const signedIn = () => {
    freshRef.current = true;
    focusPending.current = true;
    setEndNote(null);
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
    setPhase('signin');
  };

  const saveSettings = (p: Prefs) => {
    chooseLang(p.lang);
    setLang(p.lang);
    chooseLook(p.look);
    setLook(p.look);
    applyLook();
    chooseDensity(p.density);
    setDensity(p.density);
    setSettingsOpen(false);
  };

  const product = state?.product ?? 'CelikDBManager';
  const version = state?.version ?? '';
  const t = (key: Parameters<typeof translate>[1]) => translate(lang, key);
  const settings = settingsOpen && <Settings value={{ lang, look, density }} onSave={saveSettings} onCancel={() => setSettingsOpen(false)} />;
  const app = phase === 'app' && drivers !== null && setupError === null;

  return (
    <I18nProvider lang={lang} driverTexts={driverTexts}>
      <CoveredContext.Provider value={phase === 'app' && unreachable}>
        <a className="skip" href="#main">
          {t('app.skip')}
        </a>
        {app ? (
          <Shell
            key={round}
            client={client}
            drivers={drivers}
            product={product}
            version={version}
            look={look}
            onSettings={() => setSettingsOpen(true)}
            onSignOut={() => void signOut()}
            warnLeft={warnLeft}
            idleLimit={limit}
            unreachable={unreachable}
          />
        ) : (
          <div className="frame">
            <TopBar product={product} version={version} look={look} onSettings={() => setSettingsOpen(true)} onSignOut={phase === 'app' ? () => void signOut() : undefined} />
            <main id="main" className="frame-main" tabIndex={-1}>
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
              {(phase === 'setup' || phase === 'signin') && <SignIn client={client} mode={phase} product={product} codeRequired={state?.setup_code_required !== false} endNote={endNote} onSignedIn={signedIn} />}
              {phase === 'app' && setupError !== null && (
                <div className="narrow">
                  <ErrorGuide error={setupError} />
                </div>
              )}
              {phase === 'app' && setupError === null && drivers === null && <Busy>{t('app.loading')}</Busy>}
            </main>
          </div>
        )}
        {settings}
      </CoveredContext.Provider>
    </I18nProvider>
  );
}
