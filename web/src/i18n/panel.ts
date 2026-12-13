// The texts said otherwise in the panel way. A text whose fix leads to a
// route the panel way lacks (sign in again, edit, save or test a connection,
// restart the program, the list of connections) is said there with the panel
// way's fix: open the database again from the panel, or set the user's
// password in the panel. The provider (context.tsx) applies this map to every text of the
// screens in the panel way, so that no screen can show the stand-alone fix
// there; src/i18n/panel.test.ts checks that every such text is in it, or is a
// text only the stand-alone way's screens show.

import type { TextKey } from './i18n.ts';

/** Codes whose answers come only from routes the panel way does not have. */
const STANDALONE_ONLY_CODES = [
  'setup_required',
  'already_set_up',
  'wrong_setup_code',
  'wrong_password',
  'too_many_attempts',
  'password_too_short',
  'password_too_long',
  'password_one_character',
  'password_few_characters',
  'store_changed',
  'store_full',
  'edited_elsewhere',
  'secret_required',
  'too_many_tests',
] as const;

const onlyStandalone = Object.fromEntries(
  STANDALONE_ONLY_CODES.flatMap((c) => [
    [`err.tool.${c}.title`, 'panel.only_standalone.title'],
    [`err.tool.${c}.next`, 'panel.reload.next'],
  ]),
) as Partial<Record<TextKey, TextKey>>;

export const PANEL_TEXTS: Partial<Record<TextKey, TextKey>> = {
  ...onlyStandalone,
  'err.tool.sign_in_required.next': 'panel.sign_in_again',
  'err.tool.record_damaged.title': 'panel.only_standalone.title',
  'err.tool.record_damaged.next': 'panel.sign_in_again',
  'err.tool.not_found.next': 'panel.not_found.next',
  'err.tool.not_open.next': 'panel.not_open.next',
  'err.tool.too_many_consoles.next': 'panel.consoles.next',
  'err.tool.too_many_connections.next': 'panel.unreachable.next',
  'err.tool.forbidden.next': 'panel.reload.next',
  'err.tool.wrong_host.next': 'panel.sign_in_again',
  'err.tool.internal_error.next': 'panel.retry.next',
  'err.tool.no_answer.title': 'panel.unreachable.title',
  'err.tool.no_answer.next': 'panel.unreachable.next',
  'gone.title': 'panel.unreachable.title',
  'gone.why': 'panel.unreachable.why',
  'gone.next': 'panel.unreachable.next',
  // The page's notice while its requests get no answer (lib/reach.ts).
  'reach.why': 'panel.reach.why',
  'reach.next': 'panel.reach.next',
  // The database refused a new connection inside an open window.
  'err.engine.sign_in_refused.title': 'panel.db_refused.title',
  'err.engine.sign_in_refused.next': 'panel.db_refused.next',
  'err.engine.no_password_check.none.next': 'panel.password.next',
  'err.engine.unreachable.next': 'panel.unreachable_db.next',
  'err.engine.tls_failed.next': 'panel.tls.next',
  'err.engine.permission_denied.next': 'panel.permission.next',
  'ws.closed.why': 'panel.closed.why',
  'ws.closed.next': 'panel.closed.next',
  'ws.changed.next': 'panel.changed.next',
  'ws.gone.next': 'panel.sign_in_again',
  'tree.no_connections': 'panel.no_connection',
  'sql.tx.body': 'panel.tx.body',
  // The door's idle clock (lib/doorClock.ts).
  'idle.warning': 'panel.idle.warning',
};

/** The key said in the panel way in place of key. */
export function panelKey(key: TextKey): TextKey {
  return PANEL_TEXTS[key] ?? key;
}
