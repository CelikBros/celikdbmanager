import type { ConnList } from '../app/Shell.tsx';
import { useI18n } from '../i18n/context.tsx';
import { numberText } from '../i18n/i18n.ts';
import { engineMark } from '../lib/engines.ts';
import { summaryParts } from '../lib/form.ts';
import { offersOpen, stateWords, type OpenConnection } from '../lib/openConn.ts';
import type { Connection, Driver } from '../lib/wire.ts';
import { Busy } from '../ui/Guidance.tsx';
import { EngineTag, Icon } from '../ui/Icon.tsx';
import { Shown } from '../ui/Shown.tsx';

// What the window shows while no document is open: what the program does,
// the first steps, the saved connections with Open, and the keys.

export function StartPage({ product, version, drivers, conns, idleLimit, onAdd, onManage, onOpen, ctlOf }: {
  product: string;
  version: string;
  drivers: Driver[];
  conns: ConnList;
  idleLimit: number | null;
  onAdd: () => void;
  onManage: () => void;
  onOpen: (c: Connection) => void;
  ctlOf: (id: string) => OpenConnection | undefined;
}) {
  const { t, lang } = useI18n();
  const engines = drivers.map((d) => d.name).join(', ');
  const list = conns.list ?? [];
  return (
    <div className="start" data-testid="start">
      <div className="start-main">
        <h1>{product}</h1>
        <p className="muted">{t('start.lead', { engines })}</p>
        <h2>{t('start.begin')}</h2>
        <button type="button" className="entry" onClick={onAdd} data-testid="add-connection">
          <Icon name="plus" />
          <span className="n">{t('conn.add')}</span>
          <span className="d" title={t('start.add_hint')}>{t('start.add_hint')}</span>
        </button>
        <button type="button" className="entry" onClick={onManage} data-testid="start-manage">
          <Icon name="plug" />
          <span className="n">{t('start.manage')}</span>
          <span className="d">{t('start.saved_n', { n: numberText(list.length, lang) })}</span>
        </button>
        <h2>{t('start.saved')}</h2>
        {conns.list === null && <Busy>{t('conn.loading')}</Busy>}
        {conns.list !== null && list.length === 0 && (
          <p className="muted" data-testid="conn-empty">
            {t('conn.empty.title')} {t('conn.empty.next')}
          </p>
        )}
        {list.length > 0 && (
          <ul className="saved" aria-label={t('start.saved')}>
            {list.map((c) => {
              const d = drivers.find((x) => x.id === c.driver);
              const mark = engineMark(drivers, c.driver);
              const phase = ctlOf(c.id)?.state.phase.kind ?? 'idle';
              return (
                <li key={c.id} className="saved-row" data-testid="start-row" data-name={c.name}>
                  <EngineTag letters={mark.letters} tone={mark.tone} />
                  <Shown text={c.name} oneLine className="name strong" />
                  <span className="mono muted">{d ? summaryParts(d.form, c.values).join(' · ') : ''}</span>
                  <button type="button" className="btn btn-line" onClick={() => onOpen(c)} disabled={!offersOpen(phase, d !== undefined)} data-testid="start-open">
                    <Icon name="open" />
                    {phase === 'open' ? t('start.is_open') : t('action.open')}
                  </button>
                </li>
              );
            })}
          </ul>
        )}
      </div>
      <StartSide version={version} idleLimit={idleLimit} />
    </div>
  );
}

/**
 * The panel way's start page: what the tool is opened for (the one
 * connection, which opens by itself, and the databases the panel named, for
 * display), the keys and the program. Nothing to add, manage or sign out of.
 */
export function PanelStart({ product, version, drivers, conns, idleLimit, databases, ctlOf }: {
  product: string;
  version: string;
  drivers: Driver[];
  conns: ConnList;
  idleLimit: number | null;
  databases: string[];
  ctlOf: (id: string) => OpenConnection | undefined;
}) {
  const { t } = useI18n();
  const list = conns.list ?? [];
  return (
    <div className="start" data-testid="start" data-way="panel">
      <div className="start-main">
        <h1>{product}</h1>
        <p className="muted">{t('panel.start.lead')}</p>
        <h2>{t('panel.start.connection')}</h2>
        {conns.list === null && <Busy>{t('conn.loading')}</Busy>}
        {list.length > 0 && (
          <ul className="saved" aria-label={t('panel.start.connection')}>
            {list.map((c) => {
              const d = drivers.find((x) => x.id === c.driver);
              const mark = engineMark(drivers, c.driver);
              const phase = ctlOf(c.id)?.state.phase ?? ({ kind: 'idle' } as const);
              return (
                <li key={c.id} className="saved-row" data-testid="start-row" data-name={c.name}>
                  <EngineTag letters={mark.letters} tone={mark.tone} />
                  <Shown text={c.name} oneLine className="name strong" />
                  <span className="mono muted">{d ? summaryParts(d.form, c.values).join(' · ') : ''}</span>
                  {/* Said as the tree and the list of saved connections say it (lib/openConn.ts, stateWords). */}
                  <span className="muted" data-testid="start-state">
                    {t(stateWords(phase))}
                  </span>
                </li>
              );
            })}
          </ul>
        )}
        <h2>{t('panel.databases')}</h2>
        {databases.length === 0 ? (
          <p className="muted" data-testid="panel-databases-none">
            {t('panel.databases_none')}
          </p>
        ) : (
          <ul className="panel-dbs" aria-label={t('panel.databases')} data-testid="panel-databases">
            {databases.map((name, i) => (
              <li key={i} data-testid="panel-database">
                <Icon name="db" size="s" />
                <Shown text={name} oneLine className="name" />
              </li>
            ))}
          </ul>
        )}
      </div>
      <StartSide version={version} idleLimit={idleLimit} />
    </div>
  );
}

function StartSide({ version, idleLimit }: { version: string; idleLimit: number | null }) {
  const { t } = useI18n();
  return (
    <aside className="start-side">
      <h2>{t('start.keys')}</h2>
      <dl className="keys">
        <dt>
          <kbd className="kbdk">{t('kbd.run')}</kbd>
        </dt>
        <dd>{t('start.key.run')}</dd>
        <dt>
          <kbd className="kbdk">{t('kbd.arrows')}</kbd>
        </dt>
        <dd>{t('start.key.tree')}</dd>
        <dt>
          <kbd className="kbdk">{t('kbd.enter')}</kbd>
        </dt>
        <dd>{t('start.key.open')}</dd>
        <dt>
          <kbd className="kbdk">{t('kbd.letters')}</kbd>
        </dt>
        <dd>{t('start.key.find')}</dd>
        <dt>
          <kbd className="kbdk">{t('kbd.delete')}</kbd>
        </dt>
        <dd>{t('start.key.close')}</dd>
      </dl>
      <h2>{t('start.program')}</h2>
      <dl className="keys">
        <dt className="muted">{t('start.version')}</dt>
        <dd>{version}</dd>
        {idleLimit !== null && (
          <>
            <dt className="muted">{t('start.session')}</dt>
            <dd>{t('status.idle', { minutes: idleLimit })}</dd>
          </>
        )}
      </dl>
    </aside>
  );
}
