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
// The price: an emoji built with U+200D or U+FE0F shows those as marks. A
// value is shown as it is stored.

/** Everything marked, before the exceptions for tab and line break. */
const MARKED = /[\p{Cc}\p{Cf}\p{Cs}\p{Zl}\p{Zp}\p{Default_Ignorable_Code_Point}]/u;

/** The same test as a global pattern, to find marked characters in a whole text. */
const MARKED_ANY = /[\p{Cc}\p{Cf}\p{Cs}\p{Zl}\p{Zp}\p{Default_Ignorable_Code_Point}]/gu;

const TAB = 0x09;
const LF = 0x0a;
const CR = 0x0d;

/** How a code point is written in a mark: "U+202E", "U+E0041". */
export function codeName(cp: number): string {
  return `U+${cp.toString(16).toUpperCase().padStart(4, '0')}`;
}

/** Whether the character is marked rather than drawn (a tab and a line feed never are; a CR is handled by markPieces). */
export function isMarked(cp: number): boolean {
  if (cp === TAB || cp === LF) return false;
  return MARKED.test(String.fromCodePoint(cp));
}

export type Piece =
  | { kind: 'text'; text: string }
  /** A character shown as its mark. */
  | { kind: 'mark'; code: string }
  /** A line break shown as a mark, in one-line mode. */
  | { kind: 'break' };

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
  for (let i = 0; i < chars.length; i++) {
    const ch = chars[i]!;
    const cp = ch.codePointAt(0)!;
    if (cp === LF || (cp === CR && chars[i + 1] === '\n')) {
      if (cp === CR) i++; // the LF of a CR LF
      if (oneLine) {
        flush();
        out.push({ kind: 'break' });
      } else {
        run += cp === CR ? '\r\n' : '\n';
      }
      continue;
    }
    if (isMarked(cp)) {
      flush();
      out.push({ kind: 'mark', code: codeName(cp) });
      continue;
    }
    run += ch;
  }
  flush();
  return out;
}

/** Whether a text holds anything that markPieces would mark (line breaks aside). */
export function hasMarked(text: string): boolean {
  return markPieces(text).some((p) => p.kind === 'mark');
}

/** The opening and closing signs of a mark written as plain text. */
export const PLAIN_OPEN = '⟦';
export const PLAIN_CLOSE = '⟧';
/** A line break written as plain text. */
export const PLAIN_BREAK = '↵';

/**
 * The text with every mark written as plain text, for the places where the
 * browser takes no markup: the text of an option, a title or a label read
 * aloud. "a⟦U+202E⟧b"; a line break becomes "↵", since none of those places
 * shows one.
 */
export function plainMarked(text: string): string {
  return markPieces(text, true)
    .map((p) => (p.kind === 'text' ? p.text : p.kind === 'break' ? PLAIN_BREAK : `${PLAIN_OPEN}${p.code}${PLAIN_CLOSE}`))
    .join('');
}

/** The marked characters a text holds, in order (for tests and checks). */
export function markedIn(text: string): string[] {
  return markPieces(text)
    .filter((p): p is { kind: 'mark'; code: string } => p.kind === 'mark')
    .map((p) => p.code);
}

/** Exported for the browser checks, which run the same pattern in the page. */
export const MARKED_SOURCE = MARKED_ANY.source;
