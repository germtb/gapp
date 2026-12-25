import React, {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useSyncExternalStore,
} from "react";
import type {
  LocationSnapshot,
  NavigateOptions,
  Router,
  SearchParamUpdater,
  UpdateSearchParamsOptions,
} from "@gapp/client";

const RouterContext = createContext<Router<any> | null>(null);

export function RouterProvider<Metadata>({
  router,
  children,
}: {
  router: Router<Metadata>;
  children: React.ReactNode;
}) {
  return (
    <RouterContext.Provider value={router}>{children}</RouterContext.Provider>
  );
}

export function useRouter<Metadata = any>(
  explicit?: Router<Metadata>,
): Router<Metadata> {
  const fromCtx = useContext(RouterContext) as Router<Metadata> | null;
  const router = explicit ?? fromCtx;
  if (!router) {
    throw new Error(
      "No Router provided. Wrap your app in <RouterProvider router={router}> or pass router directly.",
    );
  }
  return router;
}

export function useLocation<Metadata = any>(
  explicitRouter?: Router<Metadata>,
): LocationSnapshot {
  const router = useRouter(explicitRouter);
  return useSyncExternalStore(
    router.subscribe,
    router.location,
    router.location,
  );
}

export function useParams<
  Params extends Record<string, string | undefined> = Record<
    string,
    string | undefined
  >,
>(explicitRouter?: Router<any>): Params {
  return useLocation(explicitRouter).params as Params;
}

export function useSearchParams(
  explicitRouter?: Router<any>,
): [
  URLSearchParams,
  (
    updater: SearchParamUpdater,
    options?: UpdateSearchParamsOptions,
  ) => Promise<void>,
] {
  const router = useRouter(explicitRouter);
  const loc = useLocation(router);
  const setSearchParams = useCallback(
    (updater: SearchParamUpdater, options?: UpdateSearchParamsOptions) =>
      router.updateSearchParams(updater, options),
    [router],
  );
  return [loc.query, setSearchParams];
}

export type NavigateFn = ((
  to: string,
  options?: NavigateOptions,
) => Promise<void>) & {
  back: () => void;
  forward: () => void;
  go: (delta: number) => void;
};

export function useNavigate(explicitRouter?: Router<any>): NavigateFn {
  const router = useRouter(explicitRouter);
  return useMemo(() => {
    const fn = ((to: string, options?: NavigateOptions) =>
      router.navigate(to, options)) as NavigateFn;
    fn.back = () => router.back();
    fn.forward = () => router.forward();
    fn.go = (delta: number) => router.go(delta);
    return fn;
  }, [router]);
}

export function useIsActive(
  to: string,
  options?: { exact?: boolean },
  explicitRouter?: Router<any>,
): boolean {
  const router = useRouter(explicitRouter);
  const exact = options?.exact ?? false;
  // Re-evaluate whenever location changes
  useLocation(router);
  return router.isActive(to, exact);
}

export type LinkProps = Omit<
  React.AnchorHTMLAttributes<HTMLAnchorElement>,
  "href"
> & {
  to: string;
  replace?: boolean;
  state?: unknown;
  activeClassName?: string;
  exact?: boolean;
  /** Prefetch route RPCs on pointer hover/focus/press (default: "intent"). */
  prefetch?: "intent" | "none";
  router?: Router<any>;
};

const HOVER_PREFETCH_DWELL_MS = 55;

export const Link = React.forwardRef<HTMLAnchorElement, LinkProps>(
  function Link(
    {
      to,
      replace,
      state,
      activeClassName,
      exact,
      prefetch = "intent",
      router: explicitRouter,
      className,
      onClick,
      onPointerEnter,
      onPointerLeave,
      onPointerDown,
      onFocus,
      target,
      download,
      ...rest
    },
    ref,
  ) {
    const router = useRouter(explicitRouter);
    const active = useIsActive(to, { exact }, router);
    const dwellTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

    const cancelDwell = useCallback(() => {
      if (dwellTimerRef.current !== null) {
        clearTimeout(dwellTimerRef.current);
        dwellTimerRef.current = null;
      }
    }, []);

    useEffect(() => cancelDwell, [cancelDwell]);

    const canPrefetch =
      prefetch !== "none" &&
      (!target || target === "_self") &&
      download === undefined;

    const triggerPrefetchNow = () => {
      cancelDwell();
      if (canPrefetch) {
        void router.prefetch(to);
      }
    };

    const handlePointerEnter = (e: React.PointerEvent<HTMLAnchorElement>) => {
      onPointerEnter?.(e);
      if (!canPrefetch) return;
      cancelDwell();
      dwellTimerRef.current = setTimeout(() => {
        dwellTimerRef.current = null;
        void router.prefetch(to);
      }, HOVER_PREFETCH_DWELL_MS);
    };

    const handlePointerLeave = (e: React.PointerEvent<HTMLAnchorElement>) => {
      onPointerLeave?.(e);
      cancelDwell();
    };

    const handlePointerDown = (e: React.PointerEvent<HTMLAnchorElement>) => {
      onPointerDown?.(e);
      triggerPrefetchNow();
    };

    const handleFocus = (e: React.FocusEvent<HTMLAnchorElement>) => {
      onFocus?.(e);
      triggerPrefetchNow();
    };

    const handleClick = (e: React.MouseEvent<HTMLAnchorElement>) => {
      cancelDwell();
      onClick?.(e);
      if (
        e.defaultPrevented ||
        e.button !== 0 ||
        e.metaKey ||
        e.ctrlKey ||
        e.shiftKey ||
        e.altKey ||
        (target && target !== "_self") ||
        download !== undefined
      ) {
        return;
      }
      e.preventDefault();
      void router.navigate(to, { replace, state });
    };

    const mergedClass =
      active && activeClassName
        ? className
          ? `${className} ${activeClassName}`
          : activeClassName
        : className;

    return (
      <a
        {...rest}
        ref={ref}
        href={to}
        target={target}
        download={download}
        className={mergedClass}
        aria-current={active ? "page" : undefined}
        data-active={active ? "true" : undefined}
        onPointerEnter={handlePointerEnter}
        onPointerLeave={handlePointerLeave}
        onPointerDown={handlePointerDown}
        onFocus={handleFocus}
        onClick={handleClick}
      />
    );
  },
);

export function Redirect({
  to,
  replace = true,
  state,
  router: explicitRouter,
}: {
  to: string;
  replace?: boolean;
  state?: unknown;
  router?: Router<any>;
}) {
  const router = useRouter(explicitRouter);
  useEffect(() => {
    void router.navigate(to, { replace, state });
  }, [router, to, replace, state]);
  return null;
}

export function RouteView({
  router: explicitRouter,
  notFound = null,
}: {
  router?: Router<{ component: React.ComponentType<any> }>;
  notFound?: React.ReactNode;
}) {
  const router = useRouter(explicitRouter);
  const metadata = useSyncExternalStore(
    router.subscribe,
    router.current,
    router.current,
  );
  if (!metadata) {
    return <>{notFound}</>;
  }
  const Component = metadata.component;
  return <Component />;
}
