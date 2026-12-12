import { useEffect, useRef, useState, type KeyboardEvent, type ReactNode } from 'react';

import { useI18n } from '../i18n/context.tsx';
import { numberText, type TextKey } from '../i18n/i18n.ts';
import { designKey, type RowState } from '../lib/design.ts';
import { gridMove } from '../lib/gridkeys.ts';
import { Icon, type IconName } from '../ui/Icon.tsx';
import '../styles/design.css';

// One dense grid of the table designer (screens/Designer.tsx): the columns,
// the keys, the foreign keys, the checks or the indexes. Each row says what
// is staged on it (added, changed, dropped) and the status line of the
// designer counts them. The keyboard works it as the data grid is worked
// (lib/gridkeys.ts): the arrows, Home, End and the page keys move; F2 or
// Enter edits the current cell (a yes-or-no cell flips), Enter commits and
// Esc cancels; Insert adds a row; Delete marks the row dropped or takes the
// drop back; Ctrl+Z takes back every edit of the row (lib/design.ts,
// designKey). A cell whose value needs more than one field is edited in the
// detail below the grid; F2 there moves the focus to its field.

export interface Opt {
  value: string;
  label: string;
  /** The heading of a group of options. */
  group?: string;
}

/** How a cell is edited, where it is. */
export type CellEdit =
  | { kind: 'text'; value: string; commit: (v: string) => void; mono?: boolean }
  | { kind: 'select'; value: string; options: Opt[]; commit: (v: string) => void }
  | { kind: 'toggle'; value: boolean; commit: (v: boolean) => void }
  /** In the detail below the grid: the field to focus. */
  | { kind: 'detail'; field: string };

export interface GridCol<R> {
  key: string;
  title: string;
  className?: string;
  view: (r: R) => ReactNode;
  /** null: the cell is not edited on this row. */
  edit?: (r: R) => CellEdit | null;
}

const STATE_ICON: Record<RowState, IconName | null> = { read: null, added: 'plus', changed: 'edit', dropped: 'trash' };
const STATE_TEXT: Record<RowState, TextKey> = { read: 'design.state.read', added: 'design.state.added', changed: 'design.state.changed', dropped: 'design.state.dropped' };

export function DesignGrid<R>({ part, label, rows, rowId, rowState, cols, at, onAt, onAdd, onDrop, onRevert, onDetail, marked, empty }: {
  part: string;
  label: string;
  rows: R[];
  rowId: (r: R) => string;
  rowState: (r: R) => RowState;
  cols: GridCol<R>[];
  /** The current cell. */
  at: { row: number; col: number };
  onAt: (at: { row: number; col: number }) => void;
  onAdd: (() => void) | null;
  onDrop: (r: R) => void;
  onRevert: (r: R) => void;
  onDetail: (field: string) => void;
  /** Cells to mark as needing a fix, by row id and column key. */
  marked: (id: string, col: string) => boolean;
  empty: string;
}) {
  const { t, lang } = useI18n();
  const [editing, setEditing] = useState<{ row: number; col: number } | null>(null);
  const bodyRef = useRef<HTMLTableSectionElement>(null);
  const focusWanted = useRef(false);
  const row = Math.min(at.row, rows.length - 1);
  const col = Math.min(at.col, cols.length - 1);

  // The focus follows the current cell once the keyboard moved it.
  useEffect(() => {
    if (!focusWanted.current) return;
    focusWanted.current = false;
    bodyRef.current?.querySelector<HTMLElement>(`td[data-r="${row}"][data-c="${col}"]`)?.focus();
  });

  const move = (next: { row: number; col: number }) => {
    focusWanted.current = true;
    onAt(next);
  };
  const stopEditing = () => {
    setEditing(null);
    focusWanted.current = true;
  };

  const editOf = (r: number, c: number): CellEdit | null => {
    const it = rows[r];
    const column = cols[c];
    if (it === undefined || !column?.edit || rowState(it) === 'dropped') return null;
    return column.edit(it);
  };

  const begin = (r: number, c: number) => {
    const e = editOf(r, c);
    if (!e) return;
    if (e.kind === 'toggle') e.commit(!e.value);
    else if (e.kind === 'detail') onDetail(e.field);
    else setEditing({ row: r, col: c });
  };

  const onKey = (e: KeyboardEvent<HTMLTableSectionElement>) => {
    if (editing) return;
    if (e.target instanceof HTMLElement && e.target.closest('input, select, textarea, button')) return;
    const it = rows[row];
    const edit = row >= 0 ? editOf(row, col) : null;
    const k = designKey(e.key, { shift: e.shiftKey, ctrl: e.ctrlKey, alt: e.altKey, meta: e.metaKey }, edit?.kind === 'toggle');
    if (k) {
      e.preventDefault();
      if (k.kind === 'add') {
        if (onAdd) {
          onAdd();
          focusWanted.current = true;
        }
      } else if (it === undefined) return;
      else if (k.kind === 'drop') onDrop(it);
      else if (k.kind === 'revert') onRevert(it);
      else begin(row, col);
      return;
    }
    const to = gridMove({ row, col }, e.key, e.ctrlKey, rows.length, cols.length);
    if (!to) return;
    e.preventDefault();
    move({ row: Math.max(0, to.row), col: to.col });
  };

  return (
    <div className="gridwrap design-gridwrap">
      <table className="grid design-grid" aria-label={label} data-testid="design-grid" data-part={part}>
        <thead>
          <tr>
            <th className="rn" scope="col">
              <span className="sr-only">{t('design.state.title')}</span>
            </th>
            {cols.map((c) => (
              <th key={c.key} scope="col" className={c.className} data-col={c.key}>
                {c.title}
              </th>
            ))}
          </tr>
        </thead>
        <tbody ref={bodyRef} onKeyDown={onKey}>
          {rows.map((it, r) => {
            const id = rowId(it);
            const state = rowState(it);
            const icon = STATE_ICON[state];
            return (
              <tr key={id} className={`${state}${r === row ? ' sel' : ''}`} aria-selected={r === row} data-testid="design-row" data-id={id} data-state={state}>
                <td className="rn" title={t(STATE_TEXT[state])}>
                  {icon ? <Icon name={icon} size="xs" /> : numberText(r + 1, lang)}
                  <span className="sr-only">{t(STATE_TEXT[state])}</span>
                </td>
                {cols.map((c, ci) => {
                  const here = r === row && ci === col;
                  const isEditing = editing !== null && editing.row === r && editing.col === ci;
                  const edit = isEditing ? editOf(r, ci) : null;
                  const bad = marked(id, c.key);
                  return (
                    <td
                      key={c.key}
                      className={`${c.className ?? ''}${bad ? ' bad' : ''}${here ? ' cur' : ''}`}
                      tabIndex={here && !isEditing ? 0 : -1}
                      data-r={r}
                      data-c={ci}
                      data-col={c.key}
                      data-testid="design-cell"
                      aria-invalid={bad ? true : undefined}
                      onClick={() => {
                        if (!here) onAt({ row: r, col: ci });
                      }}
                      onDoubleClick={() => begin(r, ci)}
                    >
                      {edit && (edit.kind === 'text' || edit.kind === 'select') ? (
                        <InlineEditor edit={edit} label={`${c.title}`} onDone={stopEditing} />
                      ) : (
                        c.view(it)
                      )}
                    </td>
                  );
                })}
              </tr>
            );
          })}
        </tbody>
      </table>
      {rows.length === 0 && (
        <p className="muted grid-empty" data-testid="design-empty">
          {empty}
        </p>
      )}
    </div>
  );
}

/** A cell's text or choice, edited in place: Enter or leaving the cell commits, Esc leaves it as it was. */
function InlineEditor({ edit, label, onDone }: { edit: Extract<CellEdit, { kind: 'text' | 'select' }>; label: string; onDone: () => void }) {
  const [value, setValue] = useState(edit.value);
  const inputRef = useRef<HTMLInputElement>(null);
  const selectRef = useRef<HTMLSelectElement>(null);
  const finished = useRef(false);
  useEffect(() => {
    if (inputRef.current) {
      inputRef.current.focus();
      inputRef.current.select();
    }
    selectRef.current?.focus();
  }, []);
  const commit = (v: string) => {
    if (finished.current) return;
    finished.current = true;
    if (v !== edit.value) edit.commit(v);
    onDone();
  };
  const cancel = () => {
    finished.current = true;
    onDone();
  };
  const onKey = (e: KeyboardEvent<HTMLElement>) => {
    if (e.key === 'Enter') {
      e.preventDefault();
      e.stopPropagation();
      commit(value);
    } else if (e.key === 'Escape') {
      e.preventDefault();
      e.stopPropagation();
      cancel();
    }
  };
  if (edit.kind === 'select') {
    return (
      <span className="cell-editor design-cell-editor">
        <select
          ref={selectRef}
          value={value}
          aria-label={label}
          onChange={(e) => {
            setValue(e.target.value);
            commit(e.target.value);
          }}
          onKeyDown={onKey}
          onBlur={() => commit(value)}
          data-testid="design-input"
        >
          <Options options={edit.options} />
        </select>
      </span>
    );
  }
  return (
    <span className="cell-editor design-cell-editor">
      <input
        ref={inputRef}
        type="text"
        className={edit.mono ? undefined : 'plain'}
        value={value}
        aria-label={label}
        onChange={(e) => setValue(e.target.value)}
        onKeyDown={onKey}
        onBlur={() => commit(value)}
        spellCheck={false}
        autoComplete="off"
        data-testid="design-input"
      />
    </span>
  );
}

/** Options, grouped under their headings where they have one. */
export function Options({ options }: { options: Opt[] }) {
  const groups: Array<{ group: string; options: Opt[] }> = [];
  for (const o of options) {
    const g = o.group ?? '';
    const last = groups.at(-1);
    if (last && last.group === g) last.options.push(o);
    else groups.push({ group: g, options: [o] });
  }
  return (
    <>
      {groups.map((g, i) =>
        g.group === '' ? (
          g.options.map((o) => (
            <option key={`${i}:${o.value}`} value={o.value}>
              {o.label}
            </option>
          ))
        ) : (
          <optgroup key={i} label={g.group}>
            {g.options.map((o) => (
              <option key={o.value} value={o.value}>
                {o.label}
              </option>
            ))}
          </optgroup>
        ),
      )}
    </>
  );
}
