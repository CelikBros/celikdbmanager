// The table designer without the screen (screens/Designer.tsx): a table as
// the program describes it (POST .../tables/describe), the edits the person
// stages on it, and the request a plan is asked with (POST .../tables/plan,
// lib/tableWire.ts). Nothing here talks to the program; staged edits in, the
// request out.
//
// The rules, from the contract (internal/engine/tables.go):
//   - every operation on a part that exists carries that part exactly as it
//     was read (was_column, was_constraint, was_index, was_table, the
//     comment and the options as read), so that the program refuses a change
//     made for a table that is no longer what the designer showed;
//   - the operations go in the order the person made them, with two
//     exceptions the contract needs: a rename of the table is the request's
//     last operation, and a constraint or an index that is changed is dropped
//     before it is made again;
//   - a column a key, an index or a place names is named as it is at that
//     point of the request: a column renamed later is still named by its old
//     name, one renamed earlier by its new one. The staged parts therefore
//     hold their columns by the column's row, never by a name;
//   - a new table is one operation (make_table) with every part in it;
//   - the screens never name an engine: what is offered comes from the form
//     (the types, the engine's own choices) and the session's features.

import type { Feature, Field, Ref, TypeClass } from './wire.ts';
import { has } from './features.ts';
import type {
  ColumnDef,
  ColumnDefault,
  ColumnType,
  ConstraintDef,
  IndexDef,
  TableDef,
  TableForm,
  TableOp,
  TablePlanBody,
  TypeInfo,
  TypeParam,
} from './tableWire.ts';

/** The structure-change features the screens read (internal/engine/tables.go, feature.go). */
export const STRUCTURE = {
  change: 'structure.change',
  columnPlace: 'structure.column_place',
  indexCondition: 'structure.index_condition',
  indexPrefix: 'structure.index_prefix',
  indexRename: 'structure.index_rename',
  checks: 'structure.checks',
} as const;

/** What the connection's driver offers of a structure change, beyond the change itself. */
export interface Offers {
  place: boolean;
  condition: boolean;
  prefix: boolean;
  renameIndex: boolean;
  checks: boolean;
}

export function offersOf(features: Feature[]): Offers {
  return {
    place: has(features, STRUCTURE.columnPlace),
    condition: has(features, STRUCTURE.indexCondition),
    prefix: has(features, STRUCTURE.indexPrefix),
    renameIndex: has(features, STRUCTURE.indexRename),
    checks: has(features, STRUCTURE.checks),
  };
}

/** Whether the connection changes tables at all: without it no control of a change exists. */
export function changesTables(features: Feature[] | null | undefined): boolean {
  return features ? has(features, STRUCTURE.change) : false;
}

export type TreeAct = 'new' | 'design' | 'rename' | 'truncate' | 'drop';

/**
 * What the tree offers on a row, where the connection changes tables: a new
 * table on a group of tables; on a table its designer, a rename, an emptying
 * and a drop. Nothing anywhere else, and nothing at all (not greyed) where
 * the connection's driver does not offer changes of structure.
 */
export function treeActs(features: Feature[] | null | undefined, row: { t: 'group' | 'object'; kind: string }): TreeAct[] {
  if (!changesTables(features)) return [];
  if (row.t === 'group' && row.kind === 'table') return ['new'];
  if (row.t === 'object' && row.kind === 'table') return ['design', 'rename', 'truncate', 'drop'];
  return [];
}

/**
 * The action a row offers on a button of its own, shown at all times beside
 * its menu, so that it is found without opening the menu: a new table, where
 * the row's actions (treeActs) hold one. Nothing on any other row.
 */
export function rowButtonAct(acts: readonly string[]): 'new' | null {
  return acts.includes('new') ? 'new' : null;
}

/**
 * Whether a click on that button acts (the click's detail: its count in a
 * row, 0 from the keyboard): the second click of a double click does nothing,
 * since a new table's designer is never shared and each click opens another.
 */
export function clickActs(detail: number): boolean {
  return detail <= 1;
}

// --- types -----------------------------------------------------------------

/** One string for a type, by its schema and name. */
export const typeKey = (t: { schema: string; name: string }): string => JSON.stringify([t.schema, t.name]);

/** The form's type a column's type names; null for a type the form does not offer (kept only unchanged). */
export function typeInfo(form: TableForm, t: { schema: string; name: string }): TypeInfo | null {
  return form.types.find((x) => x.schema === t.schema && x.name === t.name) ?? null;
}

export type Param = 'length' | 'precision' | 'scale';
export const PARAMS: readonly Param[] = ['length', 'precision', 'scale'];

/** The parameters a type takes, with their bounds; a parameter it does not take is not asked. */
export function paramsOf(info: TypeInfo | null): Partial<Record<Param, TypeParam>> {
  const out: Partial<Record<Param, TypeParam>> = {};
  if (!info) return out;
  for (const p of PARAMS) if (info[p]) out[p] = info[p]!;
  return out;
}

export type TypeProblem = 'type_choose' | 'param_required' | 'param_bounds' | 'param_not_taken' | 'values_required' | 'values_twice' | 'array_not_taken';

/** What is wrong with a column's type for the form, by field ('type', a parameter, 'values', 'array'). */
export function typeProblems(form: TableForm, t: ColumnType, asRead: ColumnType | null): Record<string, TypeProblem> {
  const out: Record<string, TypeProblem> = {};
  // A type kept exactly as it was read needs nothing of the form.
  if (asRead && sameType(t, asRead)) return out;
  const info = typeInfo(form, t);
  if (!info) {
    out.type = 'type_choose';
    return out;
  }
  for (const p of PARAMS) {
    const bound = info[p];
    const v = t[p];
    if (!bound) {
      if (v !== null) out[p] = 'param_not_taken';
    } else if (v === null) {
      if (bound.required) out[p] = 'param_required';
    } else if (!Number.isInteger(v) || v < bound.min || v > bound.max) out[p] = 'param_bounds';
  }
  if (info.values && t.values.length === 0) out.values = 'values_required';
  else if (new Set(t.values).size !== t.values.length) out.values = 'values_twice';
  if (t.array && !info.array) out.array = 'array_not_taken';
  return out;
}

/** A parameter's value kept for a type: only where it takes it, within its bounds. */
function keepParam(v: number | null, p: TypeParam | null): number | null {
  return p && v !== null && v >= p.min && v <= p.max ? v : null;
}

// --- the engine's own choices -------------------------------------------------

/** Whether a field of the column form applies to a column of a class (unknown class: every field). */
export function appliesTo(form: TableForm, key: string, cls: TypeClass | null): boolean {
  const limited = form.column_for[key];
  return !limited || cls === null || limited.includes(cls);
}

/** A field's starting value: its default, a toggle's "false". */
export function fieldStart(f: Field): string {
  if (f.kind === 'toggle') return f.default === 'true' ? 'true' : 'false';
  return f.default ?? '';
}

/** The choices of a set of fields: the values given, every other field at its start. */
export function fieldValues(fields: Field[], given: Record<string, string>): Record<string, string> {
  const out: Record<string, string> = {};
  for (const f of fields) out[f.key] = given[f.key] ?? fieldStart(f);
  return out;
}

/** A column's own choices for its class: those that apply, as given or at their start; none that does not apply. */
export function columnOptions(form: TableForm, cls: TypeClass | null, given: Record<string, string>): Record<string, string> {
  return fieldValues(form.column.filter((f) => appliesTo(form, f.key, cls)), given);
}

/** The class of a column's type, as the form says it; null where the form does not offer it. */
export function classOf(form: TableForm, t: ColumnType): TypeClass | null {
  return typeInfo(form, t)?.class ?? null;
}

/** A column given another type of the form: its parameters, values and array kept where the type takes them; its choices for the new class. */
export function withType(form: TableForm, col: ColumnDef, info: TypeInfo, asRead: ColumnDef | null): ColumnDef {
  // Back to the type it was read with: exactly as read.
  if (asRead && asRead.type.schema === info.schema && asRead.type.name === info.name) {
    return { ...col, type: cloneType(asRead.type), options: columnOptions(form, info.class, { ...asRead.options, ...col.options }) };
  }
  const type: ColumnType = {
    schema: info.schema,
    name: info.name,
    length: keepParam(col.type.length, info.length),
    precision: keepParam(col.type.precision, info.precision),
    scale: keepParam(col.type.scale, info.scale),
    values: info.values ? [...col.type.values] : [],
    array: info.array && col.type.array,
  };
  return { ...col, type, options: columnOptions(form, info.class, col.options) };
}

// --- defaults ------------------------------------------------------------------

/** none: no default; null: NULL; value: a value the driver quotes; expression: the person's text in the engine's SQL. */
export type DefaultChoice = 'none' | 'null' | 'value' | 'expression';
export const DEFAULT_CHOICES: readonly DefaultChoice[] = ['none', 'null', 'value', 'expression'];

export function defaultChoice(d: ColumnDefault | null): DefaultChoice {
  return d === null ? 'none' : d.kind;
}

/** A default of a kind, keeping the text where the kind takes one. */
export function withDefault(choice: DefaultChoice, text: string): ColumnDefault | null {
  if (choice === 'none') return null;
  if (choice === 'null') return { kind: 'null', text: '' };
  return { kind: choice, text };
}

export type DefaultProblem = 'expression_empty' | 'null_not_nullable';

export function defaultProblem(col: ColumnDef): DefaultProblem | null {
  const d = col.default;
  if (!d) return null;
  if (d.kind === 'expression' && d.text.trim() === '') return 'expression_empty';
  if (d.kind === 'null' && !col.nullable) return 'null_not_nullable';
  return null;
}

// --- sameness ----------------------------------------------------------------------

function sameMap(a: Record<string, string> | null | undefined, b: Record<string, string> | null | undefined): boolean {
  const ka = Object.keys(a ?? {});
  const kb = Object.keys(b ?? {});
  return ka.length === kb.length && ka.every((k) => (b ?? {})[k] === (a ?? {})[k]);
}

const sameList = (a: readonly string[], b: readonly string[]) => a.length === b.length && a.every((x, i) => x === b[i]);

export function sameType(a: ColumnType, b: ColumnType): boolean {
  return a.schema === b.schema && a.name === b.name && a.length === b.length && a.precision === b.precision && a.scale === b.scale && sameList(a.values, b.values) && a.array === b.array;
}

function sameDefault(a: ColumnDefault | null, b: ColumnDefault | null): boolean {
  if (a === null || b === null) return a === b;
  return a.kind === b.kind && a.text === b.text;
}

/** Whether two columns are the same in everything a request edits. */
export function sameColumn(a: ColumnDef, b: ColumnDef): boolean {
  return a.name === b.name && sameType(a.type, b.type) && a.nullable === b.nullable && sameDefault(a.default, b.default) && a.comment === b.comment && sameMap(a.options, b.options);
}

function cloneType(t: ColumnType): ColumnType {
  return { ...t, values: [...t.values] };
}

function cloneColumn(c: ColumnDef): ColumnDef {
  return { ...c, type: cloneType(c.type), default: c.default ? { ...c.default } : null, options: { ...c.options } };
}

// --- the staged design ---------------------------------------------------------------

export type RowState = 'read' | 'added' | 'changed' | 'dropped';

/** A column's place among the table's columns: first, or after a column (by its row). */
export type Place = { first: true } | { after: string };

/** One column of the designer: as read (null for an added one), as edited, dropped, its place, the step it was staged at. */
export interface ColRow {
  id: string;
  was: ColumnDef | null;
  now: ColumnDef;
  dropped: boolean;
  place: Place | null;
  seq: number;
}

/** A constraint as the person makes it: its columns by their rows. */
export interface KeyEdit {
  kind: string;
  name: string;
  columns: string[];
  target: Ref | null;
  target_columns: string[];
  on_update: string;
  on_delete: string;
  expression: string;
}

export interface ConRow {
  id: string;
  was: ConstraintDef | null;
  now: KeyEdit;
  dropped: boolean;
  seq: number;
}

export interface PartEdit {
  /** The column's row. */
  column: string;
  descending: boolean;
  length: number | null;
}

export interface IndexEdit {
  name: string;
  unique: boolean;
  parts: PartEdit[];
  condition: string;
  options: Record<string, string>;
}

export interface IdxRow {
  id: string;
  was: IndexDef | null;
  now: IndexEdit;
  dropped: boolean;
  seq: number;
}

/** The step a table-level edit was staged at (0: none). */
export interface TableSeq {
  name: number;
  comment: number;
  options: number;
}

export interface Design {
  /** The table as the designer names it: for a new table its container, and the name ''. */
  ref: Ref;
  /** The table as it was read; null for a new table. */
  read: TableDef | null;
  name: string;
  comment: string;
  options: Record<string, string>;
  tableSeq: TableSeq;
  columns: ColRow[];
  constraints: ConRow[];
  indexes: IdxRow[];
  /** The last step given to an edit. */
  seq: number;
  /** Rows made, for their identifiers. */
  made: number;
}

const colId = (name: string) => `c:${name}`;

/** A new table in a container: no column yet, the table's own choices at their start. */
export function freshDesign(container: string[], form: TableForm): Design {
  return {
    ref: { path: [...container], kind: 'table', name: '' },
    read: null,
    name: '',
    comment: '',
    options: fieldValues(form.table, {}),
    tableSeq: { name: 0, comment: 0, options: 0 },
    columns: [],
    constraints: [],
    indexes: [],
    seq: 0,
    made: 0,
  };
}

/** A table as it was read, nothing staged. */
export function readDesign(ref: Ref, def: TableDef): Design {
  const known = new Set(def.columns.map((c) => c.name));
  const rowOf = (name: string) => (known.has(name) ? colId(name) : `x:${name}`);
  return {
    ref: { path: [...ref.path], kind: ref.kind, name: def.name },
    read: def,
    name: def.name,
    comment: def.comment,
    options: { ...def.options },
    tableSeq: { name: 0, comment: 0, options: 0 },
    columns: def.columns.map((c) => ({ id: colId(c.name), was: c, now: cloneColumn(c), dropped: false, place: null, seq: 0 })),
    constraints: def.constraints.map((k, i) => ({
      id: `k:${i}`,
      was: k,
      now: { kind: k.kind, name: k.name, columns: k.columns.map(rowOf), target: k.target, target_columns: [...k.target_columns], on_update: k.on_update, on_delete: k.on_delete, expression: k.expression },
      dropped: false,
      seq: 0,
    })),
    indexes: def.indexes.map((ix, i) => ({
      id: `i:${i}`,
      was: ix,
      now: { name: ix.name, unique: ix.unique, parts: ix.parts.map((p) => ({ column: rowOf(p.column), descending: p.descending, length: p.length })), condition: ix.condition, options: { ...ix.options } },
      dropped: false,
      seq: 0,
    })),
    seq: 0,
    made: 0,
  };
}

/** The name a column's row has now (its last name), or the name a reference holds for what is not a column of the table. */
export function rowName(d: Design, id: string): string {
  const r = d.columns.find((c) => c.id === id);
  if (r) return r.now.name;
  return id.startsWith('x:') || id.startsWith('c:') ? id.slice(2) : id;
}

export function columnState(r: ColRow): RowState {
  if (!r.was) return 'added';
  if (r.dropped) return 'dropped';
  return !sameColumn(r.was, r.now) || r.place !== null ? 'changed' : 'read';
}

export function constraintState(r: ConRow): RowState {
  if (!r.was) return 'added';
  return r.dropped ? 'dropped' : 'read';
}

export function indexState(r: IdxRow): RowState {
  if (!r.was) return 'added';
  if (r.dropped) return 'dropped';
  return r.now.name !== r.was.name ? 'changed' : 'read';
}

export interface TableChanged {
  name: boolean;
  comment: boolean;
  options: boolean;
}

export function tableChanged(d: Design): TableChanged {
  if (!d.read) return { name: false, comment: false, options: false };
  return { name: d.name !== d.read.name, comment: d.comment !== d.read.comment, options: !sameMap(d.options, d.read.options) };
}

/** How many edits are staged: each table-level edit, and each part added, changed or dropped (a new table: its parts). */
export function stagedCount(d: Design): number {
  const t = tableChanged(d);
  let n = (t.name ? 1 : 0) + (t.comment ? 1 : 0) + (t.options ? 1 : 0);
  n += d.columns.filter((r) => columnState(r) !== 'read').length;
  n += d.constraints.filter((r) => constraintState(r) !== 'read').length;
  n += d.indexes.filter((r) => indexState(r) !== 'read').length;
  return n;
}

// --- edits -----------------------------------------------------------------------------

/** The table's name: for a table that exists, a rename. */
export function setName(d: Design, name: string): Design {
  return stepTable(d, 'name', { ...d, name });
}

export function setComment(d: Design, comment: string): Design {
  return stepTable(d, 'comment', { ...d, comment });
}

export function setOption(d: Design, key: string, value: string): Design {
  return stepTable(d, 'options', { ...d, options: { ...d.options, [key]: value } });
}

/** A table-level edit gets the next step when it starts to differ from what was read. */
function stepTable(before: Design, what: keyof TableSeq, after: Design): Design {
  const was = tableChanged(before)[what];
  const now = tableChanged(after)[what];
  if (!now) return { ...after, tableSeq: { ...after.tableSeq, [what]: 0 } };
  if (was) return after;
  const seq = before.seq + 1;
  return { ...after, seq, tableSeq: { ...after.tableSeq, [what]: seq } };
}

/** Changes rows of one part: a row that starts to differ from what was read gets the next step. */
function stepRows<R extends { id: string; seq: number }>(d: Design, rows: R[], id: string, state: (r: R) => RowState, change: (r: R) => R): { rows: R[]; seq: number } {
  let seq = d.seq;
  const out = rows.map((r) => {
    if (r.id !== id) return r;
    const next = change(r);
    const now = state(next);
    if (now === 'read') return { ...next, seq: 0 };
    if (state(r) === 'read') {
      seq += 1;
      return { ...next, seq };
    }
    return next;
  });
  return { rows: out, seq };
}

/** A new column, last: no name yet, no type chosen, NULL allowed, no default. */
export function addColumn(d: Design): Design {
  const made = d.made + 1;
  const seq = d.seq + 1;
  const now: ColumnDef = { name: '', type: { schema: '', name: '', length: null, precision: null, scale: null, values: [], array: false }, nullable: true, default: null, comment: '', options: {} };
  return { ...d, made, seq, columns: [...d.columns, { id: `n:${made}`, was: null, now, dropped: false, place: null, seq }] };
}

/** Changes a column as edited. */
export function editColumn(d: Design, id: string, change: (c: ColumnDef) => ColumnDef): Design {
  const { rows, seq } = stepRows(d, d.columns, id, columnState, (r) => ({ ...r, now: change(r.now) }));
  return { ...d, columns: rows, seq };
}

/** Gives a column a type of the form. */
export function setColumnType(d: Design, form: TableForm, id: string, info: TypeInfo): Design {
  const row = d.columns.find((r) => r.id === id);
  return editColumn(d, id, (c) => withType(form, c, info, row?.was ?? null));
}

/** Sets a column's place (where the session offers it); null leaves it where it is (an added one last). */
export function setPlace(d: Design, id: string, place: Place | null): Design {
  const { rows, seq } = stepRows(d, d.columns, id, columnState, (r) => ({ ...r, place }));
  return { ...d, columns: rows, seq };
}

export type Part = 'columns' | 'constraints' | 'indexes';

/**
 * Drops a row, or takes its drop back: an added row goes; a row that exists
 * is marked dropped (its edits go with it), or unmarked.
 */
export function toggleDrop(d: Design, part: Part, id: string): Design {
  const flip = <R extends { id: string; was: unknown; dropped: boolean; seq: number }>(rows: R[], reset: (r: R) => R): { rows: R[]; seq: number } => {
    let seq = d.seq;
    const out: R[] = [];
    for (const r of rows) {
      if (r.id !== id) out.push(r);
      else if (r.was === null) continue;
      else if (r.dropped) out.push({ ...r, dropped: false, seq: 0 });
      else {
        seq += 1;
        out.push({ ...reset(r), dropped: true, seq });
      }
    }
    return { rows: out, seq };
  };
  if (part === 'columns') {
    const { rows, seq } = flip(d.columns, (r) => ({ ...r, now: cloneColumn(r.was!), place: null }));
    return { ...d, columns: rows, seq };
  }
  if (part === 'constraints') {
    const { rows, seq } = flip(d.constraints, (r) => r);
    return { ...d, constraints: rows, seq };
  }
  const { rows, seq } = flip(d.indexes, (r) => ({ ...r, now: { ...r.now, name: r.was!.name } }));
  return { ...d, indexes: rows, seq };
}

/** Takes every edit of a row back: an added row goes, a row that exists is as it was read. */
export function revertRow(d: Design, part: Part, id: string): Design {
  if (part === 'columns') {
    return { ...d, columns: d.columns.flatMap((r) => (r.id !== id ? [r] : r.was ? [{ ...r, now: cloneColumn(r.was), dropped: false, place: null, seq: 0 }] : [])) };
  }
  if (part === 'constraints') return { ...d, constraints: d.constraints.flatMap((r) => (r.id !== id ? [r] : r.was ? [{ ...r, dropped: false, seq: 0 }] : [])) };
  return { ...d, indexes: d.indexes.flatMap((r) => (r.id !== id ? [r] : r.was ? [{ ...r, now: { ...r.now, name: r.was.name }, dropped: false, seq: 0 }] : [])) };
}

export type KeyKind = 'primary' | 'unique' | 'foreign' | 'check';

/** A new constraint of a kind, staged with nothing in it yet. */
export function addConstraint(d: Design, kind: KeyKind): Design {
  const made = d.made + 1;
  const seq = d.seq + 1;
  const now: KeyEdit = { kind, name: '', columns: [], target: null, target_columns: [], on_update: '', on_delete: '', expression: '' };
  return { ...d, made, seq, constraints: [...d.constraints, { id: `n:${made}`, was: null, now, dropped: false, seq }] };
}

/** Changes an added constraint (a constraint that exists is only dropped). */
export function editConstraint(d: Design, id: string, change: (k: KeyEdit) => KeyEdit): Design {
  return { ...d, constraints: d.constraints.map((r) => (r.id === id && r.was === null ? { ...r, now: change(r.now) } : r)) };
}

/** A new index, staged with the index form's choices at their start. */
export function addIndex(d: Design, form: TableForm): Design {
  const made = d.made + 1;
  const seq = d.seq + 1;
  const now: IndexEdit = { name: '', unique: false, parts: [], condition: '', options: fieldValues(form.index, {}) };
  return { ...d, made, seq, indexes: [...d.indexes, { id: `n:${made}`, was: null, now, dropped: false, seq }] };
}

/** Changes an added index. */
export function editIndex(d: Design, id: string, change: (ix: IndexEdit) => IndexEdit): Design {
  return { ...d, indexes: d.indexes.map((r) => (r.id === id && r.was === null ? { ...r, now: change(r.now) } : r)) };
}

/** Renames an index that exists (where the session renames indexes). */
export function renameIndex(d: Design, id: string, name: string): Design {
  const { rows, seq } = stepRows(d, d.indexes, id, indexState, (r) => (r.was ? { ...r, now: { ...r.now, name } } : r));
  return { ...d, indexes: rows, seq };
}

/** The columns a key, an index or a place may name now: those not dropped, in the designer's order. */
export function columnChoices(d: Design): Array<{ id: string; name: string }> {
  return d.columns.filter((r) => !r.dropped).map((r) => ({ id: r.id, name: r.now.name }));
}

// --- what is wrong before a plan --------------------------------------------------------

export type ProblemKey =
  | 'name_empty'
  | 'no_columns'
  | 'nothing'
  | TypeProblem
  | DefaultProblem
  | 'columns_none'
  | 'target_none'
  | 'target_columns'
  | 'parts_none';

/** A problem the page sees before it asks for a plan, at its part, row and field. */
export interface Problem {
  part: 'table' | Part;
  id: string | null;
  field: string;
  problem: ProblemKey;
}

function columnProblems(form: TableForm, r: ColRow): Problem[] {
  const out: Problem[] = [];
  const at = (field: string, problem: ProblemKey) => out.push({ part: 'columns', id: r.id, field, problem });
  if (r.now.name === '') at('name', 'name_empty');
  for (const [field, p] of Object.entries(typeProblems(form, r.now.type, r.was?.type ?? null))) at(field, p);
  const dp = defaultProblem(r.now);
  if (dp) at('default', dp);
  return out;
}

function keyProblems(r: ConRow): Problem[] {
  const out: Problem[] = [];
  const at = (field: string, problem: ProblemKey) => out.push({ part: 'constraints', id: r.id, field, problem });
  const k = r.now;
  if (k.kind === 'check') {
    if (k.expression.trim() === '') at('expression', 'expression_empty');
    return out;
  }
  if (k.columns.length === 0) at('columns', 'columns_none');
  if (k.kind === 'foreign') {
    if (!k.target) at('target', 'target_none');
    else if (k.target_columns.length !== k.columns.length) at('target_columns', 'target_columns');
  }
  return out;
}

/** What must be fixed before a plan is asked for. */
export function problemsOf(d: Design, form: TableForm): Problem[] {
  const out: Problem[] = [];
  if (d.name === '') out.push({ part: 'table', id: null, field: 'name', problem: 'name_empty' });
  if (!d.read && d.columns.length === 0) out.push({ part: 'columns', id: null, field: '', problem: 'no_columns' });
  for (const r of d.columns) if (!r.dropped && columnState(r) !== 'read') out.push(...columnProblems(form, r));
  for (const r of d.constraints) if (r.was === null) out.push(...keyProblems(r));
  for (const r of d.indexes) {
    if (r.was === null && r.now.parts.length === 0) out.push({ part: 'indexes', id: r.id, field: 'parts', problem: 'parts_none' });
    if (r.was !== null && !r.dropped && r.now.name === '') out.push({ part: 'indexes', id: r.id, field: 'name', problem: 'name_empty' });
  }
  return out;
}

// --- the request ---------------------------------------------------------------------------

/** Which edit an operation of the request came from: its part and row (null for the table itself). */
export interface OpSource {
  part: 'table' | Part;
  id: string | null;
}

export type Built =
  | { ok: true; body: TablePlanBody; sources: OpSource[] }
  | { ok: false; problems: Problem[] };

/** A column as a request gives it: what the person edits, nothing the engine computes or keeps of its own. */
function columnWire(c: ColumnDef): ColumnDef {
  return { name: c.name, type: cloneType(c.type), nullable: c.nullable, default: c.default ? { ...c.default } : null, comment: c.comment, options: { ...c.options } };
}

/** A constraint as a request gives it: only the fields its kind takes. */
function keyWire(k: KeyEdit, names: (id: string) => string): ConstraintDef {
  const base: ConstraintDef = { kind: k.kind, name: k.name, columns: [], target: null, target_columns: [], on_update: '', on_delete: '', expression: '' };
  if (k.kind === 'check') return { ...base, expression: k.expression };
  base.columns = k.columns.map(names);
  if (k.kind === 'foreign') return { ...base, target: k.target ? { path: [...k.target.path], kind: k.target.kind, name: k.target.name } : null, target_columns: [...k.target_columns], on_update: k.on_update, on_delete: k.on_delete };
  return base;
}

function indexWire(ix: IndexEdit, names: (id: string) => string, offers: Offers): IndexDef {
  return {
    name: ix.name,
    unique: ix.unique,
    parts: ix.parts.map((p) => ({ column: names(p.column), descending: p.descending, length: offers.prefix ? p.length : null })),
    condition: offers.condition ? ix.condition : '',
    options: { ...ix.options },
  };
}

/** One operation before it is placed: its step, its order within the step, and how it is written once names are known. */
interface Pending {
  seq: number;
  sub: number;
  source: OpSource;
  write: (names: (id: string) => string) => TableOp;
}

/**
 * The request for the staged edits, or what must be fixed first. The
 * operations go in the order the edits were made (their steps); a rename of
 * the table goes last, and a constraint or index dropped and made again in
 * one edit is dropped first.
 */
export function buildRequest(d: Design, form: TableForm, offers: Offers, acknowledged: string): Built {
  const problems = problemsOf(d, form);
  if (problems.length > 0) return { ok: false, problems };
  if (!d.read) return buildNew(d, offers, acknowledged);
  const read = d.read;
  const pending: Pending[] = [];
  const t = tableChanged(d);
  if (t.comment) pending.push({ seq: d.tableSeq.comment, sub: 0, source: { part: 'table', id: null }, write: () => ({ kind: 'table_comment', comment: d.comment, was_comment: read.comment }) });
  if (t.options) pending.push({ seq: d.tableSeq.options, sub: 0, source: { part: 'table', id: null }, write: () => ({ kind: 'table_options', options: { ...d.options }, was_options: { ...read.options } }) });
  if (t.name) pending.push({ seq: Number.POSITIVE_INFINITY, sub: 0, source: { part: 'table', id: null }, write: () => ({ kind: 'rename_table', name: d.name }) });
  for (const r of d.columns) {
    const state = columnState(r);
    const source: OpSource = { part: 'columns', id: r.id };
    if (state === 'added') {
      pending.push({ seq: r.seq, sub: 0, source, write: (names) => ({ kind: 'add_column', column: columnWire(r.now), ...placeWire(r.place, names) }) });
    } else if (state === 'dropped') {
      pending.push({ seq: r.seq, sub: 0, source, write: () => ({ kind: 'drop_column', was_column: r.was! }) });
    } else if (state === 'changed') {
      const onlyName = r.place === null && sameColumn({ ...r.now, name: r.was!.name }, r.was!);
      pending.push({
        seq: r.seq,
        sub: 0,
        source,
        write: (names) => (onlyName ? { kind: 'rename_column', was_column: r.was!, name: r.now.name } : { kind: 'change_column', was_column: r.was!, column: columnWire(r.now), ...placeWire(r.place, names) }),
      });
    }
  }
  for (const r of d.constraints) {
    const state = constraintState(r);
    const source: OpSource = { part: 'constraints', id: r.id };
    if (state === 'added') pending.push({ seq: r.seq, sub: 1, source, write: (names) => ({ kind: 'add_constraint', constraint: keyWire(r.now, names) }) });
    else if (state === 'dropped') pending.push({ seq: r.seq, sub: 0, source, write: () => ({ kind: 'drop_constraint', was_constraint: r.was! }) });
  }
  for (const r of d.indexes) {
    const state = indexState(r);
    const source: OpSource = { part: 'indexes', id: r.id };
    if (state === 'added') pending.push({ seq: r.seq, sub: 1, source, write: (names) => ({ kind: 'make_index', index: indexWire(r.now, names, offers) }) });
    else if (state === 'dropped') pending.push({ seq: r.seq, sub: 0, source, write: () => ({ kind: 'drop_index', was_index: r.was! }) });
    else if (state === 'changed') pending.push({ seq: r.seq, sub: 0, source, write: () => ({ kind: 'rename_index', was_index: r.was!, name: r.now.name }) });
  }
  if (pending.length === 0) return { ok: false, problems: [{ part: 'table', id: null, field: '', problem: 'nothing' }] };
  pending.sort((a, b) => a.seq - b.seq || a.sub - b.sub);
  // Where each column's own operation stands in the request.
  const at = new Map<string, number>();
  pending.forEach((p, i) => {
    if (p.source.part === 'columns' && p.source.id) at.set(p.source.id, i);
  });
  const ops = pending.map((p, i) =>
    p.write((id) => {
      const row = d.columns.find((c) => c.id === id);
      if (!row) return rowName(d, id);
      const own = at.get(id);
      // Before the column's own operation it has the name it was read with.
      return own !== undefined && own < i ? row.now.name : (row.was?.name ?? row.now.name);
    }),
  );
  return { ok: true, body: { table: { path: [...d.ref.path], kind: 'table', name: read.name }, ops, acknowledged }, sources: pending.map((p) => p.source) };
}

function placeWire(place: Place | null, names: (id: string) => string): { place?: { first: boolean; after: string } } {
  if (!place) return {};
  return 'first' in place ? { place: { first: true, after: '' } } : { place: { first: false, after: names(place.after) } };
}

/** A new table: one operation with every part in it, each column named as it is. */
function buildNew(d: Design, offers: Offers, acknowledged: string): Built {
  const names = (id: string) => rowName(d, id);
  const table: TableDef = {
    name: d.name,
    columns: d.columns.map((r) => columnWire(r.now)),
    constraints: d.constraints.map((r) => keyWire(r.now, names)),
    indexes: d.indexes.map((r) => indexWire(r.now, names, offers)),
    comment: d.comment,
    options: { ...d.options },
  };
  return {
    ok: true,
    body: { table: { path: [...d.ref.path], kind: 'table', name: d.name }, ops: [{ kind: 'make_table', table }], acknowledged },
    sources: [{ part: 'table', id: null }],
  };
}

/** The request for a drop or an emptying of a table, carrying the table as it was read. */
export function wholeTableBody(ref: Ref, kind: 'drop_table' | 'truncate_table', asRead: TableDef, acknowledged: string): TablePlanBody {
  return { table: { path: [...ref.path], kind: 'table', name: ref.name }, ops: [{ kind, was_table: asRead }], acknowledged };
}

/** The request for a rename of a table. */
export function renameBody(ref: Ref, name: string, acknowledged: string): TablePlanBody {
  return { table: { path: [...ref.path], kind: 'table', name: ref.name }, ops: [{ kind: 'rename_table', name }], acknowledged };
}

// --- what the staged edits were, said back ----------------------------------------------------

/** One staged edit in words: what kind of part, its name, and what was done to it. */
export interface EditLine {
  part: 'table' | 'name' | 'comment' | 'options' | Part;
  name: string;
  state: RowState;
}

/** The staged edits, in the order they were made: listed when a table changed elsewhere, so they can be made again. */
export function editLines(d: Design): EditLine[] {
  const out: Array<EditLine & { seq: number }> = [];
  const t = tableChanged(d);
  if (t.name) out.push({ part: 'name', name: d.name, state: 'changed', seq: d.tableSeq.name });
  if (t.comment) out.push({ part: 'comment', name: '', state: 'changed', seq: d.tableSeq.comment });
  if (t.options) out.push({ part: 'options', name: '', state: 'changed', seq: d.tableSeq.options });
  for (const r of d.columns) {
    const s = columnState(r);
    if (s !== 'read') out.push({ part: 'columns', name: s === 'dropped' ? r.was!.name : r.now.name, state: s, seq: r.seq });
  }
  for (const r of d.constraints) {
    const s = constraintState(r);
    if (s !== 'read') out.push({ part: 'constraints', name: r.was?.name ?? r.now.name, state: s, seq: r.seq });
  }
  for (const r of d.indexes) {
    const s = indexState(r);
    if (s !== 'read') out.push({ part: 'indexes', name: s === 'dropped' ? r.was!.name : r.now.name, state: s, seq: r.seq });
  }
  return out.sort((a, b) => a.seq - b.seq).map((l) => ({ part: l.part, name: l.name, state: l.state }));
}

// --- what a plan destroys ---------------------------------------------------------------------------

export type Destroyed = { what: 'table' | 'rows' | 'column' | 'constraint' | 'index'; name: string } | { what: 'values'; name: '' };

/**
 * What the confirmation names as destroyed: from the request, the table, its
 * rows, a column with its values, a constraint, an index; and, where the plan
 * has a statement that destroys though no operation drops anything (a column's
 * type that may not hold every value), the values that may be lost.
 */
export function destroyedBy(body: TablePlanBody, statementEffects: readonly string[]): Destroyed[] {
  const out: Destroyed[] = [];
  for (const op of body.ops) {
    if (op.kind === 'drop_table') out.push({ what: 'table', name: body.table.name });
    else if (op.kind === 'truncate_table') out.push({ what: 'rows', name: body.table.name });
    else if (op.kind === 'drop_column' && op.was_column) out.push({ what: 'column', name: op.was_column.name });
    else if (op.kind === 'drop_constraint' && op.was_constraint) out.push({ what: 'constraint', name: op.was_constraint.name });
    else if (op.kind === 'drop_index' && op.was_index) out.push({ what: 'index', name: op.was_index.name });
  }
  const destroys = statementEffects.filter((e) => e === 'destructive' || e === 'unknown').length;
  if (destroys > out.length) out.push({ what: 'values', name: '' });
  return out;
}

// --- the keyboard in the designer's grids -----------------------------------------------------------

export type DesignKey = { kind: 'edit' } | { kind: 'toggle' } | { kind: 'add' } | { kind: 'drop' } | { kind: 'revert' };

/**
 * The keys that change a grid's rows, the data grid's way (lib/gridkeys.ts):
 * F2 and Enter edit the current cell (a toggle flips), Space flips a toggle,
 * Insert adds a row, Delete marks the row dropped or takes the drop back
 * (an added row goes), Ctrl+Z takes back every edit of the row. Moving is
 * gridMove's. Alt and Cmd leave every key to the browser.
 */
export function designKey(key: string, mods: { shift: boolean; ctrl: boolean; alt: boolean; meta: boolean }, toggleCell: boolean): DesignKey | null {
  if (mods.alt || mods.meta) return null;
  if (mods.ctrl) return key === 'z' || key === 'Z' ? { kind: 'revert' } : null;
  if (mods.shift) return null;
  if (key === 'F2' || key === 'Enter') return toggleCell ? { kind: 'toggle' } : { kind: 'edit' };
  if (key === ' ' && toggleCell) return { kind: 'toggle' };
  if (key === 'Insert') return { kind: 'add' };
  if (key === 'Delete') return { kind: 'drop' };
  return null;
}

/** The values of an enum or a set as typed, one a line: blank lines are not values. */
export function valuesOfText(text: string): string[] {
  return text.split(/\r?\n/).filter((v) => v !== '');
}

/** A parameter typed as text: null when empty, NaN when not a whole number (a problem shown at the field). */
export function paramOfText(text: string): number | null {
  const s = text.trim();
  if (s === '') return null;
  return /^\d+$/.test(s) ? Number(s) : Number.NaN;
}
