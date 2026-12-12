import assert from 'node:assert/strict';
import { test } from 'node:test';

import { tokenize, tokenLines, type Token } from './sqltokens.ts';

const joined = (tokens: Token[]) => tokens.map((t) => t.text).join('');
const kinds = (text: string) => tokenize(text).filter((t) => t.text.trim() !== '').map((t) => `${t.kind}:${t.text.trim()}`);
const BS = String.fromCharCode(92);

test('the tokens give the text back exactly, whatever it holds', () => {
  const samples = [
    '',
    'SELECT 1',
    "SELECT 'it''s', \"a \"\"b\"\"\", `c``d` FROM t -- end\n/* block */ WHERE x = 1.5e3;",
    "UPDATE t SET a = 'unterminated",
    'SELECT $1, $$ body $$',
    `SELECT E'a${BS}nb', 'x${BS}'y'`,
    '/* a /* nested */ */ SELECT 2',
    'DELETE FROM public.users /*‮ 1 = di EREHW ⁦*/⁩',
    'select\r\nfrom\r\n',
    '\u0000\u0007‮\ud800 odd',
    'SELECT 12abc, a1b2, .5, 0x1F, 3.',
    'İSTANBUL şehir ıIiİ',
  ];
  for (const s of samples) assert.equal(joined(tokenize(s)), s, JSON.stringify(s));
  // Every short text made of the characters that matter reads back exactly.
  const alphabet = ["'", '"', '`', '-', '/', '*', '$', '1', 'a', ' ', '\n', BS, '(', '.', 'E'];
  let n = 0;
  for (let len = 1; len <= 4; len++) {
    const walk = (prefix: string) => {
      if (prefix.length === len) {
        assert.equal(joined(tokenize(prefix)), prefix, JSON.stringify(prefix));
        n++;
        return;
      }
      for (const c of alphabet) walk(prefix + c);
    };
    walk('');
  }
  assert.ok(n > 50000);
});

test('keywords, types, functions, strings, quoted names, numbers and comments', () => {
  assert.deepEqual(kinds("select count(*) from \"My Table\" where name = 'O''Brien' and id >= 10 -- note"), [
    'kw:select', 'fn:count', 'punct:(*)', 'kw:from', 'name:"My Table"', 'kw:where', 'plain:name', 'punct:=',
    "str:'O''Brien'", 'kw:and', 'plain:id', 'punct:>=', 'num:10', 'com:-- note',
  ]);
  assert.deepEqual(kinds('CREATE TABLE `t` (id bigint) /* c */'), ['kw:CREATE', 'kw:TABLE', 'name:`t`', 'punct:(', 'plain:id', 'type:bigint', 'punct:)', 'com:/* c */']);
  assert.deepEqual(kinds('SELECT $1, 1.5e3'), ['kw:SELECT', 'num:$1', 'punct:,', 'num:1.5e3']);
});

test('what the reader cannot tell is left plain to the end', () => {
  const plainFrom = (text: string, from: string) => {
    const tokens = tokenize(text);
    const last = tokens[tokens.length - 1]!;
    assert.equal(last.kind, 'plain', text);
    const tail = text.slice(text.indexOf(from));
    assert.ok(last.text.endsWith(tail), `${text}: plain from ${from}, got ${last.text}`);
    assert.ok(tokens.slice(0, -1).every((t) => !t.text.includes(from)), `${text}: nothing before is coloured as ${from}`);
  };
  plainFrom(`SELECT 'a${BS}' OR 1=1 --'`, `'a${BS}'`);
  plainFrom('SELECT $$ x $$', '$$');
  plainFrom("SELECT E'x'", "E'x'");
  plainFrom('/* a /* b */ */ DELETE FROM t', '/* a');
  plainFrom("SELECT 'open", "'open");
  plainFrom('SELECT "open', '"open');
  plainFrom('SELECT /* open', '/* open');
});

test('lines: tokens cut at line breaks, CR LF included, nothing lost', () => {
  const lines = tokenLines("SELECT 'a\nb'\r\nFROM t");
  assert.equal(lines.length, 3);
  assert.deepEqual(lines.map((l) => l.map((t) => t.text).join('')), ["SELECT 'a", "b'", 'FROM t']);
  assert.equal(lines[1]![0]!.kind, 'str');
  assert.deepEqual(tokenLines(''), [[]]);
  assert.equal(tokenLines('a\n').length, 2);
});
