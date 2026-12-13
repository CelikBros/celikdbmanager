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
  /**
   * While setup is required: whether a setup made from this page needs the
   * one-time setup code (decided by the program for each request:
   * internal/core/httpapi/setup.go). An older program does not say: the code
   * is asked.
   */
  setup_code_required?: boolean;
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
  /**
   * True on the one field whose value names the database the connection
   * signs in to (its default when empty); absent on every other field. A
   * connection whose driver's form has none signs in to no database of its own.
   */
  database?: boolean;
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
  /** The sections the driver declares (an older program sends none). */
  sections?: SectionInfo[];
  /** The driver's own kinds of object, with the keys of their texts. */
  own_kinds?: OwnKind[];
}

/** One of a driver's own words of a word column, with the key of its text. */
export interface Word {
  word: string;
  title: string;
}

/** The kind of a section's cell or a fact's value (internal/engine/structure.go, CellKind). */
export type CellKind = 'text' | 'code' | 'number' | 'bytes' | 'flag' | 'names' | 'ref' | 'word' | 'time';

/**
 * One column of a section: its key in every row's cells, the kind of its
 * cells, the key of its title for a column of the driver's own ("" for a
 * shared column, whose title is the screens' own), and the driver's own words
 * of a word column.
 */
export interface SectionColumn {
  key: string;
  kind: CellKind;
  title: string;
  words: Word[];
}

/** One section a driver declares: its feature, its title's key ("" for a shared one), its kinds, its columns in order. */
export interface SectionInfo {
  id: string;
  title: string;
  kinds: string[];
  columns: SectionColumn[];
}

/** A driver's own kind: the keys of the texts for one object of it and for the tree's group of them. */
export interface OwnKind {
  kind: string;
  title: string;
  group: string;
}

/** POST .../kinds: the groups of one container, in the driver's order, with their counts (0 included). */
export interface KindsAnswer {
  kinds: { kind: string; count: number }[];
  cut: boolean;
}

/** One section an object has; count null: not counted (shown without a number, never as 0). */
export interface OutlinePart {
  section: string;
  count: number | null;
}

/** POST .../outline: the sections one object has, in the driver's order. */
export interface OutlineAnswer {
  parts: OutlinePart[];
  cut: boolean;
}

/** One value of a section or of a fact; fields that are absent are empty, false or null. */
export interface SectionCell {
  null?: boolean;
  text?: string;
  cut?: boolean;
  flag?: boolean;
  names?: string[];
  names_cut?: boolean;
  ref?: Ref;
}

/**
 * One fact of an object: its key, the kind of its value, the key of its title
 * for a fact of the driver's own ("" for a shared one), whether the heading
 * shows it, and why the value is null when the engine has one it could not
 * give (locked, time_limit, denied, or the key of a text of the driver's).
 */
export interface Fact {
  key: string;
  kind: CellKind;
  title: string;
  value: SectionCell;
  heading: boolean;
  note: string;
}

export interface FactsAnswer {
  facts: Fact[];
  cut: boolean;
}

/** One row of a section: its key (the next page starts after it) and its cells by column key. */
export interface SectionRow {
  key: string;
  cells: Record<string, SectionCell>;
}

/** POST .../section: one page; more: rows follow the last one. */
export interface SectionAnswer {
  rows: SectionRow[];
  more: boolean;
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
  /**
   * What a description adds (a read's and a console's columns leave them
   * empty): how the engine numbers the column ("", always, by_default, auto);
   * a generated column's expression (null otherwise), cut and flagged, and
   * whether its values are stored; its collation and character set ("" where
   * it has none); the keys it takes part in, at most 8, and whether there are
   * more.
   */
  identity?: string;
  expression?: string | null;
  expression_cut?: boolean;
  stored?: boolean;
  collation?: string;
  charset?: string;
  keys?: ColumnKey[];
  keys_cut?: boolean;
  /**
   * What a change may give the column, in a description of a connection that
   * offers changes; null (or absent) otherwise, and in a read's columns.
   */
  settable?: Settable | null;
}

/** What a change may give a column: a value of its own in an insert, in a change, and as text (else only NULL). */
export interface Settable {
  insert: boolean;
  update: boolean;
  text: boolean;
}

/**
 * Whether the rows of a described relation can be changed: reason is a text
 * key of the driver, set where a kind is not offered; notes are text keys
 * every plan of a change of the relation carries.
 */
export interface Editing {
  insert: boolean;
  update: boolean;
  delete: boolean;
  reason: string;
  notes: string[];
}

/** One key a column takes part in; for a foreign key the table it points at and the column of it this one matches. */
export interface ColumnKey {
  kind: 'primary' | 'unique' | 'foreign' | string;
  constraint: string;
  target: Ref | null;
  target_column: string;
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
  /**
   * Reading the rows may run, with the reader's rights, code that other
   * accounts wrote: the rows are read, and counted exactly, only with this
   * caution's token as "acknowledged". null (or absent from an older
   * program) when nothing is asked.
   */
  caution?: Caution | null;
  /** Whether rows can be changed; null (or absent) where the connection offers no changes. */
  editing?: Editing | null;
}

/** POST .../describe's caution, and the one a refused read or count carries (internal/core/httpapi, wire.go). */
export interface Caution {
  /** The accounts whose code the read may run, as the engine writes them; at most a bound of them. */
  owners: string[];
  /** There are more accounts than owners names. */
  owners_cut: boolean;
  /** A text key of the connection's driver, shown in the person's language. */
  reason: string;
  /** What a read or a count sends back as "acknowledged" once the person has accepted the caution. */
  token: string;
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
  /** With caution only: the caution that refused the read or count, as it stands now. */
  caution?: Caution;
  /**
   * Words a screen chooses its guidance by (lower-case letters and "_"): with
   * connection_busy, what holds the sign-in's connections (console_transaction,
   * console, request); with privileged_user, each way the database user's
   * rights reach further, in the driver's words.
   */
  details?: string[];
  /**
   * With an invalid_request about one entry of a list of a change's plan
   * (field "rows" or "set"): its place in the list, from 0.
   */
  index?: number;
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

// Changes of rows (internal/core/httpapi/change.go): plan, show, run.

export type ChangeKind = 'insert' | 'update' | 'delete';

/** A value the page read of one column of a row, in the cell's shape, named by its column. */
export interface RowValue {
  column: string;
  null: boolean;
  text: string;
  binary: boolean;
  size: number;
  truncated: boolean;
}

/** What a change gives one column: NULL, or a text (bytes as hexadecimal digits). */
export interface ChangeInput {
  column: string;
  null: boolean;
  default: boolean;
  text: string;
}

/** POST .../changes/plan's body. */
export interface ChangeBody {
  relation: Ref;
  kind: ChangeKind;
  rows: { values: RowValue[] }[];
  set: ChangeInput[];
  acknowledged: string;
}

/** One parameter of a planned statement, in the order of its placeholders. */
export interface PlanParam {
  column: string;
  /** value, key, read, read_start, read_length. */
  role: string;
  null: boolean;
  text: string;
}

export interface PlannedStatement {
  /** Exactly what is sent to the engine, with its placeholders. */
  text: string;
  effect: Effect;
  params: PlanParam[];
}

/** POST .../changes/plan's answer: the plan as the person is shown it. */
export interface Plan {
  plan: string;
  expires_in_seconds: number;
  kind: ChangeKind;
  relation: Ref;
  rows: number;
  statements: PlannedStatement[];
  all_or_nothing: boolean;
  /** Text keys of the connection's driver. */
  notes: string[];
  /** The caution the request acknowledged, or null. */
  caution: Caution | null;
  /** The plan's window is the tool's confirmation of a destructive change. */
  confirms: boolean;
}

/** POST .../changes/run's answer. */
export interface ChangeAnswer {
  kind: ChangeKind;
  columns: Column[];
  /** The row after an insert or a change; null after a delete or where it could not be read back. */
  row: Cell[] | null;
  deleted: number;
}
