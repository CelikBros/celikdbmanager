import { useEffect, useId, useRef, useState, type FormEvent } from 'react';

import { useI18n } from '../i18n/context.tsx';
import { clockText } from '../i18n/i18n.ts';
import { ApiError, type Client } from '../lib/api.ts';
import { MAX_PASSWORD_BYTES, MIN_PASSWORD, refusedTooLong, tooLong } from '../lib/password.ts';
import { ErrorGuide, Guidance } from '../ui/Guidance.tsx';


export interface EndNote {
  kind: 'idle' | 'ended' | 'no_answer' | 'signed_out' | 'sign_out_failed';
  minutes: number | null;
}

function characters(s: string): number {
  return [...s].length;
}


export function SignIn({ client, mode, product, endNote, onSignedIn }: {
  client: Client;
  mode: 'setup' | 'signin';
  product: string;
  endNote: EndNote | null;
  onSignedIn: () => void;
}) {
  const { t } = useI18n();
  const [password, setPassword] = useState('');
  const [code, setCode] = useState('');
  const [repeat, setRepeat] = useState('');
  const [show, setShow] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const [problem, setProblem] = useState<'short' | 'long' | 'mismatch' | 'empty' | 'no_code' | null>(null);
  /** The bound a password too long is said with: the page's own, or the one the program answered. */
  const [longLimit, setLongLimit] = useState(MAX_PASSWORD_BYTES);
  const [lockedUntil, setLockedUntil] = useState<number | null>(null);
  const [now, setNow] = useState(Date.now());
  const passwordRef = useRef<HTMLInputElement>(null);
  const codeRef = useRef<HTMLInputElement>(null);
  const repeatRef = useRef<HTMLInputElement>(null);
  const ruleId = useId();
  const problemId = useId();
  const lockId = useId();

  useEffect(() => {
    (mode === 'setup' ? codeRef : passwordRef).current?.focus();
  }, [mode]);

  // The wait's countdown is a display only.
  useEffect(() => {
    if (lockedUntil === null) return;
    const timer = setInterval(() => {
      const n = Date.now();
      setNow(n);
      if (n >= lockedUntil) {
        setLockedUntil(null);
        setError(null);
      }
    }, 500);
    return () => clearInterval(timer);
  }, [lockedUntil]);

  const locked = lockedUntil !== null && now < lockedUntil;
  const count = characters(password);

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    if (busy || locked) return;
    setError(null);
    if (mode === 'setup') {
      if (code.trim() === '') {
        setProblem('no_code');
        codeRef.current?.focus();
        return;
      }
      if (count < MIN_PASSWORD) {
        setProblem('short');
        passwordRef.current?.focus();
        return;
      }
      if (tooLong(password)) {
        setLongLimit(MAX_PASSWORD_BYTES);
        setProblem('long');
        passwordRef.current?.focus();
        return;
      }
      if (password !== repeat) {
        setProblem('mismatch');
        repeatRef.current?.focus();
        return;
      }
    } else if (password === '') {
      setProblem('empty');
      passwordRef.current?.focus();
      return;
    } else if (tooLong(password)) {
      setLongLimit(MAX_PASSWORD_BYTES);
      setProblem('long');
      passwordRef.current?.focus();
      return;
    }
    setProblem(null);
    setBusy(true);
    try {
      if (mode === 'setup') await client.post('/api/v1/setup', { password, setup_code: code.trim() });
      else await client.post('/api/v1/sign-in', { password });
      setPassword('');
      setRepeat('');
      onSignedIn();
    } catch (err) {
      // A wrong password is typed again from the start; a refused setup
      // keeps what was typed, so that only the setup code needs fixing.
      if (mode === 'signin') setPassword('');
      // Refused as too long: said at the field, with the program's bound.
      const bound = refusedTooLong(err);
      if (bound !== null) {
        setLongLimit(bound);
        setProblem('long');
        passwordRef.current?.focus();
        return;
      }
      if (err instanceof ApiError && err.code === 'too_many_attempts' && err.retryAfter !== null) {
        setNow(Date.now());
        setLockedUntil(Date.now() + err.retryAfter * 1000);
      }
      setError(err);
      if (err instanceof ApiError && err.code === 'wrong_setup_code') codeRef.current?.focus();
      else passwordRef.current?.focus();
    } finally {
      setBusy(false);
    }
  };

  const wrong = error instanceof ApiError && error.code === 'wrong_password';
  const wrongCode = error instanceof ApiError && error.code === 'wrong_setup_code';
  const lockedError = error instanceof ApiError && error.code === 'too_many_attempts';

  return (
    <div className="narrow signin" data-testid={mode === 'setup' ? 'setup' : 'signin'}>
      <h1>{mode === 'setup' ? t('setup.title', { product }) : t('signin.title', { product })}</h1>

      {mode === 'signin' && endNote?.kind === 'idle' && (
        <Guidance
          tone="neutral"
          testId="ended-idle"
          title={endNote.minutes ? t('ended.idle.title', { minutes: endNote.minutes }) : t('ended.idle.title_plain')}
          why={t('ended.idle.why')}
          next={t('ended.next')}
        />
      )}
      {mode === 'signin' && endNote?.kind === 'ended' && (
        <Guidance tone="neutral" testId="ended-other" title={t('ended.other.title')} why={t('ended.other.why')} next={t('ended.next')} />
      )}
      {mode === 'signin' && endNote?.kind === 'no_answer' && (
        <Guidance tone="failed" testId="ended-no-answer" title={t('ended.no_answer.title')} why={t('ended.no_answer.why')} next={t('ended.no_answer.next')} />
      )}
      {mode === 'signin' && endNote?.kind === 'signed_out' && <Guidance tone="success" testId="ended-self" title={t('ended.self.title')} />}
      {mode === 'signin' && endNote?.kind === 'sign_out_failed' && (
        <Guidance tone="unknown" testId="ended-self-unconfirmed" title={t('ended.self_failed.title')} why={t('ended.self_failed.why')} next={t('ended.self_failed.next')} />
      )}

      {mode === 'setup' && <p className="lead">{t('setup.lead')}</p>}

      <form className="form" onSubmit={(e) => void submit(e)} noValidate>
        {mode === 'setup' && (
          <div className="field">
            <label htmlFor="setup-code">{t('setup.code')}</label>
            <p id="setup-code-help" className="help">
              {t('setup.code_help', { product })}
            </p>
            <input
              ref={codeRef}
              id="setup-code"
              name="setup_code"
              type="text"
              autoComplete="off"
              spellCheck={false}
              value={code}
              className="mono"
              aria-invalid={problem === 'no_code' || wrongCode ? true : undefined}
              aria-describedby={`setup-code-help${problem === 'no_code' || wrongCode ? ' setup-code-problem' : ''}`}
              onChange={(e) => {
                setCode(e.target.value);
                if (problem === 'no_code') setProblem(null);
                if (wrongCode) setError(null);
              }}
              data-testid="setup-code"
            />
            {(problem === 'no_code' || wrongCode) && (
              <p id="setup-code-problem" className="field-problem" data-testid="setup-code-problem">
                {problem === 'no_code' ? t('setup.problem.no_code') : t('setup.problem.wrong_code')}
              </p>
            )}
          </div>
        )}
        <div className="field">
          <label htmlFor="pw">{mode === 'setup' ? t('setup.password') : t('signin.password')}</label>
          {mode === 'setup' && (
            <p id={ruleId} className="help">
              {t('setup.rule', { min: MIN_PASSWORD })}
            </p>
          )}
          <input
            ref={passwordRef}
            id="pw"
            name="password"
            type={show ? 'text' : 'password'}
            autoComplete={mode === 'setup' ? 'new-password' : 'current-password'}
            value={password}
            spellCheck={false}
            aria-invalid={problem === 'short' || problem === 'long' || problem === 'empty' || wrong ? true : undefined}
            aria-describedby={[mode === 'setup' ? ruleId : '', problem === 'short' || problem === 'long' || problem === 'empty' ? problemId : ''].filter(Boolean).join(' ') || undefined}
            onChange={(e) => {
              setPassword(e.target.value);
              if (problem === 'short' || problem === 'long' || problem === 'empty') setProblem(null);
            }}
          />
          {mode === 'setup' && password !== '' && count < MIN_PASSWORD && (
            <p className="help" data-testid="pw-count">
              {t('setup.count', { left: MIN_PASSWORD - count })}
            </p>
          )}
          {problem === 'short' && (
            <p id={problemId} className="field-problem">
              {t('setup.problem.short', { min: MIN_PASSWORD })}
            </p>
          )}
          {problem === 'empty' && (
            <p id={problemId} className="field-problem">
              {t('signin.problem.empty')}
            </p>
          )}
          {problem === 'long' && (
            <p id={problemId} className="field-problem" data-testid="pw-long">
              {t('signin.problem.long', { max: longLimit })}
            </p>
          )}
        </div>
        {mode === 'setup' && (
          <div className="field">
            <label htmlFor="pw2">{t('setup.repeat')}</label>
            <input
              ref={repeatRef}
              id="pw2"
              name="repeat"
              type={show ? 'text' : 'password'}
              autoComplete="new-password"
              value={repeat}
              spellCheck={false}
              aria-invalid={problem === 'mismatch' ? true : undefined}
              aria-describedby={problem === 'mismatch' ? `${problemId}-2` : undefined}
              onChange={(e) => {
                setRepeat(e.target.value);
                if (problem === 'mismatch') setProblem(null);
              }}
            />
            {problem === 'mismatch' && (
              <p id={`${problemId}-2`} className="field-problem">
                {t('setup.problem.mismatch')}
              </p>
            )}
          </div>
        )}
        <div className="field field-check">
          <input id="show" type="checkbox" checked={show} onChange={(e) => setShow(e.target.checked)} />
          <label htmlFor="show">{t('signin.show')}</label>
        </div>

        {wrong && (
          <Guidance tone="failed" testId="wrong-password" title={t('signin.wrong.title')} next={t('signin.wrong.next')} />
        )}
        {lockedError && locked && (
          <Guidance
            tone="waiting"
            testId="locked"
            title={t('signin.locked.title')}
            why={t('signin.locked.why')}
            next={t('signin.locked.next', { time: clockText(((lockedUntil ?? now) - now) / 1000) })}
          />
        )}
        {error !== null && !wrong && !wrongCode && !lockedError && <ErrorGuide error={error} />}

        <div className="actions">
          <button type="submit" className="btn btn-primary" disabled={busy || locked} aria-describedby={locked ? lockId : undefined}>
            {busy ? (mode === 'setup' ? t('setup.busy') : t('signin.busy')) : mode === 'setup' ? t('setup.submit') : t('signin.submit')}
          </button>
          {locked && (
            <span id={lockId} className="reason">
              {t('signin.locked.reason', { time: clockText(((lockedUntil ?? now) - now) / 1000) })}
            </span>
          )}
        </div>
      </form>
    </div>
  );
}
