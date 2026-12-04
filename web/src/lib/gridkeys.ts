// Moving inside a grid with the keyboard (ui/Cells.tsx, DataGrid). The grid is
// one Tab stop; the arrow keys move between its headers (row -1) and its cells.

export interface GridPos {
  /** -1 for the header row. */
  row: number;
  col: number;
}

/** How many rows Page Up and Page Down move. */
export const PAGE_ROWS = 10;

/** The place a key moves to, or null when the key does not move. */
export function gridMove(at: GridPos, key: string, ctrl: boolean, rows: number, cols: number): GridPos | null {
  if (cols === 0) return null;
  const last = rows - 1;
  const clampRow = (r: number) => Math.max(-1, Math.min(last, r));
  const clampCol = (c: number) => Math.max(0, Math.min(cols - 1, c));
  let next: GridPos;
  switch (key) {
    case 'ArrowUp':
      next = { row: clampRow(at.row - 1), col: at.col };
      break;
    case 'ArrowDown':
      next = { row: clampRow(at.row + 1), col: at.col };
      break;
    case 'ArrowLeft':
      next = { row: at.row, col: clampCol(at.col - 1) };
      break;
    case 'ArrowRight':
      next = { row: at.row, col: clampCol(at.col + 1) };
      break;
    case 'Home':
      next = ctrl ? { row: rows > 0 ? 0 : -1, col: 0 } : { row: at.row, col: 0 };
      break;
    case 'End':
      next = ctrl ? { row: last, col: cols - 1 } : { row: at.row, col: cols - 1 };
      break;
    case 'PageUp':
      next = { row: clampRow(at.row - PAGE_ROWS), col: at.col };
      break;
    case 'PageDown':
      next = { row: clampRow(at.row + PAGE_ROWS), col: at.col };
      break;
    default:
      return null;
  }
  return next;
}
