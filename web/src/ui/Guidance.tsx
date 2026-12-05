import type { ReactNode } from 'react';

import { useI18n } from '../i18n/context.tsx';
import { explain, type Who } from '../lib/explain.ts';
import { Shown } from './Shown.tsx';

// The one guidance block: a title that says what is going on, then Why and
// the fix line (who acts, then the next step), and at most one action. The tone tells apart work in
// progress, waiting, an unmet prerequisite, a verified failure, an unknown
// result, success and a neutral lead. Only the title is a live region: an
// alert for a failure, polite otherwise.
//
// Ported from the owner's catalogue, entry D: celikpanel
// web/src/components/kit/rows/Guidance.tsx (commit 8c9c9ce64, catalogue read at
// 10020d034, this copy read at 88d877b23 on 2026-12-04). Its look came from a
// CSS framework and an icon package that this project does not use; the
// structure, the tones and the live-region rule are kept, the look is this
// project's tokens.

export type Tone = 'neutral' | 'progress' | 'waiting' | 'blocked' | 'failed' | 'unknown' | 'success';

export interface GuidanceProps {
  tone: Tone;
  title: ReactNode;
  why?: ReactNode;
  who?: ReactNode;
  next?: ReactNode;
  /** The one action of the block. */
  action?: ReactNode;
  children?: ReactNode;
  live?: 'status' | 'alert' | 'off';
  /** The technical details, under a closed disclosure. */
  details?: ReactNode;
  testId?: string;
}

export function Guidance({ tone, title, why, who, next, action, children, live, details, testId }: GuidanceProps) {
  const { t } = useI18n();
  const announce = live ?? (tone === 'failed' ? 'alert' : 'status');
  const rows: Array<[string, ReactNode]> = [];
  if (why) rows.push([t('guide.why'), why]);
  // Who acts is said as the start of the fix line ("You can fix this: …"),
  // not as a label of its own.
  if (next && !who) rows.push([t('guide.next'), next]);
  return (
    <div className={`guide guide-${tone}`} data-guidance={tone} data-testid={testId}>
      <p className="guide-title" role={announce === 'off' ? undefined : announce}>
        {title}
      </p>
      {rows.length > 0 && (
        <dl className="guide-rows">
          {rows.map(([label, value]) => (
            <div key={label} className="guide-row">
              <dt>{label}</dt>
              <dd>{value}</dd>
            </div>
          ))}
        </dl>
      )}
      {who && (
        <p className="guide-fix">
          <span className="who">{who}</span>
          {next && <> {next}</>}
        </p>
      )}
      {children}
      {action && <div className="guide-action">{action}</div>}
      {details && (
        <details className="guide-details">
          <summary>{t('guide.details')}</summary>
          {details}
        </details>
      )}
    </div>
  );
}

/** Who acts, as the start of the fix line; nobody: no start, the next step says it (wait, nothing to do). */
export function useWho(): (who: Who) => string {
  const { t } = useI18n();
  return (who) => (who === 'you' ? t('who.you') : who === 'dbadmin' ? t('who.dbadmin') : '');
}

/**
 * A failure, explained by its code, with the program's or the engine's own
 * words beside it. passwordGiven: see lib/explain.ts, ExplainContext.
 */
export function ErrorGuide({ error, action, testId, children, passwordGiven }: {
  error: unknown;
  action?: ReactNode;
  testId?: string;
  children?: ReactNode;
  passwordGiven?: boolean;
}) {
  const { t } = useI18n();
  const whoText = useWho();
  const e = explain(error, { passwordGiven });
  return (
    <Guidance
      tone="failed"
      title={t(e.title)}
      who={whoText(e.who)}
      next={t(e.next)}
      action={action}
      testId={testId ?? 'error'}
      details={
        <p className="mono">
          {t('guide.code')}: <Shown text={e.code} oneLine />
          {e.state !== '' && (
            <>
              {` · ${t('guide.state')}: `}
              <Shown text={e.state} oneLine />
            </>
          )}
        </p>
      }
    >
      {e.words !== '' && (
        <p className="guide-words">
          <span className="muted">{t(e.wordsFrom === 'database' ? 'guide.words_db' : 'guide.words')} </span>
          <Shown text={e.words} className="engine-words" />
        </p>
      )}
      {children}
    </Guidance>
  );
}

/** A line that says what is going on while the page waits: never a blank wait. */
export function Busy({ children, testId }: { children: ReactNode; testId?: string }) {
  return (
    <p className="busy" role="status" data-testid={testId ?? 'busy'}>
      <span className="busy-mark" aria-hidden="true" />
      {children}
    </p>
  );
}
