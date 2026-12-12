import { useI18n } from '../i18n/context.tsx';
import type { PanelEndReason } from '../lib/doorClock.ts';
import { Guidance } from '../ui/Guidance.tsx';
import { PanelBack } from '../ui/PanelBack.tsx';

// The panel way's two pages without the workspace.
//
// PanelEnd, the screens' own end page: the page's count of the door's clock
// reached zero and the door did not send the page to its own page. Only a
// marked answer decides that a window is over, so no answer of the program
// leads here. A window the door says is over is the door's page, never this
// one (lib/door.ts). It says why only when the door's state said so
// (lib/doorClock.ts, endCause): for want of use, with the door's idle
// minutes, or at the window's time limit; otherwise only that the window's
// sign-in is over. It offers the way back. No form, nothing of the sign-in:
// everything the page held of it was dropped.
//
// PanelProblem: the program's own answer (unmarked) says it no longer holds
// this window's sign-in, or its connection (deleted or changed elsewhere, or
// not listed), and the door's state did not say the window is over. The
// workspace and its data are off the screen; the window still lives at the
// door. It says the program's problem with its fix (open the database again
// from the panel) and offers the way back, which ends the window first
// (app/App.tsx).

export type { PanelEndReason };

export function PanelEnd({ reason, minutes }: { reason: PanelEndReason; minutes: number | null }) {
  const { t } = useI18n();
  const title = reason === 'idle' && minutes !== null ? t('panel.end.idle', { minutes }) : reason === 'life' ? t('panel.end.life') : t('panel.end.ended');
  return (
    <div className="narrow panel-out" data-testid="panel-end" data-reason={reason}>
      <Guidance tone="neutral" title={title} live="alert" action={<PanelBack />} />
    </div>
  );
}

/** What the program said it no longer holds: the window's sign-in, or its connection. */
export type PanelProblemKind = 'signin' | 'connection';

export function PanelProblem({ kind }: { kind: PanelProblemKind }) {
  const { t } = useI18n();
  return (
    <div className="narrow panel-out" data-testid="panel-problem" data-kind={kind}>
      <Guidance
        tone="failed"
        title={kind === 'signin' ? t('panel.problem.signin') : t('panel.problem.connection')}
        why={t('panel.problem.why')}
        next={t('panel.sign_in_again')}
        live="alert"
        action={<PanelBack />}
      />
    </div>
  );
}
