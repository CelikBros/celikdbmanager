import { useEffect, useId, useRef, type ReactNode, type RefObject } from 'react';

import { useI18n } from '../i18n/context.tsx';

// The tool's own confirmation window. Never the browser's confirm, alert or
// prompt: the element is the page's own <dialog>, opened modal so that the
// rest of the page cannot be reached while it is open, with focus starting on
// the safe choice, Cancel. Escape and the Cancel button both cancel. When it
// closes, the focus goes back where the person works (returnFocus), or to
// what had it before.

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
  testId?: string;
}

export function ConfirmDialog({ title, children, confirmLabel, danger, busy, onConfirm, onCancel, returnFocus, testId }: ConfirmProps) {
  const { t } = useI18n();
  const ref = useRef<HTMLDialogElement>(null);
  const cancelRef = useRef<HTMLButtonElement>(null);
  const titleId = useId();
  const returnRef = useRef(returnFocus);
  returnRef.current = returnFocus;

  useEffect(() => {
    const dialog = ref.current;
    if (!dialog) return;
    const before = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    if (!dialog.open) dialog.showModal();
    cancelRef.current?.focus();
    return () => {
      if (dialog.open) dialog.close();
      const back = returnRef.current?.current ?? before;
      // An element that went away or was disabled meanwhile cannot take it.
      if (back && back.isConnected) back.focus();
    };
  }, []);

  return (
    <dialog
      ref={ref}
      className="dialog"
      aria-labelledby={titleId}
      data-testid={testId ?? 'confirm'}
      onCancel={(event) => {
        event.preventDefault();
        if (!busy) onCancel();
      }}
    >
      <h2 id={titleId} className="dialog-title">
        {title}
      </h2>
      <div className="dialog-body">{children}</div>
      <div className="dialog-actions">
        <button ref={cancelRef} type="button" className="btn" onClick={onCancel} disabled={busy} data-testid="confirm-no">
          {t('action.cancel')}
        </button>
        <button type="button" className={danger ? 'btn btn-danger' : 'btn btn-primary'} onClick={onConfirm} disabled={busy} data-testid="confirm-yes">
          {busy ? t('action.working') : confirmLabel}
        </button>
      </div>
    </dialog>
  );
}
