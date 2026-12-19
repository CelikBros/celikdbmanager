import { useEffect, useRef, type KeyboardEvent } from 'react';

import { useI18n } from '../i18n/context.tsx';
import type { TextKey } from '../i18n/i18n.ts';
import { clickActs, type TreeAct } from '../lib/design.ts';
import type { TransferKind } from '../lib/transfer.ts';
import { Icon, type IconName } from '../ui/Icon.tsx';
import '../styles/design.css';

// What the tree offers on a row. On a group of tables and on a table, where
// the connection changes tables (lib/design.ts, treeActs): a new table; the
// table's designer, a rename, an emptying and a drop. On a database, where the
// connection offers them (lib/transfer.ts, transferActs): its export and its
// import. Where the connection offers none, neither the button nor the menu
// exists. The menu opens from its button on the row, from the other mouse
// button on the row, or from the keyboard on the row (the context-menu key,
// Shift+F10); the arrows move in it, Esc closes it and gives the focus back to
// the row. A new table is also on a button of its own on the tables' group,
// shown at all times (lib/design.ts, rowButtonAct), so that an empty database
// shows the way to its first table without a menu being opened.

/** An action of a row's menu. */
export type RowAct = TreeAct | TransferKind;

const ACT_TEXT: Record<RowAct, TextKey> = {
  new: 'design.act.new',
  design: 'design.act.design',
  rename: 'design.act.rename',
  truncate: 'design.act.truncate',
  drop: 'design.act.drop',
  export: 'xfer.act.export',
  import: 'xfer.act.import',
};

const ACT_ICON: Record<RowAct, IconName> = { new: 'plus', design: 'edit', rename: 'edit', truncate: 'x', drop: 'trash', export: 'export', import: 'import' };

/** The button on a row that opens its menu. label: what the menu holds; the tables' actions when absent. */
export function TreeMenuButton({ open, onOpen, label }: { open: boolean; onOpen: () => void; label?: string }) {
  const { t } = useI18n();
  const name = label ?? t('design.act.menu');
  return (
    <button
      type="button"
      className="btn btn-icon row-act"
      tabIndex={-1}
      aria-haspopup="menu"
      aria-expanded={open}
      onClick={(e) => {
        e.stopPropagation();
        onOpen();
      }}
      title={name}
      aria-label={name}
      data-testid="tree-act-menu"
    >
      <Icon name="sliders" size="s" />
    </button>
  );
}

/**
 * The button on a row for the one action it shows at all times (a new
 * table): it does what the menu's item does. Out of the Tab order, as the
 * row's other buttons are: the tree keeps one Tab stop, and the keyboard
 * reaches the same action through the row's menu.
 */
export function TreeActButton({ act, onAct }: { act: 'new'; onAct: () => void }) {
  const { t } = useI18n();
  const name = t(ACT_TEXT[act]);
  return (
    <button
      type="button"
      className="btn btn-icon row-new"
      tabIndex={-1}
      onClick={(e) => {
        e.stopPropagation();
        // The second click of a double click opens no second designer (lib/design.ts, clickActs).
        if (clickActs(e.detail)) onAct();
      }}
      title={name}
      aria-label={name}
      data-testid={`tree-${act}`}
    >
      <Icon name={ACT_ICON[act]} size="s" />
    </button>
  );
}

/** The menu of a row's actions, shown under the row. */
export function TreeMenu({ acts, label, onAct, onClose }: { acts: RowAct[]; label?: string; onAct: (act: RowAct) => void; onClose: () => void }) {
  const { t } = useI18n();
  const ref = useRef<HTMLDivElement>(null);
  useEffect(() => {
    ref.current?.querySelector<HTMLElement>('[role="menuitem"]')?.focus();
  }, []);
  const onKey = (e: KeyboardEvent<HTMLDivElement>) => {
    const items = [...(ref.current?.querySelectorAll<HTMLElement>('[role="menuitem"]') ?? [])];
    const at = items.findIndex((x) => x === document.activeElement);
    let to: number | null = null;
    if (e.key === 'ArrowDown') to = (at + 1) % items.length;
    else if (e.key === 'ArrowUp') to = (at - 1 + items.length) % items.length;
    else if (e.key === 'Home') to = 0;
    else if (e.key === 'End') to = items.length - 1;
    else if (e.key === 'Escape' || e.key === 'Tab') {
      e.preventDefault();
      e.stopPropagation();
      onClose();
      return;
    }
    if (to === null) return;
    e.preventDefault();
    e.stopPropagation();
    items[to]?.focus();
  };
  return (
    <div
      ref={ref}
      className="tree-menu"
      role="menu"
      aria-label={label ?? t('design.act.menu')}
      onKeyDown={onKey}
      onBlur={(e) => {
        if (!(e.relatedTarget instanceof Node && e.currentTarget.contains(e.relatedTarget))) onClose();
      }}
      data-testid="tree-menu"
    >
      {acts.map((a) => (
        <button
          key={a}
          type="button"
          role="menuitem"
          tabIndex={-1}
          className={`tree-menu-item${a === 'drop' || a === 'truncate' ? ' danger' : ''}`}
          onMouseDown={(e) => e.preventDefault()}
          onClick={(e) => {
            e.stopPropagation();
            onAct(a);
          }}
          data-testid={`tree-act-${a}`}
        >
          <Icon name={ACT_ICON[a]} size="s" />
          {t(ACT_TEXT[a])}
        </button>
      ))}
    </div>
  );
}
