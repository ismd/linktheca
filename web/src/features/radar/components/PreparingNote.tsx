import { useRadarStatusQuery } from "../use-radar";

/** Every crawl leaves a few articles to prepare; fewer than this are not worth
 * a word. */
const WORTH_A_NOTE = 100;

/** Says that many articles cannot be found yet: Radar has just been set up, or
 * upgraded to another search model. */
export function PreparingNote() {
  const preparing = useRadarStatusQuery().data?.preparing ?? 0;
  if (preparing < WORTH_A_NOTE) return null;

  return (
    <p className="py-2 font-body text-sm italic text-muted-foreground">
      Radar is still preparing {preparing.toLocaleString("en-US")} articles. Topics can&rsquo;t
      find those yet.
    </p>
  );
}
