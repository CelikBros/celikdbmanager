import { useEffect, useMemo, useRef, useState, type KeyboardEvent, type MouseEvent, type ReactNode, type RefObject } from 'react';

import { useI18n } from '../i18n/context.tsx';
import { numberText, type TextKey, type Vars } from '../i18n/i18n.ts';
import type { Client } from '../lib/api.ts';
import {
  choicesFor,
  deleteBody,
  deleteLimit,
  editsInPlace,
  findRow,
  inputOfCell,
  insertBody,
  keyId,
  keyOfRow,
  offered,
  outcomeUnknownCode,
  updateBody,
  type Built,
  type ChangeProblem,
  type DeleteRefusal,
  type FormKind,
  type Input,
  type InputProblem,
  type RowProblem,
} from '../lib/change.ts';
import { editKey, type GridPos } from '../lib/gridkeys.ts';
import type { ChangeAnswer, ChangeBody, Described, ReadAnswer, Ref } from '../lib/wire.ts';
import type { GridEdit } from '../ui/Cells.tsx';
import { Icon } from '../ui/Icon.tsx';
import { Say } from '../ui/Shown.tsx';
import { CellEditor, INPUT_PROBLEM_KEY, PlanWindow, RowForm, useChangeFlow } from './RowEdit.tsx';

// What the Data tab adds where the connection offers changes and the
// described relation takes them (describe's "editing"): the toolbar's Add
// row, Edit row and Delete rows, each only for a kind the relation takes; a
// cell edited in place; the row form; rows chosen for a delete; the plan's
// window; and in the status line the reason a kind is not offered, the rows
// chosen and the result of the last change. After a change the page is read
// again where it stands, and the row changed or added is marked where it is
// on the page, or said not to be on it.
//
// A row is held by its key as read, never by its place on the page: an
// editor, a form and the rows chosen follow their rows through a page read
// again, and let go of a row that is no longer on the page.
//
// After a run whose outcome is not known (sent without an answer, or held by
// the panel's door after it may have passed it on: lib/change.ts,
// outcomeUnknownCode), no plan is made here until a read of the rows has
// succeeded (unsettled): the same input planned on rows never read again
// could run twice. Until then the status line says that it is not known
// whether the change ran and that the rows have not been read since, and
// offers reading them; a plan asked meanwhile says why it is not made.

interface CellEdit {
  id: string;
  column: string;
  input: Input;
  problem: InputProblem | null;
}

interface FormState {
  kind: FormKind;
  /** The row's key (update), null for an insert. */
  id: string | null;
  inputs: Record<string, Input>;
  problems: Record<string, InputProblem>;
  last: ChangeProblem | null;
  focus: string | null;
}

interface Note {
  key: TextKey;
  vars?: Vars;
  /** Words of the database, shown as data in the sentence ({words}). */
  words?: string;
  tone: 'ok' | 'warn' | 'info';
}

const ROW_NOTE: Record<RowProblem, TextKey> = {
  no_key: 'edit.note.no_key',
  key_not_whole: 'edit.note.key_not_whole',
};

export interface GridEditing {
  /** For the grid; undefined where nothing can be changed. */
  edit: GridEdit | undefined;
  toolbar: ReactNode;
  foot: ReactNode;
  /** The row form, below the grid, or null. */
  panel: ReactNode;
  window: ReactNode;
}

export function useGridEditing({ client, connId, relation, described, page, pageKey, valueShown, unpick, read, onChanged, viewRef }: {
  client: Client;
  connId: string;
  relation: Ref;
  described: Described | null;
  /** The page shown now (null while it is read or when its read failed). */
  page: ReadAnswer | null;
  /** What the page shows: another page, sort or condition lets go of the rows chosen. */
  pageKey: string;
  /** Whether the whole value of the cell at a place is shown below the grid. */
  valueShown: (at: GridPos) => boolean;
  unpick: () => void;
  /** Reads the page again where it stands; the answer, or null when it failed or was dropped. */
  read: () => Promise<ReadAnswer | null>;
  /** Called after a change ran: counts made before it no longer hold. */
  onChanged: () => void;
  viewRef: RefObject<HTMLElement | null>;
}): GridEditing {
  const { t, dt, lang } = useI18n();
  const editing = described?.editing ?? null;
  const kinds = offered(editing);
  const anyKind = kinds.insert || kinds.update || kinds.delete;
  const key = useMemo(() => described?.key ?? [], [described]);
  const describedCols = described?.columns ?? [];
  const columns = page?.columns ?? [];
  const rows = page?.rows ?? [];
  const limit = deleteLimit(editing);

  const [cellEdit, setCellEdit] = useState<CellEdit | null>(null);
  const [form, setForm] = useState<FormState | null>(null);
  const [chosen, setChosen] = useState<string[]>([]);
  const [anchor, setAnchor] = useState<number | null>(null);
  const [note, setNote] = useState<Note | null>(null);
  const [mark, setMark] = useState<string | null>(null);
  const [focusAt, setFocusAt] = useState<GridPos | null>(null);
  const at = useRef<GridPos>({ row: 0, col: 0 });
  const planRef = useRef<HTMLButtonElement>(null);
  // While the rows are read again after a refusal (row_changed), the page
  // still shows them as they were: nothing is planned against them, and the
  // status line says the rows are read again only once the page holds them.
  const rereading = useRef(false);
  // A run's outcome is not known and the rows have not been read since: nothing is planned (head of this file).
  const [unsettled, setUnsettled] = useState(false);
  const unsettledRef = useRef(false);
  const settle = (v: boolean) => {
    unsettledRef.current = v;
    setUnsettled(v);
  };

  const ids = useMemo(() => {
    const cols = page?.columns ?? [];
    return (page?.rows ?? []).map((row) => {
      const k = keyOfRow(key, cols, row);
      return 'texts' in k ? keyId(k.texts) : null;
    });
  }, [page, key]);
  const chosenSet = useMemo(() => new Set(chosen), [chosen]);
  const rowOf = (id: string | null) => (id === null ? -1 : ids.indexOf(id));

  // Another page, sort or condition lets go of the rows chosen and of the mark.
  useEffect(() => {
    setChosen([]);
    setAnchor(null);
    setMark(null);
  }, [pageKey]);

  // A page read again: what follows a row that is gone lets go of it, and says so.
  useEffect(() => {
    if (!page) return;
    setChosen((was) => {
      const kept = was.filter((id) => ids.includes(id));
      return kept.length === was.length ? was : kept;
    });
    setCellEdit((was) => {
      if (was && !ids.includes(was.id)) {
        setNote({ key: 'edit.note.row_gone', tone: 'warn' });
        return null;
      }
      return was;
    });
    setForm((was) => {
      if (was?.kind === 'update' && (was.id === null || !ids.includes(was.id))) {
        setNote({ key: 'edit.note.row_gone', tone: 'warn' });
        return null;
      }
      return was;
    });
  }, [page, ids]);

  // The focus goes back to the grid's cell once the page shows it.
  useEffect(() => {
    if (!focusAt) return;
    viewRef.current?.querySelector<HTMLElement>(`[data-testid="grid"] [data-pos="${focusAt.row},${focusAt.col}"]`)?.focus();
    setFocusAt(null);
  }, [focusAt, page, cellEdit, viewRef]);

  const flow = useChangeFlow(client, connId, (answer: ChangeAnswer, body: ChangeBody) => void after(answer, body));
  // The plan's window says a run's outcome is not known: from now on nothing is planned until the rows are read.
  const runUnknown = flow.flow?.problem ? outcomeUnknownCode(flow.flow.problem.code) : false;
  useEffect(() => {
    if (runUnknown) settle(true);
  }, [runUnknown]);

  /** After a change ran: the result in the status line, the page read again, the row marked. */
  async function after(answer: ChangeAnswer, body: ChangeBody) {
    setCellEdit(null);
    setForm(null);
    setChosen([]);
    setMark(null);
    let id: string | null = null;
    if (answer.row) {
      const k = keyOfRow(key, answer.columns, answer.row);
      if ('texts' in k) id = keyId(k.texts);
    }
    if (answer.kind === 'delete') setNote({ key: 'edit.done.delete', vars: { n: numberText(answer.deleted, lang) }, tone: 'ok' });
    else setNote({ key: answer.kind === 'insert' ? 'edit.done.insert_reading' : 'edit.done.update_reading', tone: 'ok' });
    onChanged();
    const fresh = await read();
    if (answer.kind === 'delete' || body.kind === 'delete') {
      setFocusAt({ row: Math.max(0, Math.min(at.current.row, (fresh?.rows.length ?? 1) - 1)), col: at.current.col });
      return;
    }
    const where = fresh && id !== null ? findRow(key, fresh.columns, fresh.rows, id) : -1;
    const insert = answer.kind === 'insert';
    if (where >= 0) {
      setMark(id);
      setNote({ key: insert ? 'edit.done.insert' : 'edit.done.update', tone: 'ok' });
      setFocusAt({ row: where, col: at.current.col });
    } else if (id === null) {
      setNote({ key: insert ? 'edit.done.insert_unread' : 'edit.done.update_unread', tone: 'ok' });
    } else {
      setNote({ key: insert ? 'edit.done.insert_elsewhere' : 'edit.done.update_elsewhere', tone: 'info' });
    }
  }

  function rowNote(problem: RowProblem) {
    setNote({ key: ROW_NOTE[problem], tone: 'warn' });
  }

  function plan(body: ChangeBody) {
    if (rereading.current) return;
    if (unsettledRef.current) {
      setNote({ key: 'edit.note.unsettled_plan', tone: 'warn' });
      return;
    }
    setNote(null);
    void flow.plan(body);
  }

  /**
   * Read the rows again after a refusal, or after a run whose outcome is not
   * known; the input stays where it is. Only a read that succeeds lets a plan
   * be made again after such a run.
   */
  async function reread() {
    flow.close();
    rereading.current = true;
    setNote({ key: 'edit.note.rereading', tone: 'info' });
    let fresh: ReadAnswer | null = null;
    try {
      fresh = await read();
    } finally {
      rereading.current = false;
    }
    // The page is set before read() answers (Grid.tsx), so the render that
    // says this already holds the rows read again.
    if (fresh) settle(false);
    // While the run's outcome is not known, the status line says so in its own place (unsettled).
    setNote(fresh ? { key: 'edit.note.reread', tone: 'info' } : unsettledRef.current ? null : { key: 'edit.note.reread_failed', tone: 'warn' });
  }

  /** Edits a cell in place where it can be; else opens the row form on its column. */
  function startEdit(r: number, c: number) {
    const row = rows[r];
    const col = columns[c];
    if (!row || !col) return;
    const k = keyOfRow(key, columns, row);
    if ('problem' in k) return rowNote(k.problem);
    const d = describedCols.find((x) => x.name === col.name);
    if (editsInPlace(editing, d, row[c])) {
      unpick();
      setForm(null);
      setCellEdit({ id: keyId(k.texts), column: col.name, input: inputOfCell(row[c]!), problem: null });
      return;
    }
    if (d && choicesFor(d, 'update').length > 0) return openRowForm(r, col.name);
    setNote({ key: 'edit.note.column_fixed', tone: 'info' });
  }

  function leaveCell() {
    const r = cellEdit ? rowOf(cellEdit.id) : -1;
    const c = cellEdit ? columns.findIndex((x) => x.name === cellEdit.column) : -1;
    setCellEdit(null);
    if (r >= 0 && c >= 0) setFocusAt({ row: r, col: c });
  }

  function commitCell() {
    if (!cellEdit) return;
    const r = rowOf(cellEdit.id);
    const row = rows[r];
    if (!row) return;
    const built = updateBody(relation, key, describedCols, columns, row, { [cellEdit.column]: cellEdit.input }, '');
    if (built.ok) return plan(built.body);
    if ('nothing' in built) return leaveCell();
    if ('problems' in built) {
      const p = built.problems[cellEdit.column] ?? null;
      setCellEdit({ ...cellEdit, problem: p });
      if (p) setNote({ key: INPUT_PROBLEM_KEY[p], tone: 'warn' });
      return;
    }
    rowNote(built.row);
  }

  function openRowForm(r: number, focus: string | null) {
    const row = rows[r];
    if (!row) return;
    const k = keyOfRow(key, columns, row);
    if ('problem' in k) return rowNote(k.problem);
    unpick();
    setCellEdit(null);
    setNote(null);
    setForm({ kind: 'update', id: keyId(k.texts), inputs: {}, problems: {}, last: null, focus });
  }

  function openInsert() {
    unpick();
    setCellEdit(null);
    setNote(null);
    setForm({ kind: 'insert', id: null, inputs: {}, problems: {}, last: null, focus: null });
  }

  function planForm() {
    if (!form) return;
    let built: Built;
    if (form.kind === 'insert') {
      built = insertBody(relation, describedCols, form.inputs, '');
    } else {
      const row = rows[rowOf(form.id)];
      if (!row) return;
      built = updateBody(relation, key, describedCols, columns, row, form.inputs, '');
    }
    if (built.ok) {
      setForm({ ...form, problems: {} });
      return plan(built.body);
    }
    if ('problems' in built) {
      setForm({ ...form, problems: built.problems });
      setNote({ key: 'edit.note.input', tone: 'warn' });
    } else if ('nothing' in built) {
      setNote({ key: 'edit.note.nothing', tone: 'info' });
    } else {
      rowNote(built.row);
    }
  }

  function refusalNote(r: DeleteRefusal) {
    switch (r.problem) {
      case 'none':
        return setNote({ key: 'edit.note.none_chosen', tone: 'warn' });
      case 'too_many':
        return setNote({ key: 'edit.note.too_many', vars: { n: numberText(r.n, lang), max: numberText(limit, lang) }, tone: 'warn' });
      case 'one_at_a_time':
        return setNote({ key: 'edit.note.one_at_a_time', vars: { n: numberText(r.n, lang) }, tone: 'warn' });
      default:
        return rowNote(r.problem);
    }
  }

  function planDelete() {
    const picks = chosen.length > 0 ? rows.filter((_, r) => ids[r] !== null && chosenSet.has(ids[r]!)) : rows[at.current.row] ? [rows[at.current.row]!] : [];
    // Rows chosen that cannot be named were never chosen (choose() refuses them).
    const built = deleteBody(relation, editing, key, columns, picks, '');
    if (!built.ok) return refusalNote(built.refusal);
    plan(built.body);
  }

  function choose(r: number, on?: boolean) {
    const id = ids[r];
    if (id === undefined) return;
    if (id === null) {
      const row = rows[r];
      const k = row ? keyOfRow(key, columns, row) : null;
      if (k && 'problem' in k) rowNote(k.problem);
      return;
    }
    setChosen((was) => {
      const has = was.includes(id);
      const want = on ?? !has;
      if (want === has) return was;
      return want ? [...was, id] : was.filter((x) => x !== id);
    });
  }

  function chooseRange(from: number, to: number) {
    const lo = Math.min(from, to);
    const hi = Math.max(from, to);
    setChosen((was) => {
      const next = [...was];
      for (let r = lo; r <= hi; r++) {
        const id = ids[r];
        if (id && !next.includes(id)) next.push(id);
      }
      return next;
    });
  }

  const editRow = cellEdit ? rowOf(cellEdit.id) : -1;
  const editCol = cellEdit ? columns.findIndex((c) => c.name === cellEdit.column) : -1;
  const editColumn = cellEdit ? (describedCols.find((c) => c.name === cellEdit.column) ?? null) : null;
  const markRow = rowOf(mark);

  const gridEdit: GridEdit | undefined =
    anyKind && page
      ? {
          onKey: (e: KeyboardEvent<HTMLTableElement>, pos: GridPos) => {
            if (pos.row < 0) return false;
            const action = editKey(e.key, { shift: e.shiftKey, ctrl: e.ctrlKey, alt: e.altKey, meta: e.metaKey }, valueShown(pos));
            switch (action) {
              case 'edit':
                if (!kinds.update) return false;
                e.preventDefault();
                startEdit(pos.row, pos.col);
                return true;
              case 'choose':
                if (!kinds.delete) return false;
                e.preventDefault();
                choose(pos.row);
                setAnchor(pos.row);
                return true;
              case 'choose-up':
              case 'choose-down': {
                if (!kinds.delete) return false;
                const next = Math.max(0, Math.min(rows.length - 1, pos.row + (action === 'choose-up' ? -1 : 1)));
                choose(pos.row, true);
                choose(next, true);
                // The grid moves on by itself.
                return false;
              }
              case 'delete':
                if (!kinds.delete) return false;
                e.preventDefault();
                planDelete();
                return true;
              case 'insert':
                if (!kinds.insert) return false;
                e.preventDefault();
                openInsert();
                return true;
              default:
                return false;
            }
          },
          onDoubleClick: (r: number, c: number) => {
            if (kinds.update) startEdit(r, c);
          },
          onRowClick: (r: number, e: MouseEvent<HTMLElement>, onNumber: boolean) => {
            if (!kinds.delete) return false;
            if (e.shiftKey && anchor !== null) {
              chooseRange(anchor, r);
              return true;
            }
            if (onNumber || e.ctrlKey || e.metaKey || e.shiftKey) {
              choose(r);
              setAnchor(r);
              return true;
            }
            return false;
          },
          chosen: (r: number) => ids[r] !== null && ids[r] !== undefined && chosenSet.has(ids[r]!),
          changed: (r: number) => r === markRow,
          editor:
            cellEdit && editRow >= 0 && editCol >= 0 && editColumn
              ? {
                  row: editRow,
                  col: editCol,
                  node: (
                    <CellEditor
                      key={`${cellEdit.id}\u0000${cellEdit.column}`}
                      column={editColumn}
                      input={cellEdit.input}
                      problem={cellEdit.problem}
                      onInput={(input) => setCellEdit((was) => (was ? { ...was, input, problem: null } : was))}
                      onCommit={commitCell}
                      onCancel={leaveCell}
                    />
                  ),
                }
              : null,
          onActive: (pos: GridPos) => {
            at.current = pos;
          },
        }
      : undefined;

  const reasonSaid = editing && editing.reason !== '' ? dt(editing.reason) : '';
  const reason = editing && editing.reason !== '' ? (reasonSaid === editing.reason ? t('edit.reason_unknown') : reasonSaid) : '';

  const toolbar =
    anyKind && described ? (
      <>
        <span className="sep" />
        {kinds.insert && (
          <button type="button" className="btn btn-icon" onClick={openInsert} title={t('edit.add_hint')} aria-label={t('edit.add')} data-testid="row-add">
            <Icon name="plus" />
            <span className="tl">{t('edit.add')}</span>
          </button>
        )}
        {kinds.update && (
          <button type="button" className="btn btn-icon" aria-disabled={rows.length === 0} onClick={() => rows.length > 0 && openRowForm(Math.min(at.current.row, rows.length - 1), null)} title={t('edit.edit_hint')} aria-label={t('edit.edit')} data-testid="row-edit">
            <Icon name="edit" />
            <span className="tl">{t('edit.edit')}</span>
          </button>
        )}
        {kinds.delete && (
          <button type="button" className="btn btn-icon" aria-disabled={rows.length === 0} onClick={() => rows.length > 0 && planDelete()} title={t('edit.delete_hint')} aria-label={t('edit.delete')} data-testid="row-delete">
            <Icon name="trash" />
            <span className="tl">{t('edit.delete')}</span>
          </button>
        )}
      </>
    ) : null;

  const foot = (
    <>
      {reason !== '' && (
        <span className="cell edit-reason" title={reason} data-testid="edit-reason">
          <Icon name="info" size="s" />
          {reason}
        </span>
      )}
      {chosen.length > 0 && (
        <span className={`cell${chosen.length > limit ? ' warn' : ''}`} data-testid="edit-chosen">
          {chosen.length > limit ? t(limit === 1 ? 'edit.chosen_one_at_a_time' : 'edit.chosen_over', { n: numberText(chosen.length, lang), max: numberText(limit, lang) }) : t('edit.chosen', { n: numberText(chosen.length, lang) })}
        </span>
      )}
      {unsettled && !flow.flow && (
        <span className="cell edit-note warn" role="status" data-testid="edit-unsettled">
          {t('edit.unsettled')}{' '}
          <button type="button" className="btn btn-line btn-small" onClick={() => void reread()} data-testid="edit-unsettled-reread">
            {t('edit.fix.reread')}
          </button>
        </span>
      )}
      {note && (
        <span className={`cell edit-note ${note.tone}`} role="status" data-testid="edit-status" data-note={note.key}>
          {note.words !== undefined ? <Say k={note.key} data={{ words: note.words }} vars={note.vars} /> : t(note.key, note.vars)}
        </span>
      )}
    </>
  );

  const formRowAt = form?.kind === 'update' ? rowOf(form.id) : -1;
  const formRow = formRowAt >= 0 ? (rows[formRowAt] ?? null) : null;
  const keyText: Array<[string, string]> = [];
  if (formRow) {
    for (const k of key) {
      const i = columns.findIndex((c) => c.name === k);
      if (i >= 0) keyText.push([k, formRow[i]?.text ?? '']);
    }
  }
  const panel =
    form && (form.kind === 'insert' || formRow) ? (
      <RowForm
        kind={form.kind}
        described={describedCols}
        columns={columns}
        row={formRow}
        keyText={keyText}
        inputs={form.inputs}
        problems={form.problems}
        last={form.last}
        onInput={(column, input) =>
          setForm((was) => {
            if (!was) return was;
            const problems = { ...was.problems };
            delete problems[column];
            return { ...was, inputs: { ...was.inputs, [column]: input }, problems };
          })
        }
        onPlan={planForm}
        onClose={() => {
          setForm(null);
          setFocusAt({ row: Math.max(0, formRowAt), col: at.current.col });
        }}
        planRef={planRef}
        focusColumn={form.focus}
      />
    ) : null;

  const window = flow.flow ? (
    <PlanWindow
      flow={flow.flow}
      relationName={relation.name}
      onRun={() => void flow.run()}
      onAgain={flow.again}
      onAccept={flow.accept}
      onReread={() => void reread()}
      onBack={() => {
        const problem = flow.flow?.problem ?? null;
        flow.close();
        if (form) setForm({ ...form, last: problem });
        else if (cellEdit && problem && problem.words !== '') setNote({ key: 'edit.note.refused', words: problem.words, tone: 'warn' });
      }}
      onClose={flow.close}
    />
  ) : null;

  return { edit: gridEdit, toolbar, foot, panel, window };
}
