// An engine's mark on the screens: a few letters on a colour of its own,
// beside every connection, tree node and document. The screens know an engine
// only through its driver's answer (GET /drivers): the letters come from the
// driver's name, the colour from the driver's place in the program's list, so
// that a new driver gets a mark of its own with no change here.

import type { Driver } from './wire.ts';

export interface EngineMark {
  letters: string;
  /** 1, 2: the first two drivers' colours; 3: every other one. */
  tone: 1 | 2 | 3;
  /** The driver's name, or its id when the program has no such driver. */
  name: string;
}

/**
 * The letters of a driver's name: the capitals of its first word, at most
 * four ("PostgreSQL" gives PSQL, "MariaDB / MySQL" gives MDB); a name with
 * fewer than two capitals gives its first two letters in capitals.
 */
export function markLetters(name: string): string {
  const first = name.trim().split(/[^\p{L}\p{N}]+/u)[0] ?? '';
  const capitals = [...first].filter((ch) => /\p{Lu}|\p{N}/u.test(ch));
  if (capitals.length >= 2) return capitals.slice(0, 4).join('');
  const letters = [...first].slice(0, 2).join('').toUpperCase();
  return letters === '' ? '?' : letters;
}

export function engineMark(drivers: Driver[], driverId: string): EngineMark {
  const at = drivers.findIndex((d) => d.id === driverId);
  const driver = at >= 0 ? drivers[at]! : null;
  const name = driver ? driver.name : driverId;
  return { letters: markLetters(name), tone: at === 0 ? 1 : at === 1 ? 2 : 3, name };
}
