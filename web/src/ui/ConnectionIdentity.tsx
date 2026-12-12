import { useI18n } from '../i18n/context.tsx';
import { summaryItems } from '../lib/form.ts';
import type { Connection, Driver } from '../lib/wire.ts';
import { Shown } from './Shown.tsx';

// What tells one saved connection from another: the kind of database, then
// each value that says where it goes, labelled with its field (server
// address, port, user, database). Every window that names a connection shows
// this with the name, since two connections may have the same name.

export function ConnectionIdentity({ connection, driver, testId }: { connection: Connection; driver: Driver | null; testId?: string }) {
  const { t, dt } = useI18n();
  return (
    <span className="conn-meta" data-testid={testId}>
      <span className="conn-engine">{driver ? driver.name : <Shown text={connection.driver} oneLine />}</span>
      {driver &&
        summaryItems(driver.form, connection.values).map((item) => (
          <span key={item.key} className="conn-part" data-field={item.key}>
            {' · '}
            <span className="muted">{t('conn.part', { label: dt(item.label) })}</span> <Shown text={item.value} oneLine />
          </span>
        ))}
    </span>
  );
}
