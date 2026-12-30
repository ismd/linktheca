import { useEffect, useState, type ReactNode } from "react";
import { useDebouncedValue } from "@/shared/lib/use-debounced-value";
import { findingSource, findingTitle, percent } from "../finding";
import { MIN_TOPIC_TEXT, useTopicPreviewQuery } from "../use-radar";
import type {
  MatchFinding,
  PreviewRow as Row,
  PreviewStanding,
  TopicMark,
  TopicPreview,
  Verdict,
} from "../types";
import { MarkButtons } from "./MarkButtons";
import { PreparingNote } from "./PreparingNote";

const DEBOUNCE_MS = 500;

/** Without an answer for this long, the user is told what they are waiting for. */
const STALLED_MS = 30_000;

/** marks with the verdict on finding set, or taken back when verdict is null. */
function withMark(marks: TopicMark[], finding: MatchFinding, verdict: Verdict | null): TopicMark[] {
  const rest = marks.filter((m) => m.finding.id !== finding.id);
  return verdict === null ? rest : [...rest, { verdict, finding }];
}

function FindingLink({
  finding: f,
  muted,
  note,
}: {
  finding: MatchFinding;
  muted: boolean;
  /** Shown next to the source. */
  note?: string;
}) {
  return (
    <div className="min-w-0 flex-1">
      {/* A new tab keeps the half-written topic in this dialog intact. The link
          is relative so that it clips the sr-only text too, which would
          otherwise make the dialog scroll sideways. */}
      <a
        href={`/radar/findings/${f.id}`}
        target="_blank"
        rel="noopener noreferrer"
        className={`relative block font-body text-sm leading-snug truncate underline-offset-2 hover:text-vermillion hover:underline ${
          muted ? "text-muted-foreground" : "text-ink"
        }`}
      >
        {findingTitle(f)}
        <span className="sr-only"> (opens in a new tab)</span>
      </a>
      <p className="label-sc text-muted-foreground">
        {findingSource(f)}
        {note && <span className="text-ink-3"> · {note}</span>}
      </p>
    </div>
  );
}

const NOTES: Partial<Record<PreviewStanding, string>> = {
  maybe: "maybe",
  excepted: "left out",
};

function Confidence({ row }: { row: Row }) {
  if (row.standing === "pending") {
    return (
      <span className="skeleton h-3 w-8 shrink-0 self-center">
        <span className="sr-only">Not read yet</span>
      </span>
    );
  }
  return (
    <span
      className={`w-8 shrink-0 font-mono text-xs tabular-nums ${
        row.standing === "match" ? "text-vermillion" : "text-muted-foreground"
      }`}
    >
      {row.confidence === null ? "—" : percent(row.confidence)}
    </span>
  );
}

function PreviewRow({
  row,
  verdict,
  onMark,
}: {
  row: Row;
  verdict: Verdict | null;
  onMark?: (verdict: Verdict | null) => void;
}) {
  return (
    <li className="flex items-baseline gap-3 py-2">
      <Confidence row={row} />
      <FindingLink
        finding={row.finding}
        muted={row.standing === "no" || row.standing === "excepted"}
        note={NOTES[row.standing]}
      />
      {onMark && <MarkButtons verdict={verdict} onMark={onMark} />}
    </li>
  );
}

function PreviewSkeleton() {
  return (
    <ul className="flex flex-col">
      {[0, 1, 2].map((i) => (
        <li key={i} className="flex items-center gap-3 py-2">
          <span className="skeleton h-3 w-8 shrink-0" />
          <span className="skeleton h-3 flex-1" />
        </li>
      ))}
    </ul>
  );
}

/** The marks given so far, each of which can be taken back. */
function MarksSummary({
  marks,
  onChange,
}: {
  marks: TopicMark[];
  onChange: (marks: TopicMark[]) => void;
}) {
  const [open, setOpen] = useState(false);
  const relevant = marks.filter((m) => m.verdict === "relevant").length;
  const irrelevant = marks.length - relevant;

  return (
    <div className="mt-1 border-t border-rule pt-2">
      <div className="flex flex-wrap items-baseline gap-x-3 gap-y-1">
        <span className="label-sc text-ink-3">
          Marked {relevant} ✓ · {irrelevant} ✗
        </span>
        <button
          type="button"
          className="label-sc text-muted-foreground underline-offset-2 hover:text-ink hover:underline"
          aria-expanded={open}
          onClick={() => setOpen((o) => !o)}
        >
          {open ? "Hide" : "Show"}
        </button>
        <button
          type="button"
          className="label-sc text-muted-foreground underline-offset-2 hover:text-vermillion hover:underline"
          onClick={() => onChange([])}
        >
          Forget all
        </button>
      </div>
      {open && (
        <ul className="flex flex-col">
          {marks.map((m) => (
            <li key={m.finding.id} className="flex items-baseline gap-3 py-1.5">
              <span
                className={`font-mono text-xs shrink-0 ${
                  m.verdict === "relevant" ? "text-ink" : "text-vermillion"
                }`}
                aria-label={m.verdict === "relevant" ? "About this topic" : "Not about this topic"}
              >
                {m.verdict === "relevant" ? "✓" : "✗"}
              </span>
              <FindingLink finding={m.finding} muted={m.verdict === "irrelevant"} />
              <button
                type="button"
                className="label-sc shrink-0 text-muted-foreground underline-offset-2 hover:text-ink hover:underline"
                onClick={() => onChange(withMark(marks, m.finding, null))}
              >
                Undo
              </button>
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}

/** The articles that would not match, folded away. They can still be marked, in
 * case Radar is wrong about one. */
function FoldedRows({ label, children }: { label: string; children: ReactNode }) {
  const [open, setOpen] = useState(false);

  return (
    <div className="mt-1 border-t border-rule pt-2">
      <div className="flex flex-wrap items-baseline gap-x-3 gap-y-1">
        <span className="font-body text-sm text-muted-foreground">{label}</span>
        <button
          type="button"
          className="label-sc text-muted-foreground underline-offset-2 hover:text-ink hover:underline"
          aria-expanded={open}
          aria-label={open ? "Hide what would not match" : "Show what would not match"}
          onClick={() => setOpen((o) => !o)}
        >
          {open ? "Hide" : "Show"}
        </button>
      </div>
      {open && <ul className="flex flex-col">{children}</ul>}
    </div>
  );
}

/** Whether value has stayed the same for ms. */
function useUnchangedFor(value: string, ms: number): boolean {
  const [old, setOld] = useState<string | null>(null);

  useEffect(() => {
    const id = setTimeout(() => setOld(value), ms);
    return () => clearTimeout(id);
  }, [value, ms]);

  return old === value;
}

/** How far Radar has got with the rows it reads, or what came out. */
function summary({ status, items }: TopicPreview): string {
  const count = (s: PreviewStanding) => items.filter((i) => i.standing === s).length;
  if (status === "reading") return "reading the topic…";
  if (status === "checking") {
    const near = items.filter((i) => !i.far).length;
    return `read ${near - count("pending")} of ${near}…`;
  }
  const found = `${count("match") || "no"} ${count("match") === 1 ? "match" : "matches"}`;
  return count("maybe") > 0 ? `${found} · ${count("maybe")} maybe` : found;
}

/** The user asked for more to be read for a text. */
type More = {
  text: string;
  /** The rows that were folded away by then. They stay so. */
  folded: Set<number>;
};

/** Whether a row is folded away: what is too far at once, what Radar has read
 * and rejected when it is done, so that rows stay put while it reads. */
function isFolded(row: Row, done: boolean, before?: Set<number>): boolean {
  return (
    row.standing === "no" && row.rejected && (row.far || done || !!before?.has(row.finding.id))
  );
}

function foldedLabel(rows: Row[], alone: boolean): string {
  const count = rows.length;
  if (!alone && rows.every((r) => r.far))
    return `${count} more ${count === 1 ? "is" : "are"} too far from the topic to be read.`;
  if (alone) return `${count} ${count === 1 ? "article" : "articles"} would not match.`;
  return `${count} ${count === 1 ? "other" : "others"} would not match.`;
}

function Note({ children }: { children: ReactNode }) {
  return <p className="font-body text-sm text-muted-foreground py-2">{children}</p>;
}

type Props = {
  description: string;
  /** What the topic leaves out. */
  except?: string;
  /** Marks given so far. With onMarksChange the rows can be marked ✓ / ✗. */
  marks?: TopicMark[];
  onMarksChange?: (marks: TopicMark[]) => void;
};

/** The stored articles closest to a topic that is being written, and Radar's
 * answer to each as it reads them. */
export function TopicPreviewPanel({ description, except = "", marks = [], onMarksChange }: Props) {
  const about = useDebouncedValue(description, DEBOUNCE_MS);
  const leftOut = useDebouncedValue(except, DEBOUNCE_MS);
  const text = JSON.stringify([about.trim(), leftOut.trim()]);
  const [asked, setAsked] = useState<More | null>(null);
  const extra = asked?.text === text ? asked : null; // another text starts anew
  const query = useTopicPreviewQuery(about, leftOut, marks, extra !== null);

  const tooShort = about.trim().length < MIN_TOPIC_TEXT;
  const preview = query.data;
  const items = preview?.items ?? [];
  const done = preview?.status === "done";
  const folded = items.filter((i) => isFolded(i, done, extra?.folded));
  const shown = items.filter((i) => !folded.includes(i));
  const reading = !preview || preview.status === "reading";
  // Rows of the text before the last change are not about this one.
  const progress = !preview || query.isPlaceholderData ? "reading the topic…" : summary(preview);
  const waiting = !tooShort && !query.isError && preview?.status !== "done";
  const stalled = useUnchangedFor(`${waiting} ${about} ${leftOut} ${progress}`, STALLED_MS);
  const more = done ? preview.close - items.filter((i) => !i.far).length : 0;
  const verdicts = new Map(marks.map((m) => [m.finding.id, m.verdict]));

  const previewRow = (row: Row) => (
    <PreviewRow
      key={row.finding.id}
      row={row}
      verdict={verdicts.get(row.finding.id) ?? null}
      onMark={onMarksChange && ((v) => onMarksChange(withMark(marks, row.finding, v)))}
    />
  );

  return (
    <section className="border border-rule bg-paper-2 px-3 py-2" aria-live="polite">
      <div className="flex items-baseline justify-between gap-3">
        <h3 className="label-sc text-ink-3">Would match</h3>
        {!tooShort && (preview ? reading || items.length > 0 : !query.isError) && (
          <span className="label-sc text-muted-foreground">{progress}</span>
        )}
      </div>
      {onMarksChange && !tooShort && preview && items.length > 0 && (
        <p className="font-body text-xs text-muted-foreground">
          {preview.line === 0.5 ? "" : "About "}
          {percent(preview.line)} and up is a match. Mark rows ✓ or ✗ and the topic learns what you
          mean.
        </p>
      )}

      {tooShort ? (
        <Note>Write a few words and Radar will show what it would catch.</Note>
      ) : !preview && query.isError ? (
        <p className="font-body text-sm text-vermillion-dark py-2">
          Could not try this out. You can still save it.
        </p>
      ) : reading ? (
        <PreviewSkeleton />
      ) : items.length === 0 ? (
        <Note>There are no articles in your feeds to try this on yet.</Note>
      ) : shown.length === 0 ? (
        <Note>
          {more > 0
            ? "None of the closest articles matches."
            : "Nothing in your feeds matches this yet. Radar will watch for it."}
        </Note>
      ) : (
        <ul className="flex flex-col">{shown.map(previewRow)}</ul>
      )}
      {!tooShort && !reading && folded.length > 0 && (
        <FoldedRows label={foldedLabel(folded, shown.length === 0)}>
          {folded.map(previewRow)}
        </FoldedRows>
      )}

      {waiting && stalled && (
        <Note>
          This takes a while: the models may still be starting, or are busy with other articles.
          You can save the topic now, Radar reads on by itself.
        </Note>
      )}
      {!tooShort && more > 0 && (
        <Note>
          {more} more stored {more === 1 ? "article comes" : "articles come"} close. Radar reads{" "}
          {more === 1 ? "it" : "them"} once you save.
          {extra === null && !query.isPlaceholderData && (
            <button
              type="button"
              className="ml-3 label-sc text-muted-foreground underline-offset-2 hover:text-ink hover:underline"
              onClick={() =>
                setAsked({ text, folded: new Set(folded.map((r) => r.finding.id)) })
              }
            >
              Read more now
            </button>
          )}
        </Note>
      )}
      {!tooShort && <PreparingNote />}

      {onMarksChange && marks.length > 0 && (
        <MarksSummary marks={marks} onChange={onMarksChange} />
      )}
    </section>
  );
}
