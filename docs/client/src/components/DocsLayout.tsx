import React, { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import {
  BaseLink,
  BaseView,
  DarkModeToggle,
  IconButton,
  IconLink,
  List,
  ListLinkItem,
  Pane,
  SearchPalette,
  Sublist,
  Toolbar,
  Workspace,
  useRefEffect,
} from "aidos-ui";
import { useLocation, useNavigate, useStore } from "@gapp/react";
import type { DocSummary } from "../generated/docs";
import { docsStore } from "../rpc";

export function DocsLayout({ children }: { children: ReactNode }) {
  const location = useLocation();
  const navigate = useNavigate();
  const docs = useStore(docsStore, (s) => s.docs);
  const searchHits = useStore(docsStore, (s) => s.searchHits);
  const searching = useStore(docsStore, (s) => s.searching);

  const [searchOpen, setSearchOpen] = useState(false);
  const [query, setQuery] = useState("");
  const [navOpen, setNavOpen] = useState(() =>
    typeof window !== "undefined" ? window.innerWidth >= 820 : false,
  );
  const mainRef = useRef<HTMLElement | null>(null);

  // Sync sidebar open state across the 820px Workspace compact breakpoint without initial mobile flash
  useEffect(() => {
    const mq = window.matchMedia("(min-width: 820px)");
    const onChange = (e: MediaQueryListEvent) => setNavOpen(e.matches);
    mq.addEventListener("change", onChange);
    return () => mq.removeEventListener("change", onChange);
  }, []);

  // Scroll reader pane to top (or anchor hash) on navigation
  useEffect(() => {
    const el = mainRef.current;
    if (!el) return;
    if (location.hash) {
      const target = document.getElementById(decodeURIComponent(location.hash.slice(1)));
      if (target && el.contains(target)) {
        target.scrollIntoView({ block: "start" });
        return;
      }
    }
    el.scrollTo({ top: 0 });
  }, [location.pathname, location.hash]);

  const openSearch = useCallback(() => {
    setQuery("");
    setSearchOpen(true);
    docsStore.search("");
  }, []);

  const handleQueryChange = useCallback((next: string) => {
    setQuery(next);
    docsStore.search(next);
  }, []);

  const shortcuts = useRefEffect(
    useCallback(() => {
      const keydown = (event: KeyboardEvent) => {
        if (
          event.defaultPrevented ||
          event.isComposing ||
          event.altKey ||
          event.shiftKey ||
          !(event.metaKey || event.ctrlKey) ||
          event.key.toLowerCase() !== "k"
        )
          return;
        event.preventDefault();
        openSearch();
      };
      window.addEventListener("keydown", keydown);
      return () => window.removeEventListener("keydown", keydown);
    }, [openSearch]),
  );

  // Group flat ListDocs catalog into ordered sidebar sections
  const sections = useMemo(() => {
    const groups: Array<{ label: string; items: DocSummary[] }> = [];
    const byName = new Map<string, DocSummary[]>();
    for (const doc of docs) {
      let list = byName.get(doc.section);
      if (!list) {
        list = [];
        byName.set(doc.section, list);
        groups.push({ label: doc.section, items: list });
      }
      list.push(doc);
    }
    return groups;
  }, [docs]);

  const searchOptions = useMemo(() => {
    if (query.trim() === "" && searchHits.length === 0) {
      return docs.map((d) => ({
        value: `/docs/${d.slug}`,
        label: d.title,
        description: `${d.section} — ${d.description}`,
      }));
    }
    return searchHits.map((h) => ({
      value: `/docs/${h.slug}`,
      label: h.title,
      description: `${h.section} — ${h.snippet}`,
    }));
  }, [docs, query, searchHits]);

  return (
    <BaseView
      ref={shortcuts}
      jss={{
        height: "100%",
        width: "100%",
        display: "flex",
        overflow: "hidden",
      }}
    >
      <Workspace
        navigationOpen={navOpen}
        onNavigationOpenChange={setNavOpen}
        navigationTitle={
          <BaseLink
            bare
            color="primary"
            href="/"
            jss={{
              display: "inline-flex",
              alignItems: "center",
              gap: 8,
              padding: 0,
              color: "inherit",
              textDecoration: "none",
              fontWeight: 700,
              letterSpacing: "-0.02em",
              lineHeight: 1,
              verticalAlign: "middle",
            }}
          >
            <img
              src="/favicon.svg"
              alt=""
              width={20}
              height={20}
              style={{ display: "block", flexShrink: 0 }}
            />
            <span style={{ transform: "translateY(-0.5px)" }}>gapp</span>
          </BaseLink>
        }
        navigationToggleMaterial="glass"
        navigation={({ dismissNavigation }) => (
          <Pane
            tag="nav"
            aria-label="Documentation navigation"
            scroll={false}
            padding="none"
            onClickCapture={(event) => {
              if (
                !event.metaKey &&
                !event.ctrlKey &&
                !event.altKey &&
                !event.shiftKey &&
                event.button === 0 &&
                (event.target as Element).closest("a[href]")
              ) {
                dismissNavigation();
              }
            }}
          >
            <BaseView
              jss={{
                flex: 1,
                minHeight: 0,
                overflowY: "auto",
                overscrollBehavior: "contain",
                WebkitOverflowScrolling: "touch",
                padding: "8px 16px 24px",
              }}
            >
              <List aria-label="Documentation pages" navigation jss={{ flexShrink: 0 }}>
                <ListLinkItem
                  href="/"
                  headline="Overview"
                  selected={location.pathname === "/"}
                />
                {sections.map((section) => (
                  <Sublist key={section.label} label={section.label} labelBold>
                    {section.items.map((item) => (
                      <ListLinkItem
                        key={item.slug}
                        href={`/docs/${item.slug}`}
                        headline={item.title}
                        selected={location.pathname === `/docs/${item.slug}`}
                      />
                    ))}
                  </Sublist>
                ))}
              </List>
            </BaseView>
          </Pane>
        )}
      >
        {({ dismissNavigation }) => (
          <>
            <Pane
              tag="main"
              aria-label="Documentation"
              scroll={false}
              overlay="header"
              padding="none"
              jss={{
                " > [data-aidos-pane-body]": { paddingTop: 0 },
              }}
              header={
                <Toolbar
                  variant="floating"
                  actions={
                    <>
                      <IconButton
                        icon="search"
                        bare
                        aria-label="Search documentation"
                        aria-keyshortcuts="Meta+K Control+K"
                        title="Search documentation (⌘K / Ctrl+K)"
                        onClick={openSearch}
                      />
                      <DarkModeToggle />
                      <IconLink
                        bare
                        aria-label="gapp on GitHub"
                        target="_blank"
                        rel="noreferrer"
                        href="https://github.com/germtb/gapp"
                        icon="github"
                      />
                    </>
                  }
                />
              }
            >
              <BaseView
                ref={mainRef}
                jss={{
                  flex: 1,
                  minHeight: 0,
                  width: "100%",
                  overflowY: "auto",
                  overscrollBehavior: "contain",
                  WebkitOverflowScrolling: "touch",
                  paddingTop: "var(--aidos-pane-header-height, 56px)",
                  scrollPaddingTop: "var(--aidos-pane-header-height, 56px)",
                }}
              >
                <BaseView
                  tag="article"
                  jss={{
                    width: "100%",
                    maxWidth: 1060,
                    minWidth: 0,
                    flexShrink: 0,
                    marginInline: "auto",
                    padding: "0 clamp(16px, 4vw, 48px) 72px",
                    overflowX: "clip",
                    " [id]": { scrollMarginTop: "76px" },
                  }}
                >
                  {children}
                </BaseView>
              </BaseView>
            </Pane>

            <SearchPalette
              open={searchOpen}
              onClose={() => setSearchOpen(false)}
              label="Search documentation"
              placeholder="Search guides, APIs, CLI…"
              query={query}
              onQueryChange={handleQueryChange}
              filter={false}
              loading={searching}
              options={searchOptions}
              onSelect={(path) => {
                dismissNavigation();
                setSearchOpen(false);
                void navigate(path);
              }}
            />
          </>
        )}
      </Workspace>
    </BaseView>
  );
}
