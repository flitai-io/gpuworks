import { customHandlers } from "./custom";
import { libraryHandlers } from "./library";
import { previewHandlers } from "./preview";
import { structuredHandlers } from "./structured";
import { taskHandlers } from "./tasks";

// structuredHandlers first: they answer the demo structured task and the pre-run tool check of POST /tasks,
// and fall through for everything else.
export const handlers = [
  ...structuredHandlers,
  ...libraryHandlers,
  ...taskHandlers,
  ...customHandlers,
  ...previewHandlers,
];
