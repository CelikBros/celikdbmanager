import { useCallback, useEffect, useRef, useState } from 'react';

import { useI18n } from '../i18n/context.tsx';
import { connectionPath, type Client } from '../lib/api.ts';
import type { DbObject, Level, Ref } from '../lib/wire.ts';
import { Busy, ErrorGuide } from '../ui/Guidance.tsx';

// What the driver lists, level by level, loaded when a container is opened
// (POST /connections/{id}/list; the path travels in the body). Names are shown
// exactly as the engine stores them: spaces, quotes, letter case and every
// alphabet included.

type Node = { status: 'loading' } | { status: 'loaded'; objects: DbObject[] } | { status: 'failed'; error: unknown };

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

  const load = useCallback(
    async (path: string[], quiet = false) => {
      const k = keyOf(path);
      if (!quiet) setNodes((n) => ({ ...n, [k]: { status: 'loading' } }));
      try {
        const out = await client.post<{ objects: DbObject[] }>(connectionPath(connId, '/list'), { path });
        setNodes((n) => ({ ...n, [k]: { status: 'loaded', objects: out.objects } }));
      } catch (error) {
        setNodes((n) => ({ ...n, [k]: { status: 'failed', error } }));
      }
    },
    [client, connId],
  );

  useEffect(() => {
    void load([]);
  }, [load]);

  // After a run that may have changed the structure, list the open containers again.
  useEffect(() => {
    if (version === 0) return;
    for (const k of expandedRef.current) void load(JSON.parse(k) as string[], true);
  }, [version, load]);

  const toggle = (path: string[]) => {
    const k = keyOf(path);
    const open = expanded.has(k);
    setExpanded((s) => {
      const next = new Set(s);
      if (open) next.delete(k);
      else next.add(k);
      return next;
    });
    if (!open && nodes[k]?.status !== 'loaded') void load(path);
    onContainer(path);
  };

  const kindWord = (o: DbObject, depth: number): string => {
    if (o.container && levels[depth] && levels[depth].kind === o.kind) return dt(levels[depth].title);
    if (o.kind === 'table') return t('kind.table');
    if (o.kind === 'view') return t('kind.view');
    return o.kind;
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
                  title={o.comment || undefined}
                  data-testid="tree-container"
                  data-name={o.name}
                >
                  <span className="tree-mark" aria-hidden="true">
                    {open ? '▾' : '▸'}
                  </span>
                  <span className="name">{o.name}</span>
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
                  title={o.comment || undefined}
                  data-testid="tree-relation"
                  data-name={o.name}
                >
                  <span className="name">{o.name}</span>
                  <span className="tree-kind">{kindWord(o, path.length)}</span>
                </button>
              ) : (
                <span className="tree-leaf tree-other">
                  <span className="name">{o.name}</span>
                  <span className="tree-kind">{kindWord(o, path.length)}</span>
                </span>
              )}
            </li>
          );
        })}
      </ul>
    );
  };

  return (
    <nav className="tree" aria-label={t('tree.label')} data-testid="tree">
      {renderChildren([])}
    </nav>
  );
}
