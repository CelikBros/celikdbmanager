import assert from 'node:assert/strict';
import { test } from 'node:test';

import { consolePlace, homeDatabase, homeOf, noPlaceKey, openedVersusNow } from './consolePlace.ts';
import type { Field } from './wire.ts';

const field = (key: string, extra: Partial<Field> = {}): Field => ({
  key,
  kind: 'text',
  label: `field.${key}`,
  help: '',
  required: false,
  default: '',
  choices: [],
  shown_when: null,
  ...extra,
});

// A form whose driver signs in to a database (the field is marked, with a default) and one that does not.
const signsIn = [field('host', { default: 'localhost' }), field('database', { database: true, default: 'postgres' }), field('user')];
const signsInNoDefault = [field('host'), field('database', { database: true })];
const none = [field('host', { default: 'localhost' }), field('user'), field('database')];

test('the database a connection signs in to is the marked field: its value, else its default, else none', () => {
  assert.equal(homeDatabase(signsIn, { database: 'shop' }), 'shop');
  assert.equal(homeDatabase(signsIn, { database: '  shop ' }), 'shop', 'trimmed, as the program reads it');
  assert.equal(homeDatabase(signsIn, {}), 'postgres', 'the default stands in when the value is empty');
  assert.equal(homeDatabase(signsIn, { database: '   ' }), 'postgres');
  assert.equal(homeDatabase(signsInNoDefault, { database: 'shop' }), 'shop');
  assert.equal(homeDatabase(signsInNoDefault, {}), null, 'neither a value nor a default: no database');
  // A field only named "database" is not the driver's answer: only the mark is.
  assert.equal(homeDatabase(none, { database: 'shop' }), null);
  assert.equal(homeDatabase([], {}), null);
});

test('a driver the page does not know signs in to nothing it can name', () => {
  assert.equal(homeOf(null, { values: { database: 'shop' } }), null);
  assert.equal(homeOf({ form: signsIn }, { values: {} }), 'postgres');
});

test('a console opens where it was picked; without a place, on a connection with no database of its own, in the first listed database', () => {
  // Picked in the tree: always that place, the list or the home changes nothing.
  assert.deepEqual(consolePlace(['shop', 'sales'], null, ['other']), ['shop', 'sales']);
  assert.deepEqual(consolePlace(['shop'], 'postgres', ['other']), ['shop']);
  // Nothing picked, the connection signs in to none, the sign-in is held to a list: its first database.
  assert.deepEqual(consolePlace([], null, ['first', 'second']), ['first']);
  // Nothing picked, the connection signs in to a database: where it signs in, as before.
  assert.deepEqual(consolePlace([], 'postgres', ['first']), []);
  // No list (the stand-alone way) or an empty one: no place, as before.
  assert.deepEqual(consolePlace([], null, null), []);
  assert.deepEqual(consolePlace([], null, []), []);
  assert.deepEqual(consolePlace([], null, ['']), [], 'an empty name is no database');
  // The answer is a copy: the picked place is not shared with the document.
  const picked = ['shop'];
  const placed = consolePlace(picked, null, null);
  placed.push('x');
  assert.deepEqual(picked, ['shop']);
});

test('a place that names nothing is said as the database of the connection only where it signs in to one', () => {
  assert.equal(noPlaceKey('postgres'), 'sql.scope.default');
  assert.equal(noPlaceKey(''), 'sql.scope.default');
  assert.equal(noPlaceKey(null), 'sql.scope.none');
});

test('the window claims a move only where the page can see one', () => {
  // Opened in a place the page named.
  assert.equal(openedVersusNow(['shop', 'public'], ['shop', 'public'], true), 'same');
  assert.equal(openedVersusNow(['shop', 'public'], ['shop', 'other'], true), 'moved');
  assert.equal(openedVersusNow(['shop'], ['shop'], false), 'same');
  assert.equal(openedVersusNow(['shop'], [], false), 'moved');
  // Opened with no place, on a connection that signs in to none: no database then, so any database now is a move.
  assert.equal(openedVersusNow([], [], false), 'same');
  assert.equal(openedVersusNow([], ['shop'], false), 'moved');
  // Opened with no place, on a connection that signs in to a database: not comparable, never a move.
  assert.equal(openedVersusNow([], ['shop', 'public'], true), 'unnamed');
  assert.equal(openedVersusNow([], [], true), 'unnamed');
});
