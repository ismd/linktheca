export type MatchState = "new" | "seen";

/** The user's mark on a finding for one topic. */
export type Verdict = "relevant" | "irrelevant";

/** Where an article stands with a topic: in it, just below its line, or out of
 * it again. */
export type Standing = "match" | "maybe" | "hidden";

export type TopicStats = {
  newCount: number;
  totalCount: number;
  sourceCount: number;
  lastMatchAt: Date | null;
  /** Articles that may be about the topic: just below its line. */
  maybeCount: number;
  /** How many findings the user marked as about the topic, and as not. */
  markedRelevant: number;
  markedIrrelevant: number;
};

export type Topic = {
  id: number;
  userId: number;
  name: string;
  description: string;
  /** What the topic leaves out, null when nothing. */
  except: string | null;
  isActive: boolean;
  /** Radar is still reading the stored articles for this topic. */
  checking: boolean;
  createdAt: Date;
  updatedAt: Date;
};

export type TopicWithStats = Topic & {
  stats: TopicStats;
  /** How many stored articles are still to be read. Only a single topic
   * carries it, and only while it is being checked. */
  leftToCheck: number | null;
};

export type MatchFinding = {
  id: number;
  feedId: number;
  feedTitle: string | null;
  url: string;
  title: string | null;
  /** The feed's description, or the page excerpt when the feed has none. */
  summary: string | null;
  publishedAt: Date | null;
  discoveredAt: Date;
  /** The downloaded article. Only a single match carries it, and only while
   * the page is stored. */
  content: FindingContent | null;
};

export type FindingContent = {
  /** Sanitized by the backend; safe to render as HTML. */
  html: string | null;
  text: string | null;
  byline: string | null;
  siteName: string | null;
  readingTimeSeconds: number | null;
};

export type MatchView = {
  id: number;
  topicId: number;
  topicName: string;
  standing: Standing;
  /** How sure Radar is that the article is about the topic, from 0 to 1; null
   * when it has not read the article. */
  confidence: number | null;
  state: MatchState;
  matchedAt: Date;
  verdict: Verdict | null;
  finding: MatchFinding;
};

/** A mark together with the finding it is on, so a dialog can list it. */
export type TopicMark = {
  verdict: Verdict;
  finding: MatchFinding;
};

/** Where an article in the preview stands: "excepted" is about the topic but
 * also about what it leaves out, "pending" has not been read yet. */
export type PreviewStanding = "match" | "maybe" | "no" | "excepted" | "pending";

export type PreviewRow = {
  standing: PreviewStanding;
  /** Null until Radar has read the article. */
  confidence: number | null;
  /** Too far from the topic to be read at all, though among the closest. */
  far: boolean;
  /** Would not match, whatever the user's mark on this very article says. */
  rejected: boolean;
  finding: MatchFinding;
};

export type TopicPreview = {
  /** "reading": the text itself is still being read, there are no rows yet.
   * "checking": some rows are still pending. */
  status: "reading" | "checking" | "done";
  /** The stored articles closest to the topic, closest first. */
  items: PreviewRow[];
  /** How many stored articles are close enough to be read for the topic. */
  close: number;
  /** The confidence from which an article is a match. */
  line: number;
};

export type MatchList = {
  items: MatchView[];
  total: number;
};

export type RadarStatus = {
  lastSweepAt: Date | null;
  maxUserFeeds: number | null;
  /** Articles that topics cannot find yet: Radar is still preparing them. */
  preparing: number;
};

export type MatchFilters = {
  topicId?: number;
  state?: MatchState;
  /** "match" when left out. */
  standing?: "match" | "maybe";
};

export type InboxState = "new" | "all";

export type InboxFilters = {
  state: InboxState;
  topicId?: number;
};

export const PAGE_SIZE = 20;

export type FeedListItem = {
  id: number;
  url: string;
  kind: string;
  title: string | null;
  fetchIntervalSeconds: number;
  isActive: boolean;
  lastFetchedAt: Date | null;
  lastError: string | null;
  createdAt: Date;
  subscribed: boolean;
  findingCount: number;
  isOwn: boolean;
};
