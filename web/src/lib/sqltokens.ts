// A small reader of SQL text for colouring it on screen, and for nothing else:
// what is sent is always the text itself, never these tokens. The tokens cover
// the text exactly, in order, so that joined they give it back.
//
// The reader knows only what reads the same in the engines this program
// speaks to: words and keywords, numbers, strings in single quotes with the
// quote doubled, names in double quotes or backticks with the quote doubled,
// comments after "--" and between "/*" and "*/". Where the engines differ, or
// where the reader cannot tell what follows, it stops colouring and leaves the
// rest of the text plain: a string or a name that holds a backslash (an escape
// in one engine, a plain character in another), a dollar-quoted string, a
// comment that opens another inside it (nested in one engine, not in the
// other), and anything left open at the end.

export type TokenKind = 'kw' | 'type' | 'fn' | 'str' | 'name' | 'num' | 'com' | 'punct' | 'plain';

export interface Token {
  kind: TokenKind;
  text: string;
}

const KEYWORDS = new Set(
  `ADD ALL ALTER ANALYZE AND ANY AS ASC BEGIN BETWEEN BY CASCADE CASE CHECK COLLATE COLUMN COMMENT COMMIT CONSTRAINT
CREATE CROSS CURRENT_DATE CURRENT_TIME CURRENT_TIMESTAMP DATABASE DEFAULT DELETE DESC DISTINCT DO DROP EACH ELSE END
ESCAPE EXCEPT EXECUTE EXISTS EXPLAIN FALSE FETCH FIRST FOR FOREIGN FROM FULL FUNCTION GENERATED GRANT GROUP HAVING IF
ILIKE IN INDEX INNER INSERT INTERSECT INTERVAL INTO IS JOIN KEY LATERAL LEFT LIKE LIMIT LOCK NATURAL NEXT NO NOT NULL
OF OFFSET ON ONLY OR ORDER OUTER OVER OWNER PARTITION PRIMARY PROCEDURE RECURSIVE REFERENCES RELEASE RENAME REPLACE
RESTRICT RETURNING REVOKE RIGHT ROLLBACK ROW ROWS SAVEPOINT SCHEMA SELECT SEQUENCE SET SHOW START TABLE TEMP TEMPORARY
THEN TO TRANSACTION TRIGGER TRUE TRUNCATE UNION UNIQUE UPDATE USE USING VACUUM VALUES VIEW WHEN WHERE WINDOW WITH`.split(/\s+/),
);

const TYPES = new Set(
  `BIGINT BINARY BIT BLOB BOOL BOOLEAN BYTEA CHAR CHARACTER DATE DATETIME DECIMAL DOUBLE ENUM FLOAT INT INTEGER JSON
JSONB LONGTEXT MEDIUMTEXT NUMERIC REAL SERIAL SMALLINT TEXT TIME TIMESTAMP TIMESTAMPTZ TINYINT UUID VARBINARY VARCHAR`.split(/\s+/),
);

const WORD_START = /[\p{L}_]/u;
const WORD_PART = /[\p{L}\p{N}_$]/u;
const DIGIT = /[0-9]/;

/** Reads SQL text into tokens that cover it exactly. */
export function tokenize(text: string): Token[] {
  const out: Token[] = [];
  const push = (kind: TokenKind, from: number, to: number) => {
    if (to <= from) return;
    const last = out[out.length - 1];
    // Plain pieces next to each other are one token.
    if (last && last.kind === kind && (kind === 'plain' || kind === 'punct')) last.text += text.slice(from, to);
    else out.push({ kind, text: text.slice(from, to) });
  };
  const rest = (from: number) => {
    push('plain', from, text.length);
    return out;
  };

  let i = 0;
  while (i < text.length) {
    const ch = text[i]!;
    const next = text[i + 1];

    if (ch === '-' && next === '-') {
      const end = text.indexOf('\n', i);
      const to = end < 0 ? text.length : end;
      push('com', i, to);
      i = to;
      continue;
    }

    if (ch === '/' && next === '*') {
      const end = text.indexOf('*/', i + 2);
      if (end < 0) return rest(i);
      const inner = text.indexOf('/*', i + 2);
      if (inner >= 0 && inner < end) return rest(i);
      push('com', i, end + 2);
      i = end + 2;
      continue;
    }

    if (ch === "'" || ch === '"' || ch === '`') {
      const end = closing(text, i, ch);
      if (end < 0) return rest(i);
      const body = text.slice(i, end + 1);
      if (body.includes('\\')) return rest(i);
      push(ch === "'" ? 'str' : 'name', i, end + 1);
      i = end + 1;
      continue;
    }

    if (ch === '$') {
      // $1: a parameter. Anything else that starts with a dollar may be a
      // dollar-quoted string: left plain from here.
      if (next !== undefined && DIGIT.test(next)) {
        let j = i + 1;
        while (j < text.length && DIGIT.test(text[j]!)) j++;
        if (j < text.length && WORD_PART.test(text[j]!)) return rest(i);
        push('num', i, j);
        i = j;
        continue;
      }
      return rest(i);
    }

    if (DIGIT.test(ch) || (ch === '.' && next !== undefined && DIGIT.test(next))) {
      const prev = i > 0 ? text[i - 1]! : '';
      if (prev !== '' && WORD_PART.test(prev)) {
        push('plain', i, i + 1);
        i++;
        continue;
      }
      const m = /^(?:0[xX][0-9a-fA-F]+|[0-9]*\.?[0-9]+(?:[eE][+-]?[0-9]+)?)/.exec(text.slice(i));
      const len = m ? m[0].length : 1;
      const after = text[i + len];
      if (after !== undefined && WORD_PART.test(after)) {
        // Digits run into letters: not a number this reader knows.
        let j = i + len;
        while (j < text.length && WORD_PART.test(text[j]!)) j++;
        push('plain', i, j);
        i = j;
        continue;
      }
      push('num', i, i + len);
      i += len;
      continue;
    }

    if (WORD_START.test(ch)) {
      let j = i + 1;
      while (j < text.length && WORD_PART.test(text[j]!)) j++;
      const word = text.slice(i, j);
      const upper = word.toUpperCase();
      // A word right before a quote (E'...', N'...', X'...') is a prefix the
      // engines read differently: left plain from here.
      if (text[j] === "'") return rest(i);
      let kind: TokenKind = 'plain';
      if (KEYWORDS.has(upper)) kind = 'kw';
      else if (TYPES.has(upper)) kind = 'type';
      else if (text[j] === '(') kind = 'fn';
      push(kind, i, j);
      i = j;
      continue;
    }

    if (/\s/.test(ch)) {
      let j = i + 1;
      while (j < text.length && /\s/.test(text[j]!)) j++;
      push('plain', i, j);
      i = j;
      continue;
    }

    if (/[(),;.=<>+\-*/%|:[\]]/.test(ch)) {
      push('punct', i, i + 1);
      i++;
      continue;
    }

    push('plain', i, i + 1);
    i++;
  }
  return out;
}

/** Where a quoted piece that starts at `from` ends (the closing quote's index), the quote doubled inside; -1 when it does not end. */
function closing(text: string, from: number, quote: string): number {
  let i = from + 1;
  while (i < text.length) {
    if (text[i] === quote) {
      if (text[i + 1] === quote) {
        i += 2;
        continue;
      }
      return i;
    }
    i++;
  }
  return -1;
}

/** The tokens cut at line breaks: one list per line, the breaks themselves left out. */
export function tokenLines(text: string): Token[][] {
  const lines: Token[][] = [[]];
  for (const tok of tokenize(text)) {
    const parts = tok.text.split('\n');
    parts.forEach((part, k) => {
      if (k > 0) {
        dropCR(lines[lines.length - 1]!);
        lines.push([]);
      }
      if (part !== '') lines[lines.length - 1]!.push({ kind: tok.kind, text: part });
    });
  }
  return lines;
}

/** Removes the CR of a CR LF from the end of a line's tokens. */
function dropCR(line: Token[]): void {
  const last = line[line.length - 1];
  if (!last || !last.text.endsWith('\r')) return;
  last.text = last.text.slice(0, -1);
  if (last.text === '') line.pop();
}
