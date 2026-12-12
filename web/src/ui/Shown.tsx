import { Fragment, type ReactNode } from 'react';

import { useI18n } from '../i18n/context.tsx';
import type { TextKey } from '../i18n/i18n.ts';
import { bidiRuns, markPieces, needsRuns, SPACE_MARK } from '../lib/marks.ts';

// The one way a text that comes from a person's script, a database or an
// engine is shown: its characters as text nodes, every character that draws
// nothing, looks like another or changes the order of its neighbours as a
// visible mark (lib/marks.ts), inside an element isolated for bidirectional
// text that clips its own drawing (styles/app.css, .shown), so that one value
// can never reorder, or draw over, the text around it. A text that holds a
// right-to-left letter or an Arabic-Indic digit is drawn in runs, in stored
// order from left to right (lib/marks.ts, bidiRuns), so that two different
// texts never draw the same.
//
// The screens' copy handler (ui/copy.ts) reads the text back from the
// elements: each mark carries the character it stands for in data-mark.

export function Shown({ text, oneLine = false, className }: { text: string; oneLine?: boolean; className?: string }) {
  const { t } = useI18n();
  const pieces = markPieces(text, oneLine);
  const runs = needsRuns(text);
  const base = className ? `shown ${className}` : 'shown';
  return (
    <span className={runs ? `${base} shown-runs` : base} dir={runs ? 'ltr' : undefined} data-shown="">
      {pieces.map((p, i) =>
        p.kind === 'text' ? (
          runs ? (
            <Fragment key={i}>
              {bidiRuns(p.text).map((r, j) =>
                r.dir === null ? (
                  <Fragment key={j}>{r.text}</Fragment>
                ) : (
                  <span key={j} dir={r.dir} className="bidi-run">
                    {r.text}
                  </span>
                ),
              )}
            </Fragment>
          ) : (
            <Fragment key={i}>{p.text}</Fragment>
          )
        ) : p.kind === 'mark' ? (
          <span key={i} className="mark" data-mark={p.code} title={t('mark.char', { code: p.code })}>
            {p.code}
          </span>
        ) : p.kind === 'space' ? (
          <span key={i} className="mark mark-space" data-mark="U+0020" title={t('mark.space')}>
            {SPACE_MARK}
          </span>
        ) : (
          <span key={i} className="mark mark-break" data-mark="break" data-crlf={p.crlf ? 'true' : undefined} title={t('mark.break')}>
            ↵
          </span>
        ),
      )}
    </span>
  );
}

/**
 * One of the screens' sentences with values from a database or a person in
 * it: each value in data is shown as Shown shows it, so that it cannot reorder
 * the sentence; nodes are already drawn parts (several names, for example).
 * Values that are the screens' own (numbers, times) go in vars.
 */
export function Say({ k, data = {}, nodes = {}, vars = {} }: {
  k: TextKey;
  data?: Record<string, string>;
  nodes?: Record<string, ReactNode>;
  vars?: Record<string, string | number>;
}) {
  const { t } = useI18n();
  const held = [...Object.keys(data), ...Object.keys(nodes)];
  // The sentence with its own values filled, and the other placeholders kept.
  const keep = Object.fromEntries(held.map((name) => [name, `{${name}}`]));
  const text = t(k, { ...vars, ...keep });
  const parts: ReactNode[] = [];
  let last = 0;
  for (const m of text.matchAll(/\{([a-z_]+)\}/g)) {
    const name = m[1] ?? '';
    const at = m.index ?? 0;
    if (!held.includes(name)) continue;
    parts.push(<Fragment key={`t${at}`}>{text.slice(last, at)}</Fragment>);
    parts.push(name in data ? <Shown key={`v${at}`} text={data[name] ?? ''} oneLine /> : <Fragment key={`v${at}`}>{nodes[name]}</Fragment>);
    last = at + m[0].length;
  }
  parts.push(<Fragment key="end">{text.slice(last)}</Fragment>);
  return <>{parts}</>;
}
