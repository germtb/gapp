import { useSyncExternalStore } from "react";
import type { Router } from "@gapp/client";

export function useIsNavigating<Metadata>(router: Router<Metadata>): boolean {
  return useSyncExternalStore(
    router.subscribe,
    router.isNavigating,
    router.isNavigating,
  );
}
