import { useSyncExternalStore } from "react";
import type { Router } from "@gapp/client";
import { useRouter } from "./router";

export function useCurrentRoute<Metadata>(
  explicitRouter?: Router<Metadata>,
): Metadata | null {
  const router = useRouter(explicitRouter);
  return useSyncExternalStore(router.subscribe, router.current, router.current);
}
