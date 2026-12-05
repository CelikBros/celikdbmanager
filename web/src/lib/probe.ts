// Whether a refresh the page makes on its own may be sent. A listing or a
// structure read signs in on first use (the program's work.Call), so after a
// close from another window it would open the connection again by itself.
// Where the driver has the activity list, which the program answers only for
// a connection that is open (work.CallOpen), the page asks it first: not open,
// the connection says it was closed (lib/guard.ts) and nothing is read. A
// driver without it is read as before.

import { connectionPath, type Client } from './api.ts';
import { tooManyAnswers } from './busy.ts';
import { FEATURE, has } from './features.ts';
import type { Feature } from './wire.ts';

export async function mayRefresh(work: Client, connId: string, features: Feature[]): Promise<boolean> {
  if (!has(features, FEATURE.activityList)) return true;
  try {
    await work.get(connectionPath(connId, '/activity'));
    return true;
  } catch (err) {
    // Refused because the program makes as many large answers as it makes
    // at once: the reads are asked as before, so that they are refused at
    // their own place and counted there (lib/busy.ts); a busy program
    // refuses a read before it does anything. Not open (the connection says
    // so itself) or failed: nothing is read.
    return tooManyAnswers(err);
  }
}
