import { useState } from "react";
import { useForm, useWatch } from "react-hook-form";
import { useNavigate } from "react-router";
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
import { Button } from "@/shared/ui/button";
import { topicSaveError, topicTexts } from "../topic-form";
import { useNewTopicStore } from "../use-new-topic-store";
import { useCreateTopic } from "../use-mutations";
import { TopicFields } from "./TopicFields";
import { TopicPreviewPanel } from "./TopicPreviewPanel";
import type { TopicMark } from "../types";

const schema = z.object(topicTexts);
type FormValues = z.infer<typeof schema>;

function NewTopicForm({ onClose }: { onClose: () => void }) {
  const create = useCreateTopic();
  const navigate = useNavigate();
  const {
    register,
    handleSubmit,
    control,
    formState: { errors },
  } = useForm<FormValues>({
    resolver: zodResolver(schema),
    defaultValues: { description: "", except: "" },
  });
  const [description, except] = useWatch({ control, name: ["description", "except"] });
  const [marks, setMarks] = useState<TopicMark[]>([]);
  const [topError, setTopError] = useState<string | null>(null);

  const onSubmit = handleSubmit(async (texts) => {
    setTopError(null);
    try {
      const topic = await create.mutateAsync({ ...texts, marks });
      toast.success("Saved");
      onClose();
      // Its page shows what Radar finds in the stored articles as it reads them.
      navigate(`/radar/topics/${topic.id}`);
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
        id="new-topic"
        description={register("description")}
        except={register("except")}
        errors={errors}
        disabled={create.isPending}
      />

      <TopicPreviewPanel
        description={description}
        except={except}
        marks={marks}
        onMarksChange={setMarks}
      />

      <DialogFooter>
        <Button type="button" variant="outline" onClick={onClose} disabled={create.isPending}>
          Cancel
        </Button>
        <Button type="submit" disabled={create.isPending}>
          {create.isPending ? "Saving…" : "Save"}
        </Button>
      </DialogFooter>
    </form>
  );
}

export function NewTopicDialog() {
  const isOpen = useNewTopicStore((s) => s.isOpen);
  const close = useNewTopicStore((s) => s.close);

  return (
    <Dialog
      open={isOpen}
      onOpenChange={(o) => {
        if (!o) close();
      }}
    >
      <DialogContent className="paper-surface max-h-[85dvh] overflow-y-auto">
        <DialogHeader>
          <DialogTitle className="display-tight text-3xl">New topic</DialogTitle>
          <DialogDescription className="label-sc text-muted-foreground">
            The first words become its name — rename it any time.
          </DialogDescription>
        </DialogHeader>
        {isOpen && <NewTopicForm onClose={close} />}
      </DialogContent>
    </Dialog>
  );
}
