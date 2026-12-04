import assert from 'node:assert/strict';
import { test } from 'node:test';

import { codeName, fieldNotes, hasMarked, isMarked, markedIn, markPieces, plainMarked, PLAIN_BREAK, unmarkPieces } from './marks.ts';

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

test('letters of every script, single spaces and punctuation are drawn as they are', () => {
  for (const s of ['Müşteri "Kayıt" Tablosu', 'İstanbul ığüşöç', 'こんにちは', 'Καλημέρα κόσμε', 'Привет мир', 'שלום עולם', 'مرحبا', 'a b', "it's", '<b>&amp;</b>', 'tab\there', 'é', 'Vie\u0323\u0302t']) {
    assert.deepEqual(markPieces(s), [{ kind: 'text', text: s }], s);
    assert.equal(plainMarked(s), s, s);
    assert.equal(hasMarked(s), false, s);
  }
  assert.deepEqual(markPieces(''), []);
});

test('every space character other than the plain space, and the blank Braille pattern, is marked', () => {
  const zs = /\p{Zs}/u;
  const found: number[] = [];
  for (let cp = 0; cp <= 0x10ffff; cp++) {
    if (cp >= 0xd800 && cp <= 0xdfff) continue;
    if (zs.test(String.fromCodePoint(cp))) found.push(cp);
  }
  assert.deepEqual(found.map(codeName), ['U+0020', 'U+00A0', 'U+1680', ...range(0x2000, 0x200a).map(codeName), 'U+202F', 'U+205F', 'U+3000']);
  for (const cp of [...found.filter((c) => c !== 0x20), 0x2800]) {
    assert.equal(isMarked(cp), true, codeName(cp));
    assert.deepEqual(markedIn(`a${String.fromCodePoint(cp)}b`), [codeName(cp)], codeName(cp));
  }
  assert.equal(isMarked(0x20), false);
});

test('a space at either end, a text of spaces and a run of two or more spaces are shown', () => {
  const kinds = (s: string) => markPieces(s).map((p) => (p.kind === 'text' ? p.text : p.kind === 'space' ? '␣' : p.kind));
  assert.deepEqual(kinds(' a'), ['␣', 'a']);
  assert.deepEqual(kinds('a '), ['a', '␣']);
  assert.deepEqual(kinds('   '), ['␣', '␣', '␣']);
  assert.deepEqual(kinds(' '), ['␣']);
  assert.deepEqual(kinds('a  b'), ['a', '␣', '␣', 'b']);
  assert.deepEqual(kinds('a b'), ['a b']);
  assert.notEqual(plainMarked('a  b'), plainMarked('a b'), 'one space and two differ');
  assert.equal(plainMarked(' report'), '␣report');
  assert.equal(hasMarked('a  b'), false, 'spaces need no notice: they are shown where they stand');
});

test('combining marks: at most two in a row are drawn; one at the start or after a mark or a space is shown', () => {
  const acute = '\u0301';
  assert.deepEqual(markedIn(`a${acute}${acute}`), []);
  assert.deepEqual(markedIn(`a${acute}${acute}${acute}${acute}`), ['U+0301', 'U+0301']);
  assert.deepEqual(markedIn(`${acute}a`), ['U+0301'], 'at the start');
  assert.deepEqual(markedIn(`a\u202E${acute}`), ['U+202E', 'U+0301'], 'right after a mark');
  assert.deepEqual(markedIn(`a ${acute}`), ['U+0301'], 'after a space');
  assert.deepEqual(markedIn(`a\n${acute}`), ['U+0301'], 'after a line break');
  const zalgo = 'z' + '\u0301\u0308'.repeat(12);
  assert.equal(markedIn(zalgo).length, 22);
});

test('letters of another script among Latin letters are shown; a text in one script is not', () => {
  assert.deepEqual(markedIn('r\u0435port'), ['U+0435'], 'Cyrillic е among Latin letters');
  assert.deepEqual(markedIn('\u0440\u0435\u0440ort'), ['U+0440', 'U+0435', 'U+0440'], 'a tie of three and three: the Cyrillic letters are shown');
  assert.deepEqual(markedIn('\u0440\u0435\u0440o'), ['U+006F'], 'Latin o among three Cyrillic letters is the minority');
  assert.deepEqual(markedIn('\u0430b'), ['U+0430'], 'a tie: the non-Latin letter is shown');
  assert.deepEqual(markedIn('admin \u0430dmin'), ['U+0430'], 'each run of letters on its own');
  assert.deepEqual(markedIn('user_\u0456d'), ['U+0456']);
  assert.deepEqual(markedIn('\u03bf\u03c1der'), ['U+03BF', 'U+03C1'], 'Greek among Latin');
  assert.deepEqual(markedIn('Привет world'), [], 'two words, each in one script');
  assert.deepEqual(markedIn('ığüşöçİ'), [], 'Turkish letters are Latin');
  for (const name of ['report', 'r\u0435port', ' report', 'report\u00A0', 're  port', 're port']) {
    for (const other of ['report', 'r\u0435port', ' report', 'report\u00A0', 're  port', 're port']) {
      if (name !== other) assert.notEqual(plainMarked(name), plainMarked(other), `${JSON.stringify(name)} and ${JSON.stringify(other)} look different`);
    }
  }
});

test('the pieces give back the text exactly, whatever it holds', () => {
  const texts = [
    'DELETE FROM public.users /*\u202E 1 = di EREHW \u2066*/\u2069',
    'a\r\nb\nc\rd',
    '  lead and trail  ',
    'a\u00A0b\u2800c',
    'r\u0435port',
    'z' + '\u0301\u0308'.repeat(5),
    '\ud800 lone',
    '👨‍👩‍👧',
    'SELECT 1;\n    SELECT 2;\r\n\tSELECT 3',
  ];
  for (const s of texts) {
    assert.equal(unmarkPieces(markPieces(s)), s, JSON.stringify(s));
    assert.equal(unmarkPieces(markPieces(s, true)), s, `${JSON.stringify(s)} one line`);
  }
});

test('a field says when its value holds a mark or a space at its start or end', () => {
  assert.deepEqual(fieldNotes(' user'), { marked: false, edgeSpace: true });
  assert.deepEqual(fieldNotes('user '), { marked: false, edgeSpace: true });
  assert.deepEqual(fieldNotes('us\u200Ber'), { marked: true, edgeSpace: false });
  assert.deepEqual(fieldNotes('user'), { marked: false, edgeSpace: false });
});

test('the reviewer’s script: every control becomes a mark, in place', () => {
  const script = 'DELETE FROM public.users /*‮ 1 = di EREHW ⁦*/⁩';
  assert.deepEqual(markedIn(script), ['U+202E', 'U+2066', 'U+2069']);
  assert.equal(plainMarked(script), 'DELETE FROM public.users /*⟦U+202E⟧ 1 = di EREHW ⟦U+2066⟧*/⟦U+2069⟧');
  assert.equal(hasMarked(script), true);
  // Joined back, the pieces are the script, with marks for the controls.
  const joined = markPieces(script).map((p) => (p.kind === 'text' ? p.text : p.kind === 'mark' ? `[${p.code}]` : p.kind === 'space' ? '_' : '\n')).join('');
  assert.equal(joined, 'DELETE FROM public.users /*[U+202E] 1 = di EREHW [U+2066]*/[U+2069]');
});

test('one-line mode shows a line break as a mark of its own', () => {
  assert.deepEqual(markPieces('a\nb\r\nc', true), [
    { kind: 'text', text: 'a' },
    { kind: 'break', crlf: false },
    { kind: 'text', text: 'b' },
    { kind: 'break', crlf: true },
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
