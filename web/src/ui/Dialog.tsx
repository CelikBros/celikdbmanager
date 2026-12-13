import { createContext, useContext, useEffect, useId, useRef, type ReactNode, type RefObject } from 'react';

import { useI18n } from '../i18n/context.tsx';
import { Icon } from './Icon.tsx';
import { keepTabInside } from './keepTab.ts';

// The tool's own confirmation window. Never the browser's confirm, alert or
// prompt: the element is the page's own <dialog>, opened modal so that the
// rest of the page cannot be reached while it is open, with focus starting on
// the safe choice, Cancel. Escape and the Cancel button both cancel. When it
// closes, the focus goes back where the person works (returnFocus), or to
// what had it before.
//
// The window is described (aria-describedby) by the parts the caller names:
// where it acts and its lead sentence; without them, by its whole body.
//
// While the page is covered because the program does not answer, a modal
// window would keep the person from the header (sign out, language, colours)
// while showing nothing: the window is cancelled then, or, when its work is
// already under way, put away until the cover goes and shown again after.

/** True while the page is covered because the program does not answer. */
export const CoveredContext = createContext(false);

export interface ConfirmProps {
  title: ReactNode;
  /** What will happen, in one or two plain sentences. */
  children: ReactNode;
  confirmLabel: string;
  /** The confirm button removes or ends something. */
  danger?: boolean;
  busy?: boolean;
  onConfirm: () => void;
  onCancel: () => void;
  /** Where the focus goes when the window closes. */
  returnFocus?: RefObject<HTMLElement | null>;
  /** The ids of the parts that describe the window: where it acts and its lead sentence. */
  describedBy?: string;
  testId?: string;
  /** A wider window, for statements and scripts. */
  wide?: boolean;
  /** A quiet line at the left of the buttons (the limits in force). */
  footNote?: ReactNode;
  /** The confirm button is not offered for use (what it would confirm is no longer what is shown). */
  confirmDisabled?: boolean;
}

export function ConfirmDialog({ title, children, confirmLabel, danger, busy, onConfirm, onCancel, returnFocus, describedBy, testId, wide, footNote, confirmDisabled }: ConfirmProps) {
  const { t } = useI18n();
  const covered = useContext(CoveredContext);
  const ref = useRef<HTMLDialogElement>(null);
  const cancelRef = useRef<HTMLButtonElement>(null);
  const titleId = useId();
  const bodyId = useId();
  const returnRef = useRef(returnFocus);
  returnRef.current = returnFocus;
  const cancelFn = useRef(onCancel);
  cancelFn.current = onCancel;

  useEffect(() => {
    const dialog = ref.current;
    if (!dialog) return;
    const before = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    if (!dialog.open && !covered) dialog.showModal();
    cancelRef.current?.focus();
    return () => {
      if (dialog.open) dialog.close();
      const back = returnRef.current?.current ?? before;
      // An element that went away, was hidden or was disabled meanwhile cannot take it.
      if (back && back.isConnected) back.focus();
    };
    // Opened once, when the window is made; the cover is followed below.
  }, []);

  useEffect(() => {
    const dialog = ref.current;
    if (!dialog) return;
    if (covered) {
      if (dialog.open) dialog.close();
      if (!busy) cancelFn.current();
    } else if (!dialog.open) {
      dialog.showModal();
      cancelRef.current?.focus();
    }
  }, [covered, busy]);

  return (
    <dialog
      ref={ref}
      className={`dialog dialog-confirm${wide ? ' wide' : ''}`}
      aria-labelledby={titleId}
      aria-describedby={describedBy ?? bodyId}
      data-testid={testId ?? 'confirm'}
      onKeyDown={keepTabInside}
      onCancel={(event) => {
        event.preventDefault();
        if (!busy) onCancel();
      }}
    >
      <div className={`dh${danger ? ' danger' : ''}`}>
        <Icon name={danger ? 'warn' : 'info'} />
        <h2 id={titleId} className="dialog-title">
          {title}
        </h2>
      </div>
      <div className="db dialog-body" id={bodyId}>
        {children}
      </div>
      <div className="df dialog-actions">
        <span className="left">{footNote}</span>
        <button ref={cancelRef} type="button" className="btn btn-line" onClick={onCancel} disabled={busy} data-testid="confirm-no">
          {t('action.cancel')}
        </button>
        <button type="button" className={danger ? 'btn btn-danger' : 'btn btn-primary'} onClick={onConfirm} disabled={busy || confirmDisabled} data-testid="confirm-yes">
          {busy ? t('action.working') : confirmLabel}
        </button>
      </div>
    </dialog>
  );
}
