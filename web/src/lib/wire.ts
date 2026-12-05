// The JSON shapes of the program's API, as internal/core/httpapi/wire.go and
// routes.go write and read them. Field names are part of the API.

export interface State {
  product: string;
  version: string;
  setup_required: boolean;
  signed_in: boolean;
  languages: string[];
  /** Seconds the sign-in lasts without a presence report; 0 when not signed in. */
  idle_remaining_seconds: number;
}

export type FieldKind = 'text' | 'number' | 'secret' | 'choice' | 'toggle' | 'path';

export interface Choice {
  value: string;
  /** A key into the drivers' texts. */
  label: string;
}

export interface Field {
  key: string;
  kind: FieldKind;
  /** Keys into the drivers' texts. */
  label: string;
  help: string;
  required: boolean;
  default: string;
  choices: Choice[];
  shown_when: { key: string; values: string[] } | null;
}

export type Support = 'supported' | 'not_supported' | 'differs';

export interface Feature {
  id: string;
  support: Support;
  note: string;
}

export interface Level {
  kind: string;
  /** A key into the drivers' texts. */
  title: string;
}

export interface Driver {
  id: string;
  name: string;
  levels: Level[];
  form: Field[];
  features: Feature[];
  own_features: { id: string; title: string; note: string }[];
}

export interface Connection {
  id: string;
  name: string;
  /** The stored version; an edit names the version it was made from. */
  version: number;
  driver: string;
  values: Record<string, string>;
  secrets_set: string[];
}

export interface Server {
  product: string;
  version: string;
  user: string;
}

export interface Opened {
  server: Server;
  features: Feature[];
  levels: Level[];
  /** The saved connection as the program opened it (no secret); what the page names. */
  connection?: Connection | null;
}

/** Where a statement would run, as the server said at the moment of asking. */
export interface ConfirmPlace {
  /** The same levels as a console's path; [] when there is none (no default database). */
  path: string[];
  /** The order an unqualified name is looked up in, where the engine has one; else []. */
  search: string[];
  /** The user the server checks rights for now. */
  user: string;
}

/**
 * Why the place is not known: not_now (the server cannot be asked in the
 * console's present state), error (it did not answer), other (a reason this
 * page does not know).
 */
export type PlaceUnknown = 'not_now' | 'error' | 'other';

/** What a confirmation's statements would run on, as the page keeps it. */
export interface ConfirmTarget {
  /** The saved connection as the console's open work was opened with it. */
  connection: Connection | null;
  /** Where the console was opened; [] at the top. */
  openedPath: string[];
  /** Where a statement would run now; null when not known. */
  place: ConfirmPlace | null;
  /** Why the place is not known; null exactly when it is known. */
  placeUnknown: PlaceUnknown | null;
}

/** The target as the program sends it with a 409 confirmation_required. */
export interface ConfirmTargetWire {
  connection?: Connection | null;
  opened_path?: string[];
  place?: { path?: unknown; search?: unknown; user?: unknown };
  place_unknown?: string;
}

export interface DbObject {
  name: string;
  kind: string;
  container: boolean;
  comment: string;
  /** The comment is only the beginning of the stored one (a later contract round; absent today). */
  comment_cut?: boolean;
}

/** A listing (POST .../list). more: the container holds more entries than are shown. */
export interface ListAnswer {
  objects: DbObject[];
  more?: boolean;
}

export interface Ref {
  path: string[];
  kind: string;
  name: string;
}

export type TypeClass =
  | 'other' | 'text' | 'integer' | 'decimal' | 'float' | 'boolean' | 'date' | 'time' | 'datetime'
  | 'datetime_zone' | 'interval' | 'binary' | 'json' | 'uuid' | 'enum' | 'set' | 'array';

export interface Column {
  name: string;
  type: string;
  class: TypeClass;
  nullable: boolean;
  default: string | null;
  generated: boolean;
  choices: string[];
  comment: string;
  /**
   * The cut flags of a later contract round (absent today): the text, or the
   * list of choices, is only the beginning of the engine's.
   */
  type_cut?: boolean;
  default_cut?: boolean;
  comment_cut?: boolean;
  choices_cut?: boolean;
  /**
   * The filter operators a read accepts on the column, and whether it may sort
   * by it (a later contract round; absent today, when every operator is
   * offered and a refusal is explained as the program answers it).
   */
  filters?: Operator[];
  sortable?: boolean;
}

export interface Cell {
  null: boolean;
  text: string;
  binary: boolean;
  /** The full length of the value in bytes. */
  size: number;
  truncated: boolean;
}

export interface Described {
  columns: Column[];
  key: string[];
  comment: string;
}

export interface ReadAnswer {
  columns: Column[];
  rows: Cell[][];
  more: boolean;
  /** Where the next page starts: the offset asked plus the rows received. */
  next_offset?: number;
  /** The page holds fewer rows than asked because their data is large. */
  size_limited?: boolean;
}

export type Operator =
  | 'eq' | 'ne' | 'lt' | 'le' | 'gt' | 'ge' | 'contains' | 'starts_with' | 'is_null' | 'is_not_null';

export interface Condition {
  column: string;
  op: Operator;
  value: string;
}

export interface Order {
  column: string;
  descending: boolean;
}

export interface CountAnswer {
  rows: number;
  estimated: boolean;
}

export interface ActivityEntry {
  id: string;
  user: string;
  container: string;
  statement: string;
  /** The statement is only the beginning of the server's text (a later contract round; absent today). */
  statement_cut?: boolean;
  since: string;
  own: boolean;
}

export type Effect = 'unknown' | 'read' | 'write' | 'structure' | 'destructive' | 'transaction' | 'session';

export interface Statement {
  text: string;
  offset: number;
  effect: Effect;
  /** In a confirmation: the statement's number in the script, from 1. */
  index?: number;
}

export interface ErrorBody {
  code: string;
  message: string;
  state: string;
  position: number;
  /** The request field the error is about (invalid_request, secret_required). */
  field?: string;
  retry_after_seconds?: number;
  /**
   * With a value that is too long: the bound passed, in bytes (a name's in
   * characters); with store_full, the bound that bound names.
   */
  limit?: number;
  /** With store_full only: "count" (limit is the number of connections) or "size" (limit is in bytes). */
  bound?: string;
}

export interface ResultSet {
  /** null for a result that carries no rows. */
  columns: Column[] | null;
  rows: Cell[][];
  more: boolean;
  /** -1 when the engine does not say. */
  affected: number;
  messages: string[];
}

export interface StatementResult {
  statement: Statement;
  sets: ResultSet[];
  error: ErrorBody | null;
}

export interface RunAnswer {
  /** The number of statements the script was cut into; those after the last result did not run. */
  statements?: number;
  results: StatementResult[];
  in_transaction: boolean;
}

export interface ConsoleStatus {
  running: boolean;
  in_transaction: boolean;
}
