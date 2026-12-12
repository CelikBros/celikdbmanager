import { createContext, useContext } from 'react';

// What the panel way's sign-in says that a screen deep inside needs: how many
// connections to the database the window may hold (the program's state
// answer, panel.connections; lib/way.ts), and the way back to the panel,
// which ends the window first (app/App.tsx). Null in the stand-alone way and
// once the window is over.

export interface PanelInfoValue {
  connections: number | null;
  /** Ends the window at the door, then goes back to the panel's databases. */
  back: () => void;
}

export const PanelInfo = createContext<PanelInfoValue | null>(null);

export function usePanelInfo(): PanelInfoValue | null {
  return useContext(PanelInfo);
}
