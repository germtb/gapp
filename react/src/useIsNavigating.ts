import { useSyncExternalStore } from "react";
import type { Router } from "@gapp/client";
import { useRouter } from "./router";

export function useIsNavigating<Metadata = any>(
  explicitRouter?: Router<Metadata>,
): boolean {
  const router = useRouter(explicitRouter);
  return useSyncExternalStore(
    router.subscribe,
    router.isNavigating,
    router.isNavigating,
  );
}
