import type { TFunction } from "i18next";
import { useTranslation } from "react-i18next";
import type { AppProblem } from "../../appsApi";

/** A problem in the reader's language by its code (apps fileError.*), else the server's English text. */
export function appProblemText(t: TFunction, problem: AppProblem): string {
  return t(`fileError.${problem.code}`, { ns: "apps", ...(problem.params ?? {}), defaultValue: problem.message || problem.code });
}

/** Where a problem sits: its path in the file and, when known, its line and column. */
export function appProblemWhere(t: TFunction, problem: AppProblem): string {
  const path = problem.path || t("import.problemFile", { ns: "apps" });
  if (problem.line <= 0) return path;
  return t("import.problemAt", { ns: "apps", path, line: problem.line, column: problem.column });
}

/**
 * AppProblems lists what is wrong with an imported app file, in file order as
 * the server sent it: where, what in the reader's language, and the code.
 */
export default function AppProblems({ problems }: { problems: AppProblem[] }) {
  const { t } = useTranslation("apps");
  return (
    <ol aria-label={t("import.problems", { count: problems.length })} className="flex max-h-72 flex-col gap-2 overflow-auto rounded-lg border border-border-subtle p-3">
      {problems.map((problem, index) => (
        <li key={`${problem.path}|${problem.line}|${problem.column}|${problem.code}|${index}`} className="flex min-w-0 flex-col gap-0.5">
          <code className="break-all text-label text-fg-muted">{appProblemWhere(t, problem)}</code>
          <span className="break-words">{appProblemText(t, problem)}</span>
          <code className="text-label text-fg-subtle">{problem.code}</code>
        </li>
      ))}
    </ol>
  );
}
