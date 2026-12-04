import { useCallback, useEffect, useRef, useState, type ReactNode } from 'react';

import { useI18n } from '../i18n/context.tsx';
import { connectionPath, type Client } from '../lib/api.ts';
import { nextRefusals, saysBusy } from '../lib/busy.ts';
import type { DbObject, Level, Ref } from '../lib/wire.ts';
import { plainMarked } from '../lib/marks.ts';
import { Busy, ErrorGuide } from '../ui/Guidance.tsx';
import { Say, Shown } from '../ui/Shown.tsx';

// What the driver lists, level by level, loaded when a container is opened
// (POST /connections/{id}/list; the path travels in the body). Names are shown
// exactly as the engine stores them: spaces, quotes, letter case and every
// alphabet included, every character that draws nothing or reorders its
// neighbours as a mark (ui/Shown.tsx). A name too long for the list wraps:
// it is never cut.
//
// The list refreshes by itself: every open container is listed again every
// 30 seconds, and at once when it is opened again, while what is shown stays
// in place (open containers stay open, the picked table stays picked). When
// the table or view that is picked is no longer listed, the tree says so. A
// refresh that fails keeps the list shown; when the program refused one a few
// times in a row because it makes as many large answers as it makes at once,
// the tree says so, once (lib/busy.ts).
// Reading the list extends nothing (lib/api.ts).

/** How often the open containers are listed again. */
export const TREE_REFRESH_MS = 30_000;

/** Whether a listing of the picked relation's container still holds it. */
type Named = { name: string; kind: string };

export function stillListed(objects: Named[], ref: Named): boolean {
  return objects.some((o) => o.name === ref.name && o.kind === ref.kind);
}

/** What a tree item's title says: the whole name, then the database's comment. */
export function itemTitle(o: Pick<DbObject, 'name' | 'comment'>): string {
  return o.comment ? `${plainMarked(o.name)}\n${plainMarked(o.comment)}` : plainMarked(o.name);
}

type Node = { status: 'loading' } | { status: 'loaded'; objects: DbObject[]; more: boolean } | { status: 'failed'; error: unknown };

const keyOf = (path: string[]) => JSON.stringify(path);

export const RELATION_KINDS = new Set(['table', 'view']);

export function Tree({ client, connId, levels, version, selectedRelation, selectedContainer, onContainer, onRelation }: {
  client: Client;
  connId: string;
  levels: Level[];
  /** Changes when a run may have changed what is listed: open containers are listed again. */
  version: number;
  selectedRelation: Ref | null;
  selectedContainer: string[];
  onContainer: (path: string[]) => void;
  onRelation: (ref: Ref) => void;
}) {
  const { t, dt } = useI18n();
  const [nodes, setNodes] = useState<Record<string, Node>>({});
  const [expanded, setExpanded] = useState<Set<string>>(() => new Set([keyOf([])]));
  const expandedRef = useRef(expanded);
  expandedRef.current = expanded;
  // The newest request for each container: an older answer arriving after a
  // newer one is dropped.
  const asked = useRef(new Map<string, number>());
  /** Each container's refreshes refused in a row for being busy (lib/busy.ts). */
  const [refusals, setRefusals] = useState<Record<string, number>>({});

  const load = useCallback(
    async (path: string[], quiet = false) => {
      const k = keyOf(path);
      const n = (asked.current.get(k) ?? 0) + 1;
      asked.current.set(k, n);
      if (!quiet) setNodes((all) => ({ ...all, [k]: { status: 'loading' } }));
      try {
        const out = await client.post<{ objects: DbObject[]; more?: boolean }>(connectionPath(connId, '/list'), { path });
        if (asked.current.get(k) !== n) return;
        setNodes((all) => ({ ...all, [k]: { status: 'loaded', objects: out.objects, more: out.more === true } }));
        setRefusals((all) => (all[k] ? { ...all, [k]: 0 } : all));
      } catch (error) {
        if (asked.current.get(k) !== n) return;
        setRefusals((all) => ({ ...all, [k]: nextRefusals(all[k] ?? 0, error) }));
        // A refresh that fails keeps the list shown; one asked for shows why.
        setNodes((all) => (quiet && all[k]?.status === 'loaded' ? all : { ...all, [k]: { status: 'failed', error } }));
      }
    },
    [client, connId],
  );

  const refreshOpen = useCallback(() => {
    for (const k of expandedRef.current) void load(JSON.parse(k) as string[], true);
  }, [load]);

  useEffect(() => {
    const timer = setInterval(refreshOpen, TREE_REFRESH_MS);
    return () => clearInterval(timer);
  }, [refreshOpen]);

  useEffect(() => {
    void load([]);
  }, [load]);

  // After a run that may have changed the structure, list the open containers again.
  useEffect(() => {
    if (version === 0) return;
    refreshOpen();
  }, [version, refreshOpen]);

  const toggle = (path: string[]) => {
    const k = keyOf(path);
    const open = expanded.has(k);
    setExpanded((s) => {
      const next = new Set(s);
      if (open) next.delete(k);
      else next.add(k);
      return next;
    });
    // Opened again, a container is listed again at once; what it showed
    // before stays until the answer comes.
    if (!open) void load(path, nodes[k]?.status === 'loaded');
    onContainer(path);
  };

  const kindWord = (o: DbObject, depth: number): ReactNode => {
    if (o.container && levels[depth] && levels[depth].kind === o.kind) return dt(levels[depth].title);
    if (o.kind === 'table') return t('kind.table');
    if (o.kind === 'view') return t('kind.view');
    return <Shown text={o.kind} oneLine />;
  };

  const renderChildren = (path: string[]) => {
    const node = nodes[keyOf(path)];
    if (!node || node.status === 'loading') return <Busy testId="tree-loading">{t('tree.loading')}</Busy>;
    if (node.status === 'failed') {
      return (
        <ErrorGuide
          error={node.error}
          testId="tree-failed"
          action={
            <button type="button" className="btn btn-small" onClick={() => void load(path)}>
              {t('action.try_again')}
            </button>
          }
        />
      );
    }
    if (node.objects.length === 0) return <p className="muted tree-empty">{t('tree.empty')}</p>;
    return (
      <>
      <ul className="tree-list" role="group">
        {node.objects.map((o) => {
          const childPath = [...path, o.name];
          const k = keyOf(childPath);
          if (o.container) {
            const open = expanded.has(k);
            const here = keyOf(selectedContainer) === k;
            return (
              <li key={`${o.kind}:${o.name}`} className="tree-item">
                <button
                  type="button"
                  className={`tree-node${here ? ' is-here' : ''}`}
                  aria-expanded={open}
                  onClick={() => toggle(childPath)}
                  title={itemTitle(o)}
                  data-testid="tree-container"
                  data-name={o.name}
                >
                  <span className="tree-mark" aria-hidden="true">
                    {open ? '▾' : '▸'}
                  </span>
                  <Shown text={o.name} oneLine className="name" />
                  <span className="tree-kind">{kindWord(o, path.length)}</span>
                </button>
                {open && <div className="tree-children">{renderChildren(childPath)}</div>}
              </li>
            );
          }
          const relation = RELATION_KINDS.has(o.kind);
          const selected =
            selectedRelation !== null && selectedRelation.name === o.name && selectedRelation.kind === o.kind && keyOf(selectedRelation.path) === keyOf(path);
          return (
            <li key={`${o.kind}:${o.name}`} className="tree-item">
              {relation ? (
                <button
                  type="button"
                  className={`tree-leaf${selected ? ' is-selected' : ''}`}
                  aria-current={selected ? 'true' : undefined}
                  onClick={() => onRelation({ path, kind: o.kind, name: o.name })}
                  title={itemTitle(o)}
                  data-testid="tree-relation"
                  data-name={o.name}
                >
                  <Shown text={o.name} oneLine className="name" />
                  <span className="tree-kind">{kindWord(o, path.length)}</span>
                </button>
              ) : (
                <span className="tree-leaf tree-other" title={itemTitle(o)}>
                  <Shown text={o.name} oneLine className="name" />
                  <span className="tree-kind">{kindWord(o, path.length)}</span>
                </span>
              )}
            </li>
          );
        })}
      </ul>
      {node.more && <p className="muted small tree-empty" data-testid="tree-more">{t('tree.more')}</p>}
      </>
    );
  };

  const pickedNode = selectedRelation ? nodes[keyOf(selectedRelation.path)] : undefined;
  const pickedGone = selectedRelation !== null && pickedNode?.status === 'loaded' && !pickedNode.more && !stillListed(pickedNode.objects, selectedRelation);

  return (
    <nav className="tree" aria-label={t('tree.label')} data-testid="tree">
      {pickedGone && selectedRelation && (
        <p className="field-warning tree-gone" role="status" data-testid="tree-gone">
          <Say
            k="tree.gone"
            data={{ name: selectedRelation.name }}
            vars={{ kind: selectedRelation.kind === 'view' ? t('kind.view') : selectedRelation.kind === 'table' ? t('kind.table') : plainMarked(selectedRelation.kind) }}
          />
        </p>
      )}
      {renderChildren([])}
      {/* Said once for the whole tree, whichever open lists were refused. */}
      {Object.values(refusals).some(saysBusy) && (
        <p className="muted small tree-empty" role="status" data-testid="tree-busy">
          {t('tree.busy')}
        </p>
      )}
    </nav>
  );
}
