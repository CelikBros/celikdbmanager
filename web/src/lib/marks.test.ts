import assert from 'node:assert/strict';
import { test } from 'node:test';

import { bidiRuns, codeName, fieldNotes, hasMarked, isMarked, markedIn, markPieces, needsRuns, plainMarked, PLAIN_BREAK, unmarkPieces, type BidiRun } from './marks.ts';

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

// Right-to-left letters next to digits, punctuation and Latin letters: the
// pairs of the third review, and their kind in Arabic. Hebrew letters are
// written from א (alef) on, Arabic from س (seen), the Arabic-Indic
// digits from ١ (one).
const HE = 'אבג';
const HE2 = 'דה';
const AR = 'سلام';
const AN12 = '١٢';
const LOOK_ALIKE_RTL: Array<[string, string]> = [
  [`${HE}1`, `1${HE}`],
  [`${HE} 12`, `12 ${HE}`],
  ['א-1', '1-א'],
  ['אב(1)', '(1)אב'],
  [`abc ${HE}`, `${HE} abc`],
  ['א.ב', 'ב.א'],
  [`אב12${HE2}`, `${HE2}12אב`],
  [`DROP TABLE "${HE}1";`, `DROP TABLE "1${HE}";`],
  [`${AR}1`, `1${AR}`],
  [`${AR}${AN12}`, `${AN12}${AR}`],
  ['١ ٢', '٢ ١'],
  [`abc${AN12}`, `${AN12}abc`],
  [`${AR}, abc`, `abc, ${AR}`],
  [`${AR}۱`, `۱${AR}`],
];

/** What the runs draw, left to right: a right-to-left run reversed, every other run as stored. */
function drawn(runs: BidiRun[]): string {
  return runs.map((r) => (r.dir === 'rtl' ? `[${[...r.text].reverse().join('')}]` : `(${r.text})`)).join('');
}

test('a text with right-to-left letters or Arabic-Indic digits is drawn in runs; others are not', () => {
  assert.equal(needsRuns('plain Latin, 123, Türkçe'), false);
  assert.equal(needsRuns('中文 1'), false);
  assert.equal(needsRuns(`${HE}1`), true);
  assert.equal(needsRuns(`x${AN12}`), true, 'an Arabic-Indic digit alone is reordered by the browser too');
  assert.equal(needsRuns('۱۲'), false, 'Extended Arabic-Indic digits are European numbers (EN) and draw as stored');
});

test('the runs: right-to-left letters with what stands between them, Arabic-Indic digits alone, the rest left to right', () => {
  assert.deepEqual(bidiRuns(`${HE}1`), [{ dir: 'rtl', text: HE }, { dir: 'ltr', text: '1' }]);
  assert.deepEqual(bidiRuns(`(${HE} ${HE2}) x`), [
    { dir: 'ltr', text: '(' },
    { dir: 'rtl', text: `${HE} ${HE2}` },
    { dir: 'ltr', text: ') x' },
  ]);
  assert.deepEqual(bidiRuns(`${AR}${AN12} 3`), [
    { dir: 'rtl', text: AR },
    { dir: 'ltr', text: AN12 },
    { dir: 'ltr', text: ' 3' },
  ]);
  assert.deepEqual(bidiRuns(`a\tb\n${HE}`), [
    { dir: 'ltr', text: 'a' },
    { dir: null, text: '\t' },
    { dir: 'ltr', text: 'b' },
    { dir: null, text: '\n' },
    { dir: 'rtl', text: HE },
  ]);
  // A combining mark goes with the letter it is on.
  assert.deepEqual(bidiRuns('בּ1'), [{ dir: 'rtl', text: 'בּ' }, { dir: 'ltr', text: '1' }]);
});

test('no run holds what the browser would reorder: a right-to-left run no left-to-right letter or digit, an Arabic-Indic run nothing else', () => {
  for (const pair of LOOK_ALIKE_RTL) {
    for (const text of pair) {
      const runs = bidiRuns(text);
      assert.equal(runs.map((r) => r.text).join(''), text, 'the runs give the text back');
      for (const r of runs) {
        const where = `${JSON.stringify(text)}: ${JSON.stringify(r.text)}`;
        if (r.dir === 'rtl') assert.doesNotMatch(r.text, /[A-Za-z0-9٠-٩۰-۹]/, where);
        if (r.dir === 'ltr' && /[٠-٩]/.test(r.text)) assert.match(r.text, /^[٠-٩]+$/, `${where}: an Arabic-Indic run stands alone`);
        if (r.dir === 'ltr') assert.doesNotMatch(r.text, /[֐-׿ؠ-ي]/, `${where}: no right-to-left letter in a left-to-right run`);
      }
    }
  }
});

test('the look-alike pairs with right-to-left letters draw differently, from each other and from every other text of the list', () => {
  for (const [a, b] of LOOK_ALIKE_RTL) assert.notEqual(drawn(bidiRuns(a)), drawn(bidiRuns(b)), `${JSON.stringify(a)} and ${JSON.stringify(b)}`);
  const seen = new Map<string, string>();
  for (const text of LOOK_ALIKE_RTL.flat()) {
    const d = drawn(bidiRuns(text));
    const before = seen.get(d);
    if (before !== undefined) assert.equal(before, text, `${JSON.stringify(before)} and ${JSON.stringify(text)} draw the same`);
    seen.set(d, text);
  }
});
