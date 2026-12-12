// Where a new SQL console opens, and how the screens name where it was opened,
// from what the connection's driver answers and nothing else.
//
// Whether a connection signs in to a database of its own is the driver's
// answer: its connection form marks the one field whose value names that
// database (Field.database, the program's engine.Field.Database), its default
// standing in when the value is empty. A form with no such field, or with the
// field and neither a value nor a default, signs in to none: a statement of a
// console opened there without a place has no database until it names one.
// The page never asks which engine that is.
//
// In a sign-in held to a list of databases (the panel way: the program's state
// answer hands the list to the page, lib/way.ts, the database the panel opened
// the window for first), a console opened without a place, on a connection
// that signs in to none, opens in the list's first database. Where the
// connection signs in to a database, or a place was picked, nothing changes.

import type { Connection, Driver, Field } from './wire.ts';

/**
 * The database a connection signs in to, as its driver's form names it (the
 * marked field's value, else its default); null when it signs in to none.
 * The page's reading of the program's engine.DatabaseOf.
 */
export function homeDatabase(form: readonly Field[], values: Readonly<Record<string, string>>): string | null {
  const field = form.find((f) => f.database === true);
  if (!field) return null;
  const value = (values[field.key] ?? '').trim();
  if (value !== '') return value;
  return field.default !== '' ? field.default : null;
}

/** homeDatabase for a connection and its driver; null also when the driver is not known. */
export function homeOf(driver: Pick<Driver, 'form'> | null | undefined, connection: Pick<Connection, 'values'>): string | null {
  return driver ? homeDatabase(driver.form, connection.values) : null;
}

/**
 * Where a new console opens: the place picked (in the tree) when there is one;
 * without one, on a connection that signs in to no database of its own, the
 * first database of the sign-in's list when the sign-in is held to one
 * (listed: null outside the panel way); otherwise nowhere in particular ([]),
 * that is, where the connection signs in.
 */
export function consolePlace(picked: readonly string[], home: string | null, listed: readonly string[] | null): string[] {
  if (picked.length > 0) return [...picked];
  if (home === null && listed !== null && listed.length > 0 && listed[0] !== '') return [listed[0]!];
  return [];
}

/**
 * The words for an opened place that names no container ([]): the database
 * the connection signs in to where it signs in to one, else that there is no
 * database. Never the first for a connection that signs in to none.
 */
export function noPlaceKey(home: string | null): 'sql.scope.default' | 'sql.scope.none' {
  return home !== null ? 'sql.scope.default' : 'sql.scope.none';
}

/**
 * What the confirmation window may say of where the console's session was
 * opened, beside where a statement would run now (now, the server's names):
 * moved, when it was opened in a place the page named and now runs elsewhere,
 * or opened with no place on a connection that signs in to no database and
 * now runs in one; unnamed, when it was opened with no place on a connection
 * that signs in to a database: the page cannot tell that place from the names
 * the server gives now, so it names where it was opened and claims no move;
 * same otherwise.
 */
export function openedVersusNow(opened: readonly string[], now: readonly string[], signsIn: boolean): 'same' | 'moved' | 'unnamed' {
  if (opened.length === 0 && signsIn) return 'unnamed';
  return now.length !== opened.length || now.some((name, i) => name !== opened[i]) ? 'moved' : 'same';
}
