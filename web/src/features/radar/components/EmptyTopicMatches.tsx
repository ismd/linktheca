/** checking: Radar is still reading the stored articles for the topic. */
export function EmptyTopicMatches({ checking = false }: { checking?: boolean }) {
  return (
    <div className="text-center py-16 border border-dashed border-rule">
      <p className="label-sc text-muted-foreground mb-3">Nothing yet</p>
      <p className="font-body italic text-muted-foreground">
        {checking
          ? "Radar is reading the stored articles. What belongs here appears as it goes."
          : "Standing watch. New entries will appear here as they are found."}
      </p>
    </div>
  );
}
