import { createContext } from "react";

/** The place in the top bar where a page puts its back link (see PageBackLink).
 * Null until the bar is mounted, and on pages without one. */
export const TopbarSlotContext = createContext<HTMLElement | null>(null);
