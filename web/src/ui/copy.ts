// What a copy puts on the clipboard. The screens show a text with marks in it
// (ui/Shown.tsx): "␣" for a space that is easy to miss, "U+202E" for a
// character that draws nothing or reorders its neighbours, "↵" for a line
// break in a one-line place. Copied as drawn, those would give the person a
// different text from the one stored. So when a selection holds any shown
// text, the page writes the clipboard itself: the real text, exactly, with
// each mark given back as the character it stands for (data-mark), a
// selection that starts or ends inside a mark taking that whole character.
//
// The screens' own labels for what is not a text (NULL, the empty text,
// binary data: data-label) are copied as nothing: the clipboard holds only
// text, and none of the label's words is in the value. Between the cells of
// a table the copy puts a tab, between rows and between blocks a line break.
// A selection inside a text field, or one that holds no shown text, is
// copied by the browser as usual.

const BLOCK = new Set(['P', 'DIV', 'LI', 'PRE', 'H1', 'H2', 'H3', 'H4', 'SECTION', 'ARTICLE', 'HEADER', 'UL', 'OL', 'DL', 'DT', 'DD', 'TABLE', 'THEAD', 'TBODY', 'TR']);

/** The character a mark stands for, from its data-mark. */
function markText(el: Element): string {
  const code = el.getAttribute('data-mark') ?? '';
  if (code === 'break') return el.getAttribute('data-crlf') === 'true' ? '\r\n' : '\n';
  const m = /^U\+([0-9A-F]{4,6})$/.exec(code);
  return m ? String.fromCodePoint(parseInt(m[1]!, 16)) : '';
}

/** The text of a selection, with marks given back and labels left out. */
export function selectionText(range: Range): string {
  let out = '';
  let lastCellRow: Element | null = null;
  const separate = (sep: string) => {
    if (out !== '' && !out.endsWith('\n') && !out.endsWith(sep)) out += sep;
  };
  const walk = (node: Node, inCell: boolean) => {
    if (!range.intersectsNode(node)) return;
    if (node.nodeType === Node.TEXT_NODE) {
      const text = node.nodeValue ?? '';
      const start = node === range.startContainer ? range.startOffset : 0;
      const end = node === range.endContainer ? range.endOffset : text.length;
      out += text.slice(start, end);
      return;
    }
    if (!(node instanceof Element)) return;
    if (node.getAttribute('aria-hidden') === 'true') return;
    if (node.hasAttribute('data-mark')) {
      out += markText(node);
      return;
    }
    if (node.hasAttribute('data-label')) return;
    const cell = node.tagName === 'TD' || node.tagName === 'TH';
    if (cell) {
      const row = node.parentElement;
      if (row !== null && row === lastCellRow) out += '\t';
      else separate('\n');
      lastCellRow = row;
    } else if (BLOCK.has(node.tagName) && !inCell) {
      // Inside a cell the value's own boxes are not lines of their own.
      separate('\n');
    }
    for (const child of Array.from(node.childNodes)) walk(child, inCell || cell);
  };
  const root = range.commonAncestorContainer;
  // A selection inside one text node: its slice, or the mark it is in.
  if (root.nodeType === Node.TEXT_NODE) {
    const holder = root.parentElement?.closest('[data-mark]');
    if (holder) return markText(holder);
    if (root.parentElement?.closest('[data-label]')) return '';
    return (root.nodeValue ?? '').slice(range.startOffset, range.endOffset);
  }
  walk(root, root instanceof Element && root.closest('td, th') !== null);
  return out;
}

function holdsShown(range: Range): boolean {
  const root = range.commonAncestorContainer;
  const el = root instanceof Element ? root : root.parentElement;
  if (!el) return false;
  if (el.closest('[data-shown], [data-label]')) return true;
  return Array.from(el.querySelectorAll('[data-shown], [data-label]')).some((n) => range.intersectsNode(n));
}

/** Installs the copy handler on the page; returns what removes it. */
export function installCopy(doc: Document): () => void {
  const onCopy = (event: ClipboardEvent) => {
    const active = doc.activeElement;
    if (active instanceof HTMLTextAreaElement || active instanceof HTMLInputElement) return;
    const sel = doc.getSelection();
    if (!sel || sel.rangeCount === 0 || sel.isCollapsed || !event.clipboardData) return;
    const ranges = Array.from({ length: sel.rangeCount }, (_, i) => sel.getRangeAt(i));
    if (!ranges.some(holdsShown)) return;
    event.clipboardData.setData('text/plain', ranges.map(selectionText).join('\n'));
    event.preventDefault();
  };
  doc.addEventListener('copy', onCopy);
  return () => doc.removeEventListener('copy', onCopy);
}
