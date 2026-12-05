import assert from 'node:assert/strict';
import { test } from 'node:test';

import { engineMark, markLetters } from './engines.ts';
import type { Driver } from './wire.ts';

const driver = (id: string, name: string): Driver => ({ id, name, levels: [], form: [], features: [], own_features: [] });

test('the mark takes the capitals of the first word of the driver’s name', () => {
  assert.equal(markLetters('PostgreSQL'), 'PSQL');
  assert.equal(markLetters('MariaDB / MySQL'), 'MDB');
  assert.equal(markLetters('SQLite'), 'SQL');
  assert.equal(markLetters('Some Engine'), 'SO');
  assert.equal(markLetters('x'), 'X');
  assert.equal(markLetters(''), '?');
  assert.equal(markLetters('ÖzelDB'), 'ÖDB');
});

test('the colour follows the driver’s place in the program’s list; an unknown driver gets the neutral one', () => {
  const drivers = [driver('a', 'Alpha Base'), driver('b', 'BetaDB'), driver('c', 'GammaDB')];
  assert.deepEqual(engineMark(drivers, 'a'), { letters: 'AL', tone: 1, name: 'Alpha Base' });
  assert.equal(engineMark(drivers, 'b').tone, 2);
  assert.equal(engineMark(drivers, 'c').tone, 3);
  assert.deepEqual(engineMark(drivers, 'zz'), { letters: 'ZZ', tone: 3, name: 'zz' });
});
