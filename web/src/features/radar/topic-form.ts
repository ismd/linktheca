import { z } from "zod";
import { ApiError } from "@/shared/api/errors";
import { MIN_TOPIC_TEXT } from "./use-radar";

const TOO_SHORT = `Write at least ${MIN_TOPIC_TEXT} characters`;

/** The texts of a topic, with the limits the server has for them. */
export const topicTexts = {
  description: z
    .string()
    .trim()
    .min(MIN_TOPIC_TEXT, TOO_SHORT)
    .max(2000, "Too long — keep it to a few sentences"),
  except: z
    .string()
    .trim()
    .max(500, "Too long — keep it to a sentence")
    .refine((s) => s === "" || s.length >= MIN_TOPIC_TEXT, TOO_SHORT),
};

export function topicSaveError(err: unknown): string {
  if (err instanceof ApiError && err.status === 400) {
    return err.message || "Invalid input";
  }
  return "Could not save — please try again";
}
