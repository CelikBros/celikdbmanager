import assert from 'node:assert/strict';
import { test } from 'node:test';

import { codeName, hasMarked, isMarked, markedIn, markPieces, plainMarked, PLAIN_BREAK } from './marks.ts';

// Every character the finding named, one by one.
const REQUIRED: number[] = [
  0x061c,
  ...range(0x200b, 0x200f),
  ...range(0x202a, 0x202e),
  ...range(0x2060, 0x2069),
  0xfeff,
  0x00ad,
];

function range(from: number, to: number): number[] {
  const out: number[] = [];
  for (let c = from; c <= to; c++) out.push(c);
  return out;
}

test('each bidirectional control and invisible format character the finding names is marked', () => {
  for (const cp of REQUIRED) {
    const ch = String.fromCodePoint(cp);
    assert.equal(isMarked(cp), true, codeName(cp));
    assert.deepEqual(markPieces(`a${ch}b`), [{ kind: 'text', text: 'a' }, { kind: 'mark', code: codeName(cp) }, { kind: 'text', text: 'b' }], codeName(cp));
    assert.equal(plainMarked(`a${ch}b`), `a⟦${codeName(cp)}⟧b`, codeName(cp));
  }
});

test('every control character is marked except a tab and a line break', () => {
  for (const cp of [...range(0x00, 0x1f), 0x7f, ...range(0x80, 0x9f)]) {
    if (cp === 0x09 || cp === 0x0a) {
      assert.equal(isMarked(cp), false, codeName(cp));
      continue;
    }
    if (cp === 0x0d) continue; // below
    assert.equal(isMarked(cp), true, codeName(cp));
    assert.deepEqual(markedIn(`x${String.fromCodePoint(cp)}y`), [codeName(cp)], codeName(cp));
  }
  assert.deepEqual(markPieces('a\tb\nc'), [{ kind: 'text', text: 'a\tb\nc' }]);
  // A CR is part of a CR LF line break; alone it is marked.
  assert.deepEqual(markPieces('a\r\nb'), [{ kind: 'text', text: 'a\r\nb' }]);
  assert.deepEqual(markedIn('a\rb'), ['U+000D']);
  assert.deepEqual(markedIn('a\r\r\nb'), ['U+000D']);
});

test('the whole format category, every default-ignorable character and the line separators are marked', () => {
  const cf = /\p{Cf}/u;
  const di = /\p{Default_Ignorable_Code_Point}/u;
  let seen = 0;
  for (let cp = 0; cp <= 0x10ffff; cp++) {
    if (cp >= 0xd800 && cp <= 0xdfff) continue;
    const ch = String.fromCodePoint(cp);
    if (cf.test(ch) || di.test(ch)) {
      assert.equal(isMarked(cp), true, codeName(cp));
      seen++;
    }
  }
  assert.ok(seen > 4000, `${seen} characters checked`);
  for (const cp of [0x2028, 0x2029, 0x0085, 0x034f, 0x115f, 0x1160, 0x3164, 0xffa0, 0x180e, 0xfe00, 0xfe0f, 0xe0001, 0xe0041, 0xe007f, 0xe0100, 0xfff9]) {
    assert.equal(isMarked(cp), true, codeName(cp));
  }
});

test('an unpaired surrogate is marked, a paired one is a character', () => {
  assert.deepEqual(markedIn('a\ud800b'), ['U+D800']);
  assert.deepEqual(markedIn('a\udc00'), ['U+DC00']);
  assert.deepEqual(markPieces('😀'), [{ kind: 'text', text: '😀' }]);
  assert.deepEqual(markedIn('👨‍👩‍👧'), ['U+200D', 'U+200D'], 'an emoji joined by U+200D shows the joiners');
});

test('letters of every script, spaces and punctuation are drawn as they are', () => {
  for (const s of ['Müşteri "Kayıt" Tablosu', 'İstanbul ığüşöç', 'こんにちは', 'Καλημέρα', 'שלום עולם', 'مرحبا', 'a  b', "it's", '<b>&amp;</b>', 'tab\there']) {
    assert.deepEqual(markPieces(s), [{ kind: 'text', text: s }], s);
    assert.equal(plainMarked(s), s, s);
    assert.equal(hasMarked(s), false, s);
  }
  // Known limit: a no-break space and look-alike letters are not marked.
  assert.equal(isMarked(0x00a0), false);
  assert.equal(isMarked(0x0435), false, 'Cyrillic е is a letter');
  assert.deepEqual(markPieces(''), []);
});

test('the reviewer’s script: every control becomes a mark, in place', () => {
  const script = 'DELETE FROM public.users /*‮ 1 = di EREHW ⁦*/⁩';
  assert.deepEqual(markedIn(script), ['U+202E', 'U+2066', 'U+2069']);
  assert.equal(plainMarked(script), 'DELETE FROM public.users /*⟦U+202E⟧ 1 = di EREHW ⟦U+2066⟧*/⟦U+2069⟧');
  assert.equal(hasMarked(script), true);
  // Joined back, the pieces are the script, with marks for the controls.
  const joined = markPieces(script).map((p) => (p.kind === 'text' ? p.text : p.kind === 'mark' ? `[${p.code}]` : '\n')).join('');
  assert.equal(joined, 'DELETE FROM public.users /*[U+202E] 1 = di EREHW [U+2066]*/[U+2069]');
});

test('one-line mode shows a line break as a mark of its own', () => {
  assert.deepEqual(markPieces('a\nb\r\nc', true), [
    { kind: 'text', text: 'a' },
    { kind: 'break' },
    { kind: 'text', text: 'b' },
    { kind: 'break' },
    { kind: 'text', text: 'c' },
  ]);
  assert.equal(plainMarked('a\nb'), `a${PLAIN_BREAK}b`);
  assert.equal(hasMarked('a\nb'), false, 'a line break alone needs no notice');
});

test('a code name is upper case with at least four digits', () => {
  assert.equal(codeName(0xad), 'U+00AD');
  assert.equal(codeName(0x202e), 'U+202E');
  assert.equal(codeName(0xe0041), 'U+E0041');
});
