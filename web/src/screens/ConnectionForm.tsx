import { useEffect, useId, useMemo, useRef, useState, type FormEvent } from 'react';

import { useI18n } from '../i18n/context.tsx';
import { numberText } from '../i18n/i18n.ts';
import { ApiError, connectionPath, type Client } from '../lib/api.ts';
import {
  anySecretGiven,
  buildBody,
  buildTestBody,
  buildUpdateBody,
  canClear,
  changed,
  check,
  damagedSecrets,
  initialSecrets,
  initialValues,
  isShown,
  keptSecrets,
  NAME_LENGTH,
  retypeStored,
  saveProblem,
  secretsMissing,
  secretsToRetype,
  storeFull,
  testNeedsRetype,
  type FieldProblem,
  type Secrets,
  type Values,
} from '../lib/form.ts';
import { engineMark } from '../lib/engines.ts';
import { readConnection } from '../lib/guard.ts';
import { Latest } from '../lib/latest.ts';
import { fieldNotes, plainMarked } from '../lib/marks.ts';
import type { Connection, Driver, Field, Server } from '../lib/wire.ts';
import { ConfirmDialog } from '../ui/Dialog.tsx';
import { keepTabInside } from '../ui/keepTab.ts';
import { Busy, ErrorGuide, Guidance } from '../ui/Guidance.tsx';
import { EngineTag, Icon } from '../ui/Icon.tsx';
import { Say, Shown } from '../ui/Shown.tsx';

// The connection form is drawn from the driver's own fields: their kinds,
// defaults, choices, conditions and secrets come from GET /drivers. The screen
// knows how to draw a kind and nothing about what a field means.
//
// A test's result belongs to the fields as they were when it was asked for:
// any change of a field takes it away, and the answer of a test asked before
// a change, or before a later test, is dropped (lib/latest.ts).

export function ConnectionForm({ client, drivers, stored, onDone, onReload }: {
  client: Client;
  drivers: Driver[];
  stored?: Connection;
  onDone: (saved: Connection | null) => void;
  /** Starts the form again from the stored connection as it is now. */
  onReload?: () => Promise<void>;
}) {
  const { t, dt, lang } = useI18n();
  const firstDriver = stored ? drivers.find((d) => d.id === stored.driver) : drivers[0];
  const [driverId, setDriverId] = useState(firstDriver?.id ?? '');
  const driver = drivers.find((d) => d.id === driverId);
  const fields = useMemo(() => driver?.form ?? [], [driver]);

  const start = useMemo(
    () => ({
      name: stored?.name ?? '',
      values: initialValues(fields, stored && stored.driver === driverId ? stored : undefined),
      secrets: initialSecrets(fields, stored && stored.driver === driverId ? stored : undefined),
    }),
    // The starting point changes only with the driver.
    [driverId],
  );
  const [name, setName] = useState(start.name);
  const [values, setValues] = useState<Values>(start.values);
  const [secrets, setSecrets] = useState<Secrets>(start.secrets);
  const [problems, setProblems] = useState<Record<string, FieldProblem>>({});
  /** Counts every change of the form: a test's result is shown only for the form it was asked for. */
  const [edits, setEdits] = useState(0);
  const tests = useRef(new Latest());
  const [testing, setTesting] = useState(false);
  const [testedRaw, setTested] = useState<{ at: number; result: { ok: true; server: Server } | { ok: false; error: unknown } } | null>(null);
  const tested = testedRaw !== null && testedRaw.at === edits ? testedRaw.result : null;
  const [saving, setSaving] = useState(false);
  const [saveError, setSaveError] = useState<unknown>(null);
  /** A save refused because no more can be stored: the store is full, or the connection's values together are too long. */
  const [saveRefused, setSaveRefused] = useState<{ kind: 'store_full'; which: 'count' | 'size' | 'either'; count: number; mib: number } | { kind: 'record'; limit: number } | null>(null);
  /** The bound a field's value passed, as the program said it: in bytes, the name's in characters. */
  const [limits, setLimits] = useState<Record<string, number | null>>({});
  /** Secret fields whose stored secret the program will not take back: no longer offered to keep. */
  const [noKeep, setNoKeep] = useState<string[]>([]);
  const [askDiscard, setAskDiscard] = useState(false);
  const [reloading, setReloading] = useState(false);
  const formRef = useRef<HTMLFormElement>(null);
  const dialogRef = useRef<HTMLDialogElement>(null);
  useEffect(() => {
    const dialog = dialogRef.current;
    if (!dialog) return;
    const before = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    if (!dialog.open) dialog.showModal();
    formRef.current?.querySelector<HTMLElement>('input:not([type="radio"]), select')?.focus();
    return () => {
      if (dialog.open) dialog.close();
      if (before && before.isConnected) before.focus();
    };
  }, []);
  const testReasonId = useId();

  const switchDriver = (id: string) => {
    const d = drivers.find((x) => x.id === id);
    if (!d) return;
    setDriverId(id);
    setValues(initialValues(d.form));
    setSecrets(initialSecrets(d.form));
    setProblems({});
    changedForm();
  };

  /** Any change of a field: the last test's result no longer says anything about the form. */
  const changedForm = () => {
    setEdits((n) => n + 1);
    tests.current.drop();
    setTesting(false);
    setTested(null);
  };

  const setValue = (key: string, value: string) => {
    setValues((v) => ({ ...v, [key]: value }));
    changedForm();
    setProblems((p) => {
      const { [key]: _gone, ...rest } = p;
      return rest;
    });
  };

  const setSecret = (key: string, state: Secrets[string]) => {
    setSecrets((s) => ({ ...s, [key]: state }));
    changedForm();
    setProblems((p) => {
      const { [key]: _gone, ...rest } = p;
      return rest;
    });
  };

  const retype = testNeedsRetype(fields, values, secrets);
  const mustRetype = secretsToRetype(fields, stored, driverId, values, secrets);
  const missing = secretsMissing(fields, stored, values);

  const test = async () => {
    if (!driver) return;
    const found = check(fields, 'x', values, secrets);
    if (Object.keys(found).length > 0) {
      setProblems(found);
      focusFirstProblem(found);
      return;
    }
    const at = edits;
    setTesting(true);
    setTested(null);
    const out = await tests.current.ask(String(at), () => client.post<{ server: Server }>('/api/v1/connections/test', buildTestBody(fields, driver.id, values, secrets)));
    if (out === null) return; // the form changed, or another test began
    setTested({ at, result: out.ok ? { ok: true, server: out.value.server } : { ok: false, error: out.error } });
    setTesting(false);
  };

  const focusFirstProblem = (found: Record<string, FieldProblem>) => {
    const order = ['name', ...fields.map((f) => f.key)];
    const first = order.find((k) => found[k]);
    if (first) formRef.current?.querySelector<HTMLElement>(`[data-field="${first}"]`)?.focus();
  };

  const save = async (event: FormEvent) => {
    event.preventDefault();
    if (!driver || saving) return;
    const found = check(fields, name, values, secrets, mustRetype);
    setProblems(found);
    setLimits({});
    if (Object.keys(found).length > 0) {
      focusFirstProblem(found);
      return;
    }
    setSaving(true);
    setSaveError(null);
    setSaveRefused(null);
    try {
      const body = buildBody(fields, driver.id, name, values, secrets, mustRetype);
      const saved = stored
        ? await client.put<Connection>(connectionPath(stored.id), buildUpdateBody(body, stored))
        : await client.post<Connection>('/api/v1/connections', body);
      onDone(saved);
    } catch (err) {
      if (err instanceof ApiError && err.code === 'record_damaged') {
        // The stored record no longer opens: its password is asked for
        // again, at its own field, with the reason.
        const d = damagedSecrets(fields, secrets);
        setNoKeep(Object.keys(d.problems));
        setSecrets(d.secrets);
        setProblems(d.problems);
        setSaveError(null);
        focusFirstProblem(d.problems);
        return;
      }
      // A value too long to be stored is said at its field, as the form's
      // own checks are; a full store, or values too long together, beside
      // Save. What was typed stays in the form (lib/form.ts, saveProblem).
      const refused = saveProblem(err, fields.map((f) => f.key), keptSecrets(fields, secrets));
      if (refused?.kind === 'field' || refused?.kind === 'stored_secret') {
        // A stored secret too long for this version is typed again: its
        // field asks for it, with the bound.
        if (refused.kind === 'stored_secret') {
          setSecrets((s) => retypeStored(s, refused.field));
          setNoKeep((k) => [...k, refused.field]);
        }
        const problem: FieldProblem = refused.kind === 'stored_secret' ? 'form.problem.stored_too_long' : refused.field === 'name' ? 'form.problem.name_long' : 'form.problem.too_long_at_most';
        const found: Record<string, FieldProblem> = { [refused.field]: problem };
        setProblems(found);
        setLimits({ [refused.field]: refused.limit });
        focusFirstProblem(found);
        return;
      }
      if (refused?.kind === 'record') {
        setSaveRefused(refused);
        return;
      }
      if (refused?.kind === 'store_full') {
        setSaveRefused({ kind: 'store_full', ...storeFull(refused, !stored) });
        return;
      }
      // The program names the field it refused, when it is about one: a
      // stored secret it will not keep is said at that secret, like the
      // page's own checks; any other refusal is explained below the form and
      // the field it names gets the focus.
      const field = err instanceof ApiError && fields.some((f) => f.key === err.field) ? err.field : '';
      if (field && err instanceof ApiError && err.code === 'secret_required') {
        const found: Record<string, FieldProblem> = { [field]: 'form.problem.retype' };
        setProblems(found);
        focusFirstProblem(found);
      } else {
        setSaveError(err);
        if (field) formRef.current?.querySelector<HTMLElement>(`[data-field="${field}"]`)?.focus();
      }
    } finally {
      setSaving(false);
    }
  };

  const cancel = () => {
    if (changed(start, { name, values, secrets })) setAskDiscard(true);
    else onDone(null);
  };

  return (
    <dialog
      ref={dialogRef}
      className="dialog dialog-form"
      aria-labelledby="conn-form-title"
      data-testid="conn-form"
      onKeyDown={keepTabInside}
      onCancel={(e) => {
        e.preventDefault();
        if (!saving) cancel();
      }}
    >
      <form ref={formRef} className="form" onSubmit={(e) => void save(e)} noValidate>
        <div className="dh">
          <Icon name="plug" />
          <h2 id="conn-form-title">{stored ? <Say k="form.edit_title" data={{ name: stored.name }} /> : t('form.new_title')}</h2>
        </div>
        <div className="db form-body">
        {!stored && drivers.length > 1 && (
          <fieldset className="field">
            <legend>{t('form.engine')}</legend>
            <div className="segs">
              {drivers.map((d) => {
                const mark = engineMark(drivers, d.id);
                return (
                  <label key={d.id} className={`seg${driverId === d.id ? ' on' : ''}`}>
                    <input type="radio" name="driver" value={d.id} checked={driverId === d.id} onChange={() => switchDriver(d.id)} data-testid={`driver-${d.id}`} />
                    <EngineTag letters={mark.letters} tone={mark.tone} />
                    <span>{d.name}</span>
                  </label>
                );
              })}
            </div>
          </fieldset>
        )}
        {stored && driver && (
          <div className="field">
            <span className="lab">{t('form.engine')}</span>
            <span className="fixed">
              <EngineTag letters={engineMark(drivers, driver.id).letters} tone={engineMark(drivers, driver.id).tone} />
              <strong>{driver.name}</strong>
            </span>
          </div>
        )}

        <div className="field">
          <label htmlFor="conn-name">{t('form.name')}</label>
          <p className="help" id="conn-name-help">
            {t('form.name_help')}
          </p>
          <input
            id="conn-name"
            data-field="name"
            type="text"
            value={name}
            maxLength={NAME_LENGTH * 2}
            autoComplete="off"
            aria-invalid={problems.name ? true : undefined}
            aria-describedby={`conn-name-help${problems.name ? ' conn-name-problem' : ''}${fieldNotes(name).marked || fieldNotes(name).edgeSpace ? ' conn-name-note' : ''}`}
            onChange={(e) => {
              setName(e.target.value);
              changedForm();
              setProblems((p) => {
                const { name: _gone, ...rest } = p;
                return rest;
              });
            }}
          />
          <FieldNote id="conn-name-note" value={name} />
          {problems.name && (
            <p id="conn-name-problem" className="field-problem">
              {t(problems.name, { max: limits.name ?? NAME_LENGTH, limit: numberText(limits.name ?? 0, lang) })}
            </p>
          )}
        </div>

        {pairUp(fields.filter((f) => isShown(f, values, fields))).map((group) => {
          const inputs = group.map((f) => (
            <FieldInput
              key={`${driverId}.${f.key}`}
              field={f}
              value={values[f.key] ?? ''}
              secret={secrets[f.key]}
              problem={problems[f.key]}
              limit={limits[f.key] ?? null}
              onValue={(v) => setValue(f.key, v)}
              onSecret={(s) => setSecret(f.key, s)}
              retypeNotice={mustRetype.includes(f.key)}
              canKeep={!noKeep.includes(f.key)}
              missingNotice={missing.includes(f.key)}
              label={dt(f.label)}
              help={f.help ? dt(f.help) : ''}
              choiceLabel={dt}
            />
          ));
          return group.length > 1 ? (
            <div key={group.map((f) => f.key).join('+')} className="pair">
              {inputs}
            </div>
          ) : (
            inputs[0]
          );
        })}

        <div className="test-row">
        <div className="actions">
          <button
            type="button"
            className="btn btn-line"
            onClick={() => void test()}
            disabled={testing || retype.length > 0}
            aria-describedby={retype.length > 0 ? testReasonId : undefined}
            data-testid="conn-test"
          >
            <Icon name="plug" />
            {t('form.test')}
          </button>
          {retype.length > 0 && (
            <span id={testReasonId} className="reason">
              {t('form.test_retype')}
            </span>
          )}
        </div>
        {testing && <Busy testId="conn-testing">{t('form.testing')}</Busy>}
        {tested?.ok === true && (
          <Guidance
            tone="success"
            testId="conn-test-ok"
            title={<Say k="form.test_ok" data={{ product: tested.server.product, version: tested.server.version, user: tested.server.user }} />}
            next={t('form.test_ok_next')}
          />
        )}
        {tested?.ok === false && <ErrorGuide error={tested.error} testId="conn-test-failed" passwordGiven={anySecretGiven(secrets)} />}
        </div>

        {saveError !== null && (
          <ErrorGuide
            error={saveError}
            testId="conn-save-failed"
            action={
              // Edited in another window since this form was opened: the
              // fix is offered with the problem, and nothing is written over.
              saveError instanceof ApiError && saveError.code === 'edited_elsewhere' && onReload ? (
                <button
                  type="button"
                  className="btn"
                  disabled={reloading}
                  onClick={() => {
                    setReloading(true);
                    onReload()
                      .catch((err: unknown) => setSaveError(err))
                      .finally(() => setReloading(false));
                  }}
                  data-testid="conn-reload"
                >
                  {t('form.reload')}
                </button>
              ) : undefined
            }
          />
        )}
        {saveRefused?.kind === 'store_full' && (
          <Guidance
            tone="failed"
            testId="conn-store-full"
            title={
              saveRefused.which === 'count'
                ? t('form.store_full.count', { max: numberText(saveRefused.count, lang) })
                : saveRefused.which === 'size'
                  ? t('form.store_full.size', { max: numberText(saveRefused.mib, lang) })
                  : t('form.store_full.either', { count: numberText(saveRefused.count, lang), size: numberText(saveRefused.mib, lang) })
            }
            next={t('form.store_full.next')}
          />
        )}
        {saveRefused?.kind === 'record' && (
          <Guidance
            tone="failed"
            testId="conn-record-too-long"
            title={t('form.record_too_long.title_at_most', { limit: numberText(saveRefused.limit, lang) })}
            next={t('form.record_too_long.next')}
          />
        )}
        </div>
        <div className="df">
          <span className="left">{t('form.foot')}</span>
          <button type="button" className="btn btn-line" onClick={cancel} disabled={saving} data-testid="conn-cancel">
            {t('action.cancel')}
          </button>
          <button type="submit" className="btn btn-primary" disabled={saving} data-testid="conn-save">
            <Icon name="save" />
            {saving ? t('form.saving') : t('action.save')}
          </button>
        </div>
      </form>
      {askDiscard && (
        <ConfirmDialog
          title={t('form.discard.title')}
          confirmLabel={t('form.discard.yes')}
          danger
          onConfirm={() => onDone(null)}
          onCancel={() => setAskDiscard(false)}
        >
          <p>{t('form.discard.body')}</p>
        </ConfirmDialog>
      )}
    </dialog>
  );
}

/** A number field right after a text field shares its row (a server and its port), when neither has help. */
export function pairUp(fields: Field[]): Field[][] {
  const out: Field[][] = [];
  for (let i = 0; i < fields.length; i++) {
    const f = fields[i]!;
    const next = fields[i + 1];
    if (next && f.kind === 'text' && next.kind === 'number' && !f.help && !next.help) {
      out.push([f, next]);
      i++;
    } else out.push([f]);
  }
  return out;
}

/** The form in the tool's own window: opened modal, Escape asks before it drops what was typed. */
export function ConnectionDialog({ client, drivers, stored, onDone, onReloaded }: {
  client: Client;
  drivers: Driver[];
  stored?: Connection;
  onDone: (saved: Connection | null) => void;
  /** The stored connection read again (null: it was deleted meanwhile). */
  onReloaded: (fresh: Connection | null) => void;
}) {
  return (
    <ConnectionForm
      client={client}
      drivers={drivers}
      stored={stored}
      onDone={onDone}
      onReload={
        stored
          ? async () => {
              // The one connection is read (not the list): that read is not
              // among the large answers the program may be busy with (lib/guard.ts).
              onReloaded(await readConnection(client, stored.id));
            }
          : undefined
      }
    />
  );
}

function FieldInput({ field, value, secret, problem, limit, retypeNotice, missingNotice, canKeep, onValue, onSecret, label, help, choiceLabel }: {
  field: Field;
  /** The bound in bytes the value passed, when the program said it. */
  limit: number | null;
  /** The stored secret will not be kept because another field changed. */
  retypeNotice: boolean;
  /** A required secret the edited connection does not hold (lib/form.ts, secretsMissing). */
  missingNotice: boolean;
  /** Whether the stored secret may still be kept (not after the program refused it). */
  canKeep: boolean;
  value: string;
  secret: Secrets[string] | undefined;
  problem: FieldProblem | undefined;
  onValue: (v: string) => void;
  onSecret: (s: Secrets[string]) => void;
  label: string;
  help: string;
  choiceLabel: (key: string) => string;
}) {
  const { t, lang } = useI18n();
  const [showSecret, setShowSecret] = useState(false);
  const id = `f-${field.key}`;
  const helpId = `${id}-help`;
  const problemId = `${id}-problem`;
  const described = [help ? helpId : '', problem ? problemId : ''].filter(Boolean).join(' ') || undefined;
  const optional = !field.required && field.kind !== 'toggle' ? <span className="muted"> {t('form.optional')}</span> : null;
  const problemLine = problem ? (
    <p id={problemId} className="field-problem">
      {t(problem, { max: NAME_LENGTH, limit: numberText(limit ?? 0, lang) })}
    </p>
  ) : null;
  const helpLine = help ? (
    <p id={helpId} className="help">
      {help}
    </p>
  ) : null;

  if (field.kind === 'choice' && field.choices.length <= 2) {
    return (
      <fieldset className="field" data-testid={`field-${field.key}`}>
        <legend>
          {label}
          {optional}
        </legend>
        {helpLine}
        <div className="choices" role="radiogroup" aria-describedby={described}>
          {field.choices.map((c, i) => (
            <label key={c.value} className="choice">
              <input
                type="radio"
                name={field.key}
                value={c.value}
                checked={value === c.value}
                onChange={() => onValue(c.value)}
                data-field={i === 0 ? field.key : undefined}
                data-choice={`${field.key}=${c.value}`}
              />
              <span>{choiceLabel(c.label)}</span>
            </label>
          ))}
        </div>
        {problemLine}
      </fieldset>
    );
  }

  if (field.kind === 'toggle') {
    return (
      <div className="field field-check" data-testid={`field-${field.key}`}>
        <input id={id} data-field={field.key} type="checkbox" checked={value === 'true'} aria-describedby={described} onChange={(e) => onValue(e.target.checked ? 'true' : 'false')} />
        <label htmlFor={id}>{label}</label>
        {helpLine}
        {problemLine}
      </div>
    );
  }

  if (field.kind === 'secret') {
    const s = secret ?? { mode: 'new', value: '' };
    return (
      <div className="field" data-testid={`field-${field.key}`}>
        <label htmlFor={id}>
          {label}
          {optional}
        </label>
        {helpLine}
        {s.mode === 'keep' && retypeNotice && !problem && (
          <p className="field-warning" data-testid={`secret-${field.key}-retype`}>
            {t('form.secret_not_kept')}
          </p>
        )}
        {s.mode === 'new' && missingNotice && (
          <p className="field-warning" data-testid={`secret-${field.key}-missing`}>
            {t('form.secret_missing')}
          </p>
        )}
        {s.mode === 'keep' && (
          <div className="secret-state" data-testid={`secret-${field.key}-set`}>
            <span>{t('form.secret_set')}</span>
            <button type="button" className="btn btn-small" id={id} data-field={field.key} onClick={() => onSecret({ mode: 'replace', value: '' })}>
              {t('form.secret_replace')}
            </button>
            {canClear(field) && (
              <button type="button" className="btn btn-small" onClick={() => onSecret({ mode: 'clear', value: '' })}>
                {t('form.secret_clear')}
              </button>
            )}
          </div>
        )}
        {s.mode === 'clear' && (
          <div className="secret-state" data-testid={`secret-${field.key}-clear`}>
            <span>{t('form.secret_cleared')}</span>
            <button type="button" className="btn btn-small" id={id} data-field={field.key} onClick={() => onSecret({ mode: 'keep', value: '' })}>
              {t('form.secret_undo')}
            </button>
          </div>
        )}
        {(s.mode === 'new' || s.mode === 'replace') && (
          <div className="secret-input">
            <input
              id={id}
              data-field={field.key}
              type={showSecret ? 'text' : 'password'}
              autoComplete="new-password"
              spellCheck={false}
              value={s.value}
              aria-invalid={problem ? true : undefined}
              aria-describedby={described}
              onChange={(e) => onSecret({ mode: s.mode, value: e.target.value })}
            />
            <button type="button" className="btn btn-icon btn-line" aria-pressed={showSecret} onClick={() => setShowSecret((v) => !v)} title={t('signin.show')} aria-label={t('signin.show')} data-testid="secret-show">
              <Icon name="eye" />
            </button>
            {s.mode === 'replace' && canKeep && (
              <button type="button" className="btn btn-small" onClick={() => onSecret({ mode: 'keep', value: '' })}>
                {t('form.secret_keep')}
              </button>
            )}
          </div>
        )}
        {problemLine}
      </div>
    );
  }

  if (field.kind === 'choice') {
    return (
      <div className="field" data-testid={`field-${field.key}`}>
        <label htmlFor={id}>
          {label}
          {optional}
        </label>
        {helpLine}
        <select id={id} data-field={field.key} value={value} aria-invalid={problem ? true : undefined} aria-describedby={described} onChange={(e) => onValue(e.target.value)}>
          {!field.choices.some((c) => c.value === value) && <option value={value}>{value === '' ? '—' : plainMarked(value)}</option>}
          {field.choices.map((c) => (
            <option key={c.value} value={c.value}>
              {choiceLabel(c.label)}
            </option>
          ))}
        </select>
        {problemLine}
      </div>
    );
  }

  return (
    <div className="field" data-testid={`field-${field.key}`}>
      <label htmlFor={id}>
        {label}
        {optional}
      </label>
      {helpLine}
      <input
        id={id}
        data-field={field.key}
        type="text"
        inputMode={field.kind === 'number' ? 'numeric' : undefined}
        className={field.kind === 'path' ? 'mono' : field.kind === 'number' ? 'short' : undefined}
        autoComplete="off"
        spellCheck={false}
        value={value}
        aria-invalid={problem ? true : undefined}
        aria-describedby={[described, fieldNotes(value).marked || fieldNotes(value).edgeSpace ? `${id}-note` : ''].filter(Boolean).join(' ') || undefined}
        onChange={(e) => onValue(e.target.value)}
      />
      <FieldNote id={`${id}-note`} value={value} />
      {problemLine}
    </div>
  );
}

/**
 * Under a text field: says when its value starts or ends with a space (which
 * is not saved) or holds characters that draw nothing or look like others,
 * and then shows the value as it will be saved, with those as marks.
 */
export function FieldNote({ id, value }: { id: string; value: string }) {
  const { t } = useI18n();
  const n = fieldNotes(value);
  if (!n.marked && !n.edgeSpace) return null;
  return (
    <div id={id} className="field-warning" data-testid="field-note">
      {n.edgeSpace && <p data-testid="field-note-space">{t('form.note.edge_space')}</p>}
      {n.marked && (
        <p data-testid="field-note-marked">
          {t('form.note.marked')} <Shown text={value.trim()} oneLine className="mono" />
        </p>
      )}
    </div>
  );
}
