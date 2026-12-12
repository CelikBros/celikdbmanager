import { useEffect, useRef, type KeyboardEvent } from 'react';

import { useI18n } from '../i18n/context.tsx';
import type { TextKey } from '../i18n/i18n.ts';
import type { TreeAct } from '../lib/design.ts';
import { Icon, type IconName } from '../ui/Icon.tsx';
import '../styles/design.css';

// What the tree offers on a group of tables and on a table, where the
// connection changes tables (lib/design.ts, treeActs): a new table; the
// table's designer, a rename, an emptying and a drop. Where the connection
// does not offer changes of structure, neither the button nor the menu exists.
// The menu opens from its button on the row, from the other mouse button on
// the row, or from the keyboard on the row (the context-menu key, Shift+F10);
// the arrows move in it, Esc closes it and gives the focus back to the row.

const ACT_TEXT: Record<TreeAct, TextKey> = {
  new: 'design.act.new',
  design: 'design.act.design',
  rename: 'design.act.rename',
  truncate: 'design.act.truncate',
  drop: 'design.act.drop',
};

const ACT_ICON: Record<TreeAct, IconName> = { new: 'plus', design: 'edit', rename: 'edit', truncate: 'x', drop: 'trash' };

/** The button on a row that opens its menu. */
export function TreeMenuButton({ open, onOpen }: { open: boolean; onOpen: () => void }) {
  const { t } = useI18n();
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
      title={t('design.act.menu')}
      aria-label={t('design.act.menu')}
      data-testid="tree-act-menu"
    >
      <Icon name="sliders" size="s" />
    </button>
  );
}

/** The menu of a row's actions, shown under the row. */
export function TreeMenu({ acts, onAct, onClose }: { acts: TreeAct[]; onAct: (act: TreeAct) => void; onClose: () => void }) {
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
      aria-label={t('design.act.menu')}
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
