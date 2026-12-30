export const TOPIC_DESCRIPTION_PLACEHOLDER = "Docker images for pentest";
export const TOPIC_EXCEPT_PLACEHOLDER = "Optional, for example: job offers";

/**
 * How to phrase a topic. Radar reads each article that comes close and answers
 * whether it is about the topic, so it helps to name the subject the way one
 * would to a person.
 */
export function TopicWritingTips({ id }: { id: string }) {
  return (
    <ul id={id} className="font-body text-sm text-muted-foreground flex flex-col gap-0.5">
      <li>A few words are enough: name the subject the way you&rsquo;d tell a friend.</li>
      <li>One subject per topic. Two interests make two topics.</li>
      <li>What gets in the way goes under &ldquo;Except&rdquo;, not in here.</li>
    </ul>
  );
}
