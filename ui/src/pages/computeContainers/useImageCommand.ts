import { useEffect, useState } from "react";
import { useWatch, type UseFormReturn } from "react-hook-form";
import { computeContainerApi } from "../../computeContainerApi";
import type { CreateValues } from "./createForm";

/** Long enough not to ask about every prefix of a reference being typed. */
const TYPING_MS = 600;

/** What is known of the image's own command: `none` is an image that runs nothing. */
export type ImageCommand = "noImage" | "reading" | "found" | "none" | "unread";

/** Fills the command with what the image runs, unless the user has written their own. */
export function useImageCommand(form: UseFormReturn<CreateValues>): ImageCommand {
  const [launch, typed] = useWatch({ control: form.control, name: ["launch", "image"] });
  const image = typed.trim();
  const wanted = launch === "command" && image !== "";
  const [answer, setAnswer] = useState<{ image: string; state: ImageCommand } | null>(null);
  const known = answer?.image === image;
  useEffect(() => {
    if (!wanted || known) return;
    let live = true;
    const settle = (command: string, state: ImageCommand) => {
      if (!live) return;
      if (form.getValues("command").trim() === form.getValues("imageCommand")) form.setValue("command", command);
      form.setValue("imageCommand", command);
      setAnswer({ image, state });
    };
    const timer = setTimeout(() => {
      computeContainerApi.imageProgram(image).then(
        ({ command }) => settle(command.trim(), command.trim() ? "found" : "none"),
        () => settle("", "unread"),
      );
    }, TYPING_MS);
    return () => { live = false; clearTimeout(timer); };
  }, [wanted, known, image, form]);
  if (!image) return "noImage";
  return known ? answer.state : "reading";
}
