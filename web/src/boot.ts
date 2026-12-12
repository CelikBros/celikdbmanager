// The first thing the page does, before any other module runs and before any
// wait: the window's start code leaves the address (lib/windowKey.ts).
// src/main.tsx imports this file first.
//
// Then the panel way's page events (they do nothing in the stand-alone way,
// which holds no key and decided no panel way):
//
//   - pagehide: the page goes away (the tab closed, a reload, another
//     address): the window ends at the door, by the end beacon; the key is
//     forgotten once the browser took the beacon;
//   - pageshow from the back/forward cache: the window ended when the page
//     went away, so the page does not go on as if it lived; a key still held
//     (the browser refused the beacon) ends the window first, by the end
//     route with the key in its header, sent so that it goes on as the page
//     leaves; then the page shows the door's page for a window that is over;
//   - hashchange: a start code arriving in a live page leaves the address at
//     once and is neither traded nor kept.

import { Client } from './lib/api.ts';
import { DOOR_ENDED, goToDoorPage } from './lib/door.ts';
import { END_ROUTE, endBeacon, restoredFromCache, startArrivedInBrowser, takeStartFromBrowser } from './lib/windowKey.ts';

takeStartFromBrowser();

window.addEventListener('pagehide', () => endBeacon((address, body) => navigator.sendBeacon(address, body)));
window.addEventListener('pageshow', (event) => {
  // raw() takes the window's header as it is called, before restoredFromCache drops the key.
  if (restoredFromCache(event.persisted, () => void new Client().raw('POST', END_ROUTE, { noBody: true, keepalive: true }))) goToDoorPage(DOOR_ENDED);
});
window.addEventListener('hashchange', () => startArrivedInBrowser());
