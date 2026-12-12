// The JSON shapes of the routes that change a table's structure, as
// internal/core/httpapi/tables.go writes and reads them: the form
// (POST .../tables/form), the table as it is now (POST .../tables/describe),
// a plan (POST .../tables/plan) and its run by identifier (POST .../tables/run).
// Field names are part of the API. The program refuses a field it does not
// know, so a request holds only the fields of its operation's kind.

import type { Caution, Effect, Field, Ref, TypeClass } from './wire.ts';

/** One parameter a type takes, with its bounds. */
export interface TypeParam {
  min: number;
  max: number;
  required: boolean;
}

/** One type of a form: of the engine's catalogue (schema ""), or one the database holds (own). */
export interface TypeInfo {
  schema: string;
  name: string;
  class: TypeClass;
  own: boolean;
  length: TypeParam | null;
  precision: TypeParam | null;
  scale: TypeParam | null;
  /** The type takes a list of values (an enum, a set). */
  values: boolean;
  /** A column may be an array of the type. */
  array: boolean;
}

/** What a form of a table needs (engine.TableForm). */
export interface TableForm {
  types: TypeInfo[];
  /** The database holds more types than the form lists. */
  types_cut: boolean;
  /** The engine's own choices for a table, a column and an index: choices and toggles. */
  table: Field[];
  column: Field[];
  index: Field[];
  /** For a key of column: the classes of type the field applies to; a key not named applies to every column. */
  column_for: Record<string, string[]>;
  /** The actions a foreign key may take. */
  actions: string[];
}

export interface ColumnType {
  schema: string;
  name: string;
  length: number | null;
  precision: number | null;
  scale: number | null;
  values: string[];
  array: boolean;
}

export type DefaultKind = 'value' | 'expression' | 'null';

export interface ColumnDefault {
  kind: DefaultKind;
  text: string;
}

export interface ColumnDef {
  name: string;
  type: ColumnType;
  nullable: boolean;
  default: ColumnDefault | null;
  comment: string;
  options: Record<string, string>;
  /** As read: the expression of a column the engine computes; a request leaves it out. */
  generated?: string | null;
  /** As read: the engine's own words for what the tool does not edit; a request leaves it out. */
  extra?: string;
}

export interface ConstraintDef {
  /** primary, unique, foreign, check, or (as read) other. */
  kind: string;
  name: string;
  columns: string[];
  target: Ref | null;
  target_columns: string[];
  on_update: string;
  on_delete: string;
  expression: string;
  /** As read: the engine's own text of it; a request leaves it out. */
  definition?: string;
}

export interface IndexPart {
  column: string;
  descending: boolean;
  length: number | null;
  /** As read: an expression the engine indexes in place of a column; a request leaves it out. */
  expression?: string;
}

export interface IndexDef {
  name: string;
  unique: boolean;
  parts: IndexPart[];
  condition: string;
  options: Record<string, string>;
  /** As read: the engine's own text of it; a request leaves it out. */
  definition?: string;
}

export interface TableDef {
  name: string;
  columns: ColumnDef[];
  constraints: ConstraintDef[];
  indexes: IndexDef[];
  comment: string;
  options: Record<string, string>;
}

export type TableOpKind =
  | 'make_table'
  | 'rename_table'
  | 'drop_table'
  | 'truncate_table'
  | 'table_comment'
  | 'table_options'
  | 'add_column'
  | 'drop_column'
  | 'rename_column'
  | 'change_column'
  | 'add_constraint'
  | 'drop_constraint'
  | 'make_index'
  | 'drop_index'
  | 'rename_index';

export interface ColumnPlace {
  first: boolean;
  after: string;
}

/** One operation: its kind and only the fields its kind uses. */
export interface TableOp {
  kind: TableOpKind;
  table?: TableDef;
  name?: string;
  was_table?: TableDef;
  comment?: string;
  was_comment?: string;
  options?: Record<string, string>;
  was_options?: Record<string, string>;
  column?: ColumnDef;
  was_column?: ColumnDef;
  place?: ColumnPlace;
  constraint?: ConstraintDef;
  was_constraint?: ConstraintDef;
  index?: IndexDef;
  was_index?: IndexDef;
}

/** POST .../tables/plan's body. */
export interface TablePlanBody {
  table: Ref;
  ops: TableOp[];
  acknowledged: string;
}

export interface TableStatement {
  text: string;
  effect: Effect;
  params: unknown[];
}

/** POST .../tables/plan's answer: the plan as the person is shown it. */
export interface TablePlan {
  plan: string;
  expires_in_seconds: number;
  table: Ref | null;
  statements: TableStatement[];
  all_or_nothing: boolean;
  /** Text keys of the connection's driver. */
  notes: string[];
  caution: Caution | null;
  /** The plan's window is the tool's confirmation of a change that destroys data. */
  confirms: boolean;
}

/** POST .../tables/run's answer: what to read again. */
export interface TableResult {
  /** The place in the tree that lists the table. */
  container: string[];
  /** The table as it is named now; null after a drop. */
  table: Ref | null;
  warnings: string[];
  warnings_cut: boolean;
}

export const TABLE_FORM_PATH = '/tables/form';
export const TABLE_DESCRIBE_PATH = '/tables/describe';
export const TABLE_PLAN_PATH = '/tables/plan';
export const TABLE_RUN_PATH = '/tables/run';
