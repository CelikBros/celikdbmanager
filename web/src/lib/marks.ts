// Characters that are never applied on screen. A text that comes from a
// person's script, a database or an engine may hold characters that draw
// nothing, or that change the order in which the text around them is drawn
// (Unicode's bidirectional controls: "Trojan Source", CVE-2021-42574). Shown
// raw, they let a window display one statement while another runs, or two
// different names look the same. Every such character is shown instead as a
// visible mark that names it ("U+202E"), in the place where it stands.
//
// What is marked, and why:
//   - every control character (Unicode category Cc: C0 and C1, DEL), except a
//     tab and a line break (LF, or CR directly followed by LF). A tab and a
//     line break are drawn as what they are; a lone CR, a vertical tab or a
//     form feed are not, so they are marked;
//   - every format character (category Cf): the bidirectional embeddings,
//     overrides, isolates and marks (U+061C, U+200E, U+200F, U+202A–U+202E,
//     U+2066–U+2069), the zero-width characters (U+200B–U+200D, U+2060,
//     U+FEFF), the invisible operators (U+2061–U+2064), the soft hyphen
//     U+00AD, the deprecated format characters U+206A–U+206F, the tag
//     characters U+E0001 and U+E0020–U+E007F, the interlinear annotation
//     characters U+FFF9–U+FFFB, and the rest of the category. The whole
//     category is marked on purpose: its members either draw nothing or
//     change how their neighbours are drawn, and a database tool must show
//     what a value holds, not what it looks like. The visible ones (the
//     Arabic number signs U+0600–U+0605 and their kind) are rare in names and
//     values and lose nothing by being named;
//   - every character Unicode calls default-ignorable (a renderer draws
//     nothing for it): besides the format characters, the Hangul fillers
//     U+115F, U+1160, U+3164 and U+FFA0, the combining grapheme joiner
//     U+034F, the Mongolian free variation selectors U+180B–U+180F, the
//     variation selectors U+FE00–U+FE0F and U+E0100–U+E01EF, and the
//     unassigned code points kept for such characters (U+2065, U+E0000…);
//   - the line and paragraph separators U+2028 and U+2029, which break a line
//     where none is seen in the text;
//   - an unpaired surrogate, which the browser would draw as U+FFFD.
//
//   - every space character other than the plain space U+0020 (Unicode
//     category Zs: the no-break space U+00A0, U+1680, U+2000–U+200A, U+202F,
//     U+205F, U+3000), and the blank Braille pattern U+2800, which draws as a
//     space: each looks like a plain space and is not one.
//
// What else is shown as a mark, so that two different texts never look the
// same (the second review, decision M-d):
//   - a plain space at the start or the end of the text, every space of a
//     text made only of spaces, and every space of a run of two or more, so
//     that "a b" and "a  b" differ on screen. Such a space is shown as "␣"
//     (kind 'space');
//   - a combining mark (category M) at the start of the text, after a line
//     break, a space or a tab, or right after a mark; and every combining
//     mark after the second in a row. A long stack of them draws over the
//     lines around it;
//   - in a run of letters that mixes Latin letters with Cyrillic or Greek
//     ones, the letters of the scripts in the minority (on a tie, the
//     non-Latin ones): "r\u0435port" with a Cyrillic "\u0435" shows that letter as
//     U+0435. A text wholly in one script is untouched; Turkish letters are
//     Latin.
//
// The price: an emoji built with U+200D or U+FE0F shows those as marks; a
// word in an Indic script with three combining signs in a row shows the third
// as a mark; SQL indented with spaces shows the indentation as "␣". A value is
// shown as it is stored, and unmarkText gives it back exactly.

/** Everything marked, before the exceptions for tab and line break. */
const MARKED = /[\p{Cc}\p{Cf}\p{Cs}\p{Zl}\p{Zp}\p{Default_Ignorable_Code_Point}\p{Zs}\u2800]/u;

const COMBINING = /\p{M}/u;
const LETTER = /\p{L}/u;
const LATIN = /\p{Script=Latin}/u;
const CYRILLIC = /\p{Script=Cyrillic}/u;
const GREEK = /\p{Script=Greek}/u;

const TAB = 0x09;
const LF = 0x0a;
const CR = 0x0d;
const SPACE = 0x20;

/** How a code point is written in a mark: "U+202E", "U+E0041". */
export function codeName(cp: number): string {
  return `U+${cp.toString(16).toUpperCase().padStart(4, '0')}`;
}

/** Whether the character is always marked rather than drawn (a tab, a line feed and the plain space never are; a CR is handled by markPieces). */
export function isMarked(cp: number): boolean {
  if (cp === TAB || cp === LF || cp === SPACE) return false;
  return MARKED.test(String.fromCodePoint(cp));
}

export type Piece =
  | { kind: 'text'; text: string }
  /** A character shown as its mark. */
  | { kind: 'mark'; code: string }
  /** A plain space that is easy to miss, shown as "␣". */
  | { kind: 'space' }
  /** A line break shown as a mark, in one-line mode. */
  | { kind: 'break'; crlf: boolean };

type Script = 'latin' | 'cyrillic' | 'greek';

function scriptOf(ch: string): Script | null {
  if (LATIN.test(ch)) return 'latin';
  if (CYRILLIC.test(ch)) return 'cyrillic';
  if (GREEK.test(ch)) return 'greek';
  return null;
}

/** The positions of letters shown as marks because they stand among letters of another script. */
function minorityLetters(chars: string[]): Set<number> {
  const out = new Set<number>();
  let i = 0;
  while (i < chars.length) {
    if (!LETTER.test(chars[i]!)) {
      i++;
      continue;
    }
    let j = i;
    const count: Record<Script, number> = { latin: 0, cyrillic: 0, greek: 0 };
    while (j < chars.length && (LETTER.test(chars[j]!) || COMBINING.test(chars[j]!))) {
      const s = scriptOf(chars[j]!);
      if (s && LETTER.test(chars[j]!)) count[s]++;
      j++;
    }
    if (count.latin > 0 && (count.cyrillic > 0 || count.greek > 0)) {
      // The majority script stays; on a tie Latin stays, then Cyrillic.
      const order: Script[] = ['latin', 'cyrillic', 'greek'];
      const major = order.reduce((best, s) => (count[s] > count[best] ? s : best), 'latin' as Script);
      for (let k = i; k < j; k++) {
        const s = LETTER.test(chars[k]!) ? scriptOf(chars[k]!) : null;
        if (s !== null && s !== major) out.add(k);
      }
    }
    i = j;
  }
  return out;
}

/** The positions of plain spaces shown as marks: leading, trailing, all of a text of spaces, and runs of two or more. */
function shownSpaces(chars: string[]): Set<number> {
  const out = new Set<number>();
  let i = 0;
  while (i < chars.length) {
    if (chars[i] !== ' ') {
      i++;
      continue;
    }
    let j = i;
    while (j < chars.length && chars[j] === ' ') j++;
    if (j - i >= 2 || i === 0 || j === chars.length) for (let k = i; k < j; k++) out.add(k);
    i = j;
  }
  return out;
}

/**
 * Cuts a text into the parts drawn as they are and the marks. With oneLine, a
 * line break (LF or CR LF) is a mark of its own too, so that the text stays on
 * one line; otherwise it stays a line break.
 */
export function markPieces(text: string, oneLine = false): Piece[] {
  const out: Piece[] = [];
  let run = '';
  const flush = () => {
    if (run !== '') out.push({ kind: 'text', text: run });
    run = '';
  };
  // Iterating a string by code points; an unpaired surrogate comes as one
  // code unit, which the pattern (\p{Cs}) marks.
  const chars = [...text];
  const minority = minorityLetters(chars);
  const spaces = shownSpaces(chars);
  /** Whether the last thing drawn can carry a combining mark: a character drawn as text. */
  let carrier = false;
  /** Combining marks drawn in a row on the current character. */
  let stacked = 0;
  const mark = (code: string) => {
    flush();
    out.push({ kind: 'mark', code });
    carrier = false;
    stacked = 0;
  };
  for (let i = 0; i < chars.length; i++) {
    const ch = chars[i]!;
    const cp = ch.codePointAt(0)!;
    if (cp === LF || (cp === CR && chars[i + 1] === '\n')) {
      const crlf = cp === CR;
      if (crlf) i++; // the LF of a CR LF
      if (oneLine) {
        flush();
        out.push({ kind: 'break', crlf });
      } else {
        run += crlf ? '\r\n' : '\n';
      }
      carrier = false;
      stacked = 0;
      continue;
    }
    if (isMarked(cp) || minority.has(i)) {
      mark(codeName(cp));
      continue;
    }
    if (spaces.has(i)) {
      flush();
      out.push({ kind: 'space' });
      carrier = false;
      stacked = 0;
      continue;
    }
    if (COMBINING.test(ch)) {
      if (!carrier || stacked >= 2) {
        mark(codeName(cp));
        continue;
      }
      stacked++;
      run += ch;
      continue;
    }
    // A space or a tab carries no combining mark: one after it is shown.
    carrier = cp !== SPACE && cp !== TAB;
    stacked = 0;
    run += ch;
  }
  flush();
  return out;
}

/** The text the pieces were cut from, exactly: marks, spaces and breaks given back. */
export function unmarkPieces(pieces: Piece[]): string {
  return pieces
    .map((p) => {
      if (p.kind === 'text') return p.text;
      if (p.kind === 'space') return ' ';
      if (p.kind === 'break') return p.crlf ? '\r\n' : '\n';
      return String.fromCodePoint(parseInt(p.code.slice(2), 16));
    })
    .join('');
}

/** Whether a text holds a character that markPieces marks (line breaks and spaces aside): what the notices are about. */
export function hasMarked(text: string): boolean {
  return markPieces(text).some((p) => p.kind === 'mark');
}

/** The opening and closing signs of a mark written as plain text. */
export const PLAIN_OPEN = '⟦';
export const PLAIN_CLOSE = '⟧';
/** A line break written as plain text. */
export const PLAIN_BREAK = '↵';
/** A space shown as a mark, on screen and as plain text. */
export const SPACE_MARK = '␣';

/**
 * The text with every mark written as plain text, for the places where the
 * browser takes no markup: the text of an option, a title or a label read
 * aloud. "a⟦U+202E⟧b"; a line break becomes "↵", since none of those places
 * shows one, and a space that is easy to miss "␣".
 */
export function plainMarked(text: string): string {
  return markPieces(text, true)
    .map((p) => (p.kind === 'text' ? p.text : p.kind === 'break' ? PLAIN_BREAK : p.kind === 'space' ? SPACE_MARK : `${PLAIN_OPEN}${p.code}${PLAIN_CLOSE}`))
    .join('');
}

/** The marked characters a text holds, in order (for tests and checks). */
export function markedIn(text: string): string[] {
  return markPieces(text)
    .filter((p): p is { kind: 'mark'; code: string } => p.kind === 'mark')
    .map((p) => p.code);
}

/** What a field's value holds that is easy to miss: characters shown as marks, or a space at its start or end. */
export function fieldNotes(value: string): { marked: boolean; edgeSpace: boolean } {
  return { marked: hasMarked(value), edgeSpace: value !== '' && (value.startsWith(' ') || value.endsWith(' ')) };
}
