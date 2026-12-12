// The explorer's tree without the screen: which rows show, in which order and
// at which depth, what the search box keeps, and where a key moves the focus
// (the WAI-ARIA tree pattern: arrows, Home, End, type-ahead). The screen
// (screens/Explorer.tsx) builds the nodes from what the program answered and
// draws the rows this returns.

export interface TreeNode<T = unknown> {
  key: string;
  /** What the search box and type-ahead read. */
  label: string;
  /** null: a leaf. [] or more: a node that opens (its children may be status rows while they load). */
  children: TreeNode<T>[] | null;
  /** A row that is not a thing of the database (loading, a problem, "more"): never matched by the search. */
  status?: boolean;
  data: T;
}

export interface Row<T = unknown> {
  node: TreeNode<T>;
  depth: number;
  parent: string | null;
  expanded: boolean;
  /** The row's place among its siblings, from 1, and their number (aria-posinset, aria-setsize). */
  pos: number;
  size: number;
}

/**
 * The rows that show. isOpen says whether a node is expanded. With a search
 * text, every loaded node is looked at: a row shows when its label holds the
 * text (letter case aside) or one of its descendants' does, and the rows on
 * the way to a match show expanded; status rows show only under a match.
 */
export function visibleRows<T>(roots: TreeNode<T>[], isOpen: (node: TreeNode<T>) => boolean, query = '', locale = 'en'): Row<T>[] {
  const q = query.trim().toLocaleLowerCase(locale);
  const out: Row<T>[] = [];
  if (q === '') {
    const walk = (nodes: TreeNode<T>[], depth: number, parent: string | null) => {
      nodes.forEach((node, i) => {
        const expanded = node.children !== null && isOpen(node);
        out.push({ node, depth, parent, expanded, pos: i + 1, size: nodes.length });
        if (expanded && node.children) walk(node.children, depth + 1, node.key);
      });
    };
    walk(roots, 0, null);
    return out;
  }
  const matches = (node: TreeNode<T>) => !node.status && node.label.toLocaleLowerCase(locale).includes(q);
  const keep = new Map<string, boolean>();
  const mark = (node: TreeNode<T>): boolean => {
    let any = matches(node);
    for (const child of node.children ?? []) if (mark(child)) any = true;
    keep.set(node.key, any);
    return any;
  };
  roots.forEach(mark);
  const walk = (nodes: TreeNode<T>[], depth: number, parent: string | null, underMatch: boolean) => {
    const shown = nodes.filter((n) => keep.get(n.key) || (underMatch && n.status));
    shown.forEach((node, i) => {
      const self = matches(node);
      const below = (node.children ?? []).some((c) => keep.get(c.key));
      const expanded = node.children !== null && (below || (self && isOpen(node)));
      out.push({ node, depth, parent, expanded, pos: i + 1, size: shown.length });
      if (expanded && node.children) walk(node.children, depth + 1, node.key, self || underMatch);
    });
  };
  walk(roots, 0, null, false);
  return out;
}

export type TreeAction =
  | { kind: 'focus'; key: string }
  | { kind: 'expand'; key: string }
  | { kind: 'collapse'; key: string }
  | { kind: 'activate'; key: string };

/** What a key does on the focused row; null when the key means nothing to the tree. */
export function treeKey<T>(rows: Row<T>[], focused: string | null, key: string): TreeAction | null {
  if (rows.length === 0) return null;
  const at = Math.max(0, rows.findIndex((r) => r.node.key === focused));
  const row = rows[at]!;
  switch (key) {
    case 'ArrowDown':
      return at + 1 < rows.length ? { kind: 'focus', key: rows[at + 1]!.node.key } : null;
    case 'ArrowUp':
      return at > 0 ? { kind: 'focus', key: rows[at - 1]!.node.key } : null;
    case 'Home':
      return { kind: 'focus', key: rows[0]!.node.key };
    case 'End':
      return { kind: 'focus', key: rows[rows.length - 1]!.node.key };
    case 'ArrowRight':
      if (row.node.children === null) return null;
      if (!row.expanded) return { kind: 'expand', key: row.node.key };
      return at + 1 < rows.length && rows[at + 1]!.parent === row.node.key ? { kind: 'focus', key: rows[at + 1]!.node.key } : null;
    case 'ArrowLeft':
      if (row.expanded) return { kind: 'collapse', key: row.node.key };
      return row.parent !== null ? { kind: 'focus', key: row.parent } : null;
    case 'Enter':
      return { kind: 'activate', key: row.node.key };
    default:
      return null;
  }
}

/**
 * Type-ahead: the next row after the focused one (going round) whose label
 * starts with what was typed, letter case aside; null when none does. A
 * typed run of one letter repeated moves through the rows that start with it.
 */
export function typeAhead<T>(rows: Row<T>[], focused: string | null, typed: string, locale = 'en'): string | null {
  if (typed === '' || rows.length === 0) return null;
  const lower = typed.toLocaleLowerCase(locale);
  const same = [...lower].every((ch) => ch === lower[0]);
  const want = same ? lower[0]! : lower;
  const at = rows.findIndex((r) => r.node.key === focused);
  // A longer text keeps the focused row when it still matches; one letter moves on.
  const startOffset = same ? 1 : 0;
  for (let k = 0; k < rows.length; k++) {
    const row = rows[(Math.max(at, 0) + startOffset + k) % rows.length]!;
    if (!row.node.status && row.node.label.toLocaleLowerCase(locale).startsWith(want)) return row.node.key;
  }
  return null;
}
