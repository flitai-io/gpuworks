import { keepPreviousData, useQuery } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import { compileSpec } from "../api/endpoints/library";
import type { StudioTaskSpec } from "../api/types";

export function useDebounced<T>(value: T, ms: number): T {
  const [v, setV] = useState(value);
  useEffect(() => {
    const id = setTimeout(() => setV(value), ms);
    return () => clearTimeout(id);
  }, [value, ms]);
  return v;
}

/** Debounced POST /compile for previews (wizard confirm step, template editor). */
export function useCompile(spec: StudioTaskSpec | null, ms = 400) {
  const debounced = useDebounced(spec, ms);
  return useQuery({
    queryKey: ["compile", debounced],
    queryFn: ({ signal }) => compileSpec(debounced!, { signal }),
    enabled: !!debounced,
    placeholderData: keepPreviousData,
    staleTime: 30_000,
    retry: false,
  });
}
