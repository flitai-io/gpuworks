// Client for opening an app instance's declared page by name
// (docs/reference/api.md "Apps": GET /api/v1/app-instances/open/{name}[/{page}]).
// The server checks the page's parameters against the app's declaration and
// answers where to open it; the console only shows the result. Wire types
// mirror internal/server/api/dto/apps.go.
import { APIError } from "./apiError";
import { localizedResponseError } from "./api";
import type { AppInstance, AppJobParam, AppProblem, AppText } from "./appsApi";

/** One HTTP API an app offers other apps through the platform. */
export interface AppAPI {
  name: string;
  /** Every request below this path is forwarded to the app. */
  path: string;
  /** The methods it takes, all of them when the app names none. */
  methods: string[];
  title: AppText;
  description: AppText;
}

/** One page of an app's interface that opens with parameters (as the query). */
export interface AppPage {
  key: string;
  path: string;
  title: AppText;
  description: AppText;
  params: AppJobParam[];
}

/** What an app offers other apps and whether it calls them (fields of the catalog entry). */
export interface AppCatalogOffers {
  apis: AppAPI[];
  pages: AppPage[];
  calls: boolean;
}

/** Where the console opens a page: path and the checked, encoded query below the instance's entry. */
export interface AppPageOpen {
  instance: AppInstance;
  /** The page's key; "" for the instance's default view. */
  page: string;
  title: AppText;
  path: string;
  query: string;
}

/**
 * AppPageProblems is a refused opening: the parameters do not fit the page
 * (422 APP_PAGE_PARAMS_INVALID). message is the localized summary;
 * problems lists each parameter's problem.
 */
export class AppPageProblems extends Error {
  readonly problems: AppProblem[];
  readonly error: APIError;
  constructor(error: APIError, problems: AppProblem[]) {
    super(error.message);
    this.name = "AppPageProblems";
    this.error = error;
    this.problems = problems;
  }
}

/** The server's address that resolves page of the instance named name with query (the page's parameters). */
export function openPagePath(name: string, page: string | undefined, query: string): string {
  let path = `/api/v1/app-instances/open/${encodeURIComponent(name)}`;
  if (page) path += `/${encodeURIComponent(page)}`;
  const search = query.startsWith("?") ? query.slice(1) : query;
  return search ? `${path}?${search}` : path;
}

/** Resolves where to open page (the default view when absent) of the instance named name with query. */
export async function openAppPage(name: string, page: string | undefined, query: string): Promise<AppPageOpen> {
  const path = openPagePath(name, page, query);
  const res = await fetch(path, { credentials: "include" });
  if (!res.ok) {
    // The problems ride beside the product error; read them before the error consumes the body.
    let problems: AppProblem[] = [];
    try {
      const payload = (await res.clone().json()) as { problems?: AppProblem[] };
      if (Array.isArray(payload.problems)) problems = payload.problems;
    } catch {
      // Not JSON: the error below says what the answer was.
    }
    const error = await localizedResponseError(res, `${path}: ${res.status}`);
    if (error instanceof APIError && problems.length > 0) throw new AppPageProblems(error, problems);
    throw error;
  }
  return res.json() as Promise<AppPageOpen>;
}
