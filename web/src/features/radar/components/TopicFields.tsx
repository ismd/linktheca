import type { FieldError, UseFormRegisterReturn } from "react-hook-form";
import { Input } from "@/shared/ui/input";
import { Label } from "@/shared/ui/label";
import {
  TOPIC_DESCRIPTION_PLACEHOLDER,
  TOPIC_EXCEPT_PLACEHOLDER,
  TopicWritingTips,
} from "./TopicWritingTips";

type Props = {
  /** Prefix of the fields' ids. */
  id: string;
  description: UseFormRegisterReturn;
  except: UseFormRegisterReturn;
  errors: { description?: FieldError; except?: FieldError };
  disabled: boolean;
};

/** The two texts Radar reads articles against: what a topic is about, and what
 * it leaves out. */
export function TopicFields({ id, description, except, errors, disabled }: Props) {
  return (
    <>
      <div className="flex flex-col gap-2">
        <Label htmlFor={`${id}-desc`} className="label-sc text-ink-3">
          What to watch for
        </Label>
        <textarea
          id={`${id}-desc`}
          rows={3}
          placeholder={TOPIC_DESCRIPTION_PLACEHOLDER}
          className="border border-rule bg-paper px-3 py-2 font-body text-base placeholder:text-muted-foreground/70 focus:outline-none focus:ring-2 focus:ring-ink/10"
          aria-invalid={errors.description ? "true" : "false"}
          aria-describedby={`${id}-tips`}
          disabled={disabled}
          {...description}
        />
        {errors.description && (
          <p className="text-sm text-vermillion-dark">{errors.description.message}</p>
        )}
        <TopicWritingTips id={`${id}-tips`} />
      </div>
      <div className="flex flex-col gap-2">
        <Label htmlFor={`${id}-except`} className="label-sc text-ink-3">
          Except
        </Label>
        <Input
          id={`${id}-except`}
          placeholder={TOPIC_EXCEPT_PLACEHOLDER}
          autoComplete="off"
          aria-invalid={errors.except ? "true" : "false"}
          disabled={disabled}
          {...except}
        />
        {errors.except && (
          <p className="text-sm text-vermillion-dark">{errors.except.message}</p>
        )}
      </div>
    </>
  );
}
