import { useSyncExternalStore } from "react";
import type { Router } from "@gapp/client";

export function useCurrentRoute<Metadata>(
  router: Router<Metadata>,
): Metadata | null {
  return useSyncExternalStore(router.subscribe, router.current, router.current);
}
