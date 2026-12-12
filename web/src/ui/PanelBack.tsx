import { useI18n } from '../i18n/context.tsx';
import { DOOR_BACK } from '../lib/door.ts';
import { Icon } from './Icon.tsx';
import { usePanelInfo } from './panelInfo.ts';

// The panel way's way back: an ordinary link, in the same window, to the
// door's fixed address /.celikpanel/back, with the door's own words. No
// address is taken from a value. src/safety.test.ts allows this one place,
// and only in this form. While the window lives, a click ends it at the door
// first (POST /.celikpanel/end, app/App.tsx) and then goes to the same
// address; on the end page, where the window is over, it is the plain link.

export function PanelBack() {
  const { t } = useI18n();
  const panel = usePanelInfo();
  return (
    <a
      className="btn panel-back"
      href={DOOR_BACK}
      data-testid="panel-back"
      onClick={(event) => {
        if (!panel || event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
        event.preventDefault();
        panel.back();
      }}
    >
      <Icon name="prev" />
      {t('panel.back')}
    </a>
  );
}
