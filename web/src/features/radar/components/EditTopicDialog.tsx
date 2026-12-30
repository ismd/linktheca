import { useState } from "react";
import { useForm, useWatch } from "react-hook-form";
import { zodResolver } from "@hookform/resolvers/zod";
import { z } from "zod";
import { toast } from "sonner";
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
  DialogFooter,
  DialogDescription,
} from "@/shared/ui/dialog";
import { Input } from "@/shared/ui/input";
import { Label } from "@/shared/ui/label";
import { Button } from "@/shared/ui/button";
import { topicSaveError, topicTexts } from "../topic-form";
import { useUpdateTopic } from "../use-mutations";
import { useTopicMarksQuery } from "../use-radar";
import type { TopicMark, TopicWithStats } from "../types";
import type { UpdateTopicInput } from "../api";
import { TopicFields } from "./TopicFields";
import { TopicPreviewPanel } from "./TopicPreviewPanel";

const schema = z.object({
  ...topicTexts,
  name: z.string().trim().min(1, "Name is required").max(200, "Name too long"),
});
type FormValues = z.infer<typeof schema>;

type Props = {
  topic: TopicWithStats;
  open: boolean;
  onOpenChange: (open: boolean) => void;
};

function EditTopicForm({ topic, onClose }: { topic: TopicWithStats; onClose: () => void }) {
  const update = useUpdateTopic();
  const {
    register,
    handleSubmit,
    control,
    formState: { errors },
  } = useForm<FormValues>({
    resolver: zodResolver(schema),
    defaultValues: {
      name: topic.name,
      description: topic.description,
      except: topic.except ?? "",
    },
  });
  const [description, except] = useWatch({ control, name: ["description", "except"] });
  const [topError, setTopError] = useState<string | null>(null);

  // The saved marks until the user changes them. Marking waits for them to
  // load, so a save can never replace marks it has not seen.
  const savedMarks = useTopicMarksQuery(topic.id);
  const [editedMarks, setEditedMarks] = useState<TopicMark[] | null>(null);
  const marks = editedMarks ?? savedMarks.data ?? [];

  const onSubmit = handleSubmit(async (values) => {
    setTopError(null);
    const patch: UpdateTopicInput = {};
    if (values.name !== topic.name) patch.name = values.name;
    if (values.description !== topic.description) patch.description = values.description;
    if (values.except !== (topic.except ?? "")) patch.except = values.except;
    if (editedMarks !== null) patch.marks = editedMarks;
    if (Object.keys(patch).length === 0) {
      onClose();
      return;
    }
    try {
      await update.mutateAsync({ id: topic.id, input: patch });
      toast.success("Saved");
      onClose();
    } catch (err) {
      setTopError(topicSaveError(err));
    }
  });

  return (
    <form onSubmit={onSubmit} noValidate className="flex flex-col gap-4">
      {topError && (
        <div
          role="alert"
          className="border border-vermillion bg-paper-2 px-3 py-2 text-sm text-vermillion-dark"
        >
          {topError}
        </div>
      )}
      <TopicFields
        id="edit-topic"
        description={register("description")}
        except={register("except")}
        errors={errors}
        disabled={update.isPending}
      />
      <TopicPreviewPanel
        description={description}
        except={except}
        marks={marks}
        onMarksChange={savedMarks.isSuccess ? setEditedMarks : undefined}
      />
      <div className="flex flex-col gap-2">
        <Label htmlFor="edit-topic-name" className="label-sc text-ink-3">Name</Label>
        <Input
          id="edit-topic-name"
          aria-invalid={errors.name ? "true" : "false"}
          disabled={update.isPending}
          {...register("name")}
        />
        {errors.name && (
          <p className="text-sm text-vermillion-dark">{errors.name.message}</p>
        )}
      </div>
      <DialogFooter>
        <Button type="button" variant="outline" onClick={onClose} disabled={update.isPending}>
          Cancel
        </Button>
        <Button type="submit" disabled={update.isPending}>
          {update.isPending ? "Saving…" : "Save"}
        </Button>
      </DialogFooter>
    </form>
  );
}

export function EditTopicDialog({ topic, open, onOpenChange }: Props) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="paper-surface max-h-[85dvh] overflow-y-auto">
        <DialogHeader>
          <DialogTitle className="display-tight text-3xl">Edit topic</DialogTitle>
          <DialogDescription className="label-sc text-muted-foreground">
            Changing what to watch for has the stored articles read again; renaming doesn&rsquo;t.
          </DialogDescription>
        </DialogHeader>
        {open && <EditTopicForm topic={topic} onClose={() => onOpenChange(false)} />}
      </DialogContent>
    </Dialog>
  );
}
