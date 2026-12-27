import React from "react";
import { createRoot } from "react-dom/client";
import {
  BaseLinkComponentOverrideContext,
  Column,
  H1,
  Link,
  P,
  Providers,
  darkTheme,
  lightTheme,
} from "aidos-ui";
import "aidos-ui/icons";
import {
  Link as GappLink,
  RouterProvider,
  useCurrentRoute,
  useStore,
} from "@gapp/react";
import { DocsLayout } from "./components/DocsLayout";
import { LandingPage } from "./components/LandingPage";
import { DocPageView } from "./components/MarkdownView";
import { client } from "./client";
import { hydrate } from "./generated/preload";
import { router } from "./routes";
import { docsStore } from "./rpc";
import "./prism.css";

// Bridge aidos-ui's BaseLink directly to @gapp/react's forwardRef Link for SPA navigation
const AidosRouterLink = React.forwardRef<
  HTMLAnchorElement,
  React.AnchorHTMLAttributes<HTMLAnchorElement> & { href?: string }
>(function AidosRouterLink({ href = "/", ...rest }, ref) {
  const external =
    href.startsWith("http://") ||
    href.startsWith("https://") ||
    href.startsWith("mailto:") ||
    href.startsWith("#");
  if (external) {
    return <a ref={ref} href={href} {...rest} />;
  }
  return <GappLink ref={ref} to={href} {...(rest as any)} />;
});

function NotFoundView() {
  return (
    <Column gap="medium" jss={{ paddingTop: 24 }}>
      <H1>Page not found</H1>
      <P>The documentation page you requested does not exist.</P>
      <Link color="primary" href="/docs/introduction">
        Go to Introduction
      </Link>
    </Column>
  );
}

function DocsContent() {
  const route = useCurrentRoute(router);
  const pages = useStore(docsStore, (s) => s.pages);
  const notFoundSlug = useStore(docsStore, (s) => s.notFoundSlug);

  if (!route) return <NotFoundView />;
  if (route.kind === "home") return <LandingPage />;

  const page = pages[route.slug];
  if (page) return <DocPageView page={page} />;
  if (notFoundSlug === route.slug) return <NotFoundView />;
  return null;
}

function App() {
  return (
    <RouterProvider router={router}>
      <BaseLinkComponentOverrideContext.Provider value={AidosRouterLink as any}>
        <Providers themes={{ light: lightTheme, dark: darkTheme }}>
          <DocsLayout>
            <DocsContent />
          </DocsLayout>
        </Providers>
      </BaseLinkComponentOverrideContext.Provider>
    </RouterProvider>
  );
}

// Frame-0 sync hydration for inline ListDocs + background parallel /__preload for GetDoc
hydrate(client, router);

const root = document.getElementById("root");
if (root) {
  createRoot(root).render(<App />);
}
