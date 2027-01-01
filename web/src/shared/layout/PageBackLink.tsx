import { useContext } from "react";
import { createPortal } from "react-dom";
import { Link } from "react-router";
import { TopbarSlotContext } from "@/shared/layout/topbar-slot";

type Props = {
  to: string;
  children: React.ReactNode;
};

/** Return to the parent screen. A page renders it anywhere; it shows up in the
 * top bar, which stays in view while the page scrolls. */
export function PageBackLink({ to, children }: Props) {
  const slot = useContext(TopbarSlotContext);
  if (!slot) return null;

  return createPortal(
    <Link to={to} className="back-link block truncate py-3">
      ← {children}
    </Link>,
    slot,
  );
}
