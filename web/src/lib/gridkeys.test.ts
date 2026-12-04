import assert from 'node:assert/strict';
import { test } from 'node:test';

import { gridMove, PAGE_ROWS } from './gridkeys.ts';

test('the arrow keys move between headers and cells and stop at the edges', () => {
  const at = { row: 0, col: 0 };
  assert.deepEqual(gridMove(at, 'ArrowUp', false, 100, 5), { row: -1, col: 0 }, 'up from the first row is the header');
  assert.deepEqual(gridMove({ row: -1, col: 0 }, 'ArrowUp', false, 100, 5), { row: -1, col: 0 });
  assert.deepEqual(gridMove(at, 'ArrowDown', false, 100, 5), { row: 1, col: 0 });
  assert.deepEqual(gridMove({ row: 99, col: 4 }, 'ArrowDown', false, 100, 5), { row: 99, col: 4 });
  assert.deepEqual(gridMove({ row: 3, col: 4 }, 'ArrowRight', false, 100, 5), { row: 3, col: 4 });
  assert.deepEqual(gridMove({ row: 3, col: 0 }, 'ArrowLeft', false, 100, 5), { row: 3, col: 0 });
  assert.deepEqual(gridMove({ row: 3, col: 2 }, 'Home', false, 100, 5), { row: 3, col: 0 });
  assert.deepEqual(gridMove({ row: 3, col: 2 }, 'End', false, 100, 5), { row: 3, col: 4 });
  assert.deepEqual(gridMove({ row: 3, col: 2 }, 'Home', true, 100, 5), { row: 0, col: 0 });
  assert.deepEqual(gridMove({ row: 3, col: 2 }, 'End', true, 100, 5), { row: 99, col: 4 });
  assert.deepEqual(gridMove({ row: 3, col: 2 }, 'PageDown', false, 100, 5), { row: 3 + PAGE_ROWS, col: 2 });
  assert.deepEqual(gridMove({ row: 3, col: 2 }, 'PageUp', false, 100, 5), { row: -1, col: 2 });
  assert.equal(gridMove(at, 'Tab', false, 100, 5), null, 'Tab leaves the grid');
  assert.equal(gridMove(at, 'a', false, 100, 5), null);
});

test('an empty result moves only along its headers', () => {
  assert.deepEqual(gridMove({ row: -1, col: 0 }, 'ArrowDown', false, 0, 3), { row: -1, col: 0 });
  assert.deepEqual(gridMove({ row: -1, col: 0 }, 'ArrowRight', false, 0, 3), { row: -1, col: 1 });
  assert.equal(gridMove({ row: -1, col: 0 }, 'ArrowRight', false, 0, 0), null);
});
