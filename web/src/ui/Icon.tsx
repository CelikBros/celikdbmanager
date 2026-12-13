import type { ReactNode } from 'react';

// The screens' icons: our own 16 px line drawings (the approved design of
// 5 December 2026), drawn inline as SVG. No icon font, nothing loaded. Each
// icon is a list of shapes so that no markup is ever built from text.

type Shape =
  | ['p', string]
  | ['r', number, number, number, number]
  | ['c', number, number, number]
  | ['e', number, number, number, number]
  | ['dot', number, number, number];

const ICONS = {
  'chev-r': [['p', 'M6 4l4 4-4 4']],
  'chev-d': [['p', 'M4 6l4 4 4-4']],
  server: [['r', 2.5, 2.5, 11, 4.5], ['r', 2.5, 9, 11, 4.5], ['p', 'M5 4.75h.01M5 11.25h.01M8 4.75h3.5M8 11.25h3.5']],
  db: [['e', 8, 4, 5, 1.9], ['p', 'M3 4v8c0 1.05 2.24 1.9 5 1.9s5-.85 5-1.9V4'], ['p', 'M3 8c0 1.05 2.24 1.9 5 1.9s5-.85 5-1.9']],
  schema: [['p', 'M8 2.5l5.5 2.75L8 8 2.5 5.25z'], ['p', 'M2.5 8.25L8 11l5.5-2.75'], ['p', 'M2.5 11.25L8 14l5.5-2.75']],
  table: [['r', 2.5, 3, 11, 10], ['p', 'M2.5 6.5h11M2.5 9.75h11M6.5 6.5V13']],
  view: [['r', 2.5, 3, 11, 10], ['p', 'M2.5 6.5h11'], ['p', 'M4.6 10c.9-1.3 2-2 3.4-2s2.5.7 3.4 2c-.9 1.3-2 2-3.4 2s-2.5-.7-3.4-2z']],
  matview: [['r', 2.5, 3, 11, 10], ['p', 'M2.5 6.5h11'], ['r', 5.5, 8.5, 5, 2.5]],
  column: [['r', 5, 2.5, 6, 11], ['p', 'M5 6h6M5 9.5h6']],
  key: [['c', 5.25, 8, 2.75], ['p', 'M8 8h5.5M11.5 8v2.25M13.5 8v2.75']],
  seq: [['r', 2.5, 4.5, 11, 7], ['p', 'M6.17 4.5v7M9.83 4.5v7']],
  func: [['p', 'M6.25 13.5c1.25 0 1.6-.75 1.85-2.25l1.1-6.5c.25-1.5.6-2.25 1.8-2.25'], ['p', 'M5.75 7h5']],
  folder: [['p', 'M1.75 4.25h4.5l1.5 1.5h6.5v7.5H1.75z']],
  refresh: [['p', 'M13 8a5 5 0 11-1.46-3.54'], ['p', 'M13 2.75v3h-3']],
  filter: [['p', 'M2.5 3h11L9.2 8.2v4.3l-2.4 1.3V8.2z']],
  search: [['c', 7, 7, 4.25], ['p', 'M10.2 10.2l3.3 3.3']],
  first: [['p', 'M4 3.5v9M12 3.5L7 8l5 4.5']],
  prev: [['p', 'M10 3.5L5.5 8l4.5 4.5']],
  next: [['p', 'M6 3.5L10.5 8 6 12.5']],
  plus: [['p', 'M8 3v10M3 8h10']],
  edit: [['p', 'M10.5 2.75l2.75 2.75L6 12.75H3.25V10z'], ['p', 'M9 4.25L11.75 7']],
  save: [['p', 'M2.5 2.5h8.75l2.25 2.25v8.75h-11z'], ['p', 'M5 2.5v3.25h5V2.5M5 13.5V9.25h6v4.25']],
  x: [['p', 'M5 5l6 6M11 5l-6 6']],
  run: [['p', 'M5 3.25l8 4.75-8 4.75z']],
  stop: [['r', 4, 4, 8, 8]],
  pause: [['p', 'M5.5 3.5v9M10.5 3.5v9']],
  copy: [['r', 5.5, 5.5, 8, 8], ['p', 'M10.5 3.5V2.5h-8v8h1']],
  sql: [['p', 'M3.5 1.75h6l3 3v9.5h-9z'], ['p', 'M9.5 1.75v3h3'], ['p', 'M6.5 8.25L5 9.75l1.5 1.5M9.5 8.25l1.5 1.5-1.5 1.5']],
  sqlnew: [['p', 'M8.5 14.25h-5V1.75h6l3 3v3.5'], ['p', 'M9.5 1.75v3h3'], ['p', 'M12 10v5M9.5 12.5h5']],
  activity: [['p', 'M1.5 8.5h2.75l2-5 3.5 9 2-4h2.75']],
  plug: [['p', 'M6 1.75v3M10 1.75v3M4 4.75h8v2.75a4 4 0 01-8 0z'], ['p', 'M8 11.5v2.75']],
  unplug: [['p', 'M6 1.75v3M10 1.75v3M4 4.75h8v2.75a4 4 0 01-8 0z'], ['p', 'M8 11.5v2.75'], ['p', 'M2 14L14 2']],
  grid: [['r', 2.5, 2.5, 11, 11], ['p', 'M2.5 6.25h11M2.5 9.75h11M6.5 2.5v11']],
  warn: [['p', 'M8 2.25l6.25 11H1.75z'], ['p', 'M8 6.5v3.25M8 11.5v.25']],
  info: [['c', 8, 8, 5.75], ['p', 'M8 7.25V11M8 5v.25']],
  ok: [['c', 8, 8, 5.75], ['p', 'M5.5 8.1l1.75 1.75L10.6 6.4']],
  err: [['c', 8, 8, 5.75], ['p', 'M5.75 5.75l4.5 4.5M10.25 5.75l-4.5 4.5']],
  lock: [['r', 3.5, 7, 9, 6.5], ['p', 'M5.5 7V5.25a2.5 2.5 0 015 0V7']],
  user: [['c', 8, 5.5, 2.5], ['p', 'M3 13.75c.5-2.75 2.5-4.25 5-4.25s4.5 1.5 5 4.25']],
  globe: [['c', 8, 8, 5.75], ['p', 'M2.25 8h11.5M8 2.25c1.6 1.6 2.4 3.5 2.4 5.75S9.6 12.15 8 13.75C6.4 12.15 5.6 10.25 5.6 8S6.4 3.85 8 2.25z']],
  moon: [['p', 'M12.75 10.25A5.75 5.75 0 015.75 3.25a5.75 5.75 0 107 7z']],
  sun: [['c', 8, 8, 2.75], ['p', 'M8 1.75v1.5M8 12.75v1.5M1.75 8h1.5M12.75 8h1.5M3.6 3.6l1.05 1.05M11.35 11.35l1.05 1.05M3.6 12.4l1.05-1.05M11.35 4.65l1.05-1.05']],
  half: [['c', 8, 8, 5.75], ['p', 'M8 2.25v11.5']],
  signout: [['p', 'M9.5 3.25H3.25v9.5H9.5'], ['p', 'M6.75 8h7M11.25 5.5L13.75 8l-2.25 2.5']],
  trash: [['p', 'M3 4.5h10M6.25 4.5V2.75h3.5V4.5M4.25 4.5l.6 9h6.3l.6-9']],
  open: [['p', 'M2.5 13.5V3.5h4.5l1.5 1.5h5v2'], ['p', 'M2.5 13.5l2-5.25h10l-2 5.25z']],
  clock: [['c', 8, 8, 5.75], ['p', 'M8 4.75V8l2.25 1.5']],
  sortd: [['p', 'M8 3v10M4.5 9.5L8 13l3.5-3.5']],
  sortu: [['p', 'M8 13V3M4.5 6.5L8 3l3.5 3.5']],
  eye: [['p', 'M1.75 8c1.5-2.75 3.6-4.25 6.25-4.25S12.75 5.25 14.25 8c-1.5 2.75-3.6 4.25-6.25 4.25S3.25 10.75 1.75 8z'], ['c', 8, 8, 2]],
  sliders: [['p', 'M2.5 4h11M2.5 8h11M2.5 12h11'], ['c', 5.5, 4, 1.5], ['c', 10.5, 8, 1.5], ['c', 6.5, 12, 1.5]],
  dot: [['dot', 8, 8, 2]],
  props: [['p', 'M2.5 4h11M2.5 8h11M2.5 12h7']],
  // A database's file going out, a file coming in, and the list of such jobs.
  export: [['p', 'M2.5 10v3.5h11V10'], ['p', 'M8 10.5V2.5M5 5.25L8 2.5l3 2.75']],
  import: [['p', 'M2.5 10v3.5h11V10'], ['p', 'M8 2.5v8M5 7.75l3 2.75 3-2.75']],
  jobs: [['p', 'M2.5 3.5h6M2.5 7h4.5M2.5 10.5h3.5'], ['c', 11, 10, 3.25], ['p', 'M11 8.25V10l1.25.9']],
  download: [['p', 'M2.5 13.5h11'], ['p', 'M8 2.5v8M5 7.75l3 2.75 3-2.75']],
} satisfies Record<string, Shape[]>;

export type IconName = keyof typeof ICONS;

function draw(shape: Shape, i: number): ReactNode {
  switch (shape[0]) {
    case 'p':
      return <path key={i} d={shape[1]} />;
    case 'r':
      return <rect key={i} x={shape[1]} y={shape[2]} width={shape[3]} height={shape[4]} />;
    case 'c':
      return <circle key={i} cx={shape[1]} cy={shape[2]} r={shape[3]} />;
    case 'e':
      return <ellipse key={i} cx={shape[1]} cy={shape[2]} rx={shape[3]} ry={shape[4]} />;
    case 'dot':
      return <circle key={i} className="ic-fill" cx={shape[1]} cy={shape[2]} r={shape[3]} />;
  }
}

/** One icon. Decorative: the control it stands in carries the words. */
export function Icon({ name, size, className }: { name: IconName; size?: 's' | 'xs'; className?: string }) {
  const cls = ['ic', size, className].filter(Boolean).join(' ');
  return (
    <svg className={cls} viewBox="0 0 16 16" aria-hidden="true" focusable="false">
      {(ICONS[name] as Shape[]).map(draw)}
    </svg>
  );
}

/** The product's mark in the top bar. */
export function Logo() {
  return (
    <svg className="logo" viewBox="0 0 18 18" aria-hidden="true" focusable="false">
      <rect className="logo-ground" x="0.5" y="0.5" width="17" height="17" />
      <path className="logo-lines" d="M4.5 5.5h9M4.5 9h9M4.5 12.5h5.5" />
    </svg>
  );
}

/** An engine's mark: a few letters on a colour of its own (lib/engines.ts). */
export function EngineTag({ letters, tone, title }: { letters: string; tone: number; title?: string }) {
  return (
    <span className={`eng eng-${tone}`} title={title} aria-hidden="true">
      {letters}
    </span>
  );
}
