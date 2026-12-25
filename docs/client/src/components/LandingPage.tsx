import React, { useState } from "react";
import {
  Badge,
  BaseView,
  Button,
  Card,
  Column,
  Divider,
  H2,
  Link,
  Row,
  Tabs,
  Text,
  cssVar,
} from "aidos-ui";
import { Link as GappLink } from "@gapp/react";
import { CodeBlock } from "./MarkdownView";

const SHOWCASE_TABS = [
  {
    id: "proto",
    label: "Proto",
    lang: "protobuf",
    filename: "proto/decks.proto",
    code: `syntax = "proto3";
package app.decks;

message Empty {}
message Deck {
  string id = 1;
  string name = 2;
  optional string theme = 3;
}
message DeckList { repeated Deck decks = 1; }

service Decks {
  rpc ListDecks(Empty) returns (DeckList);
  rpc SaveDeck(Deck) returns (Deck);
}`,
  },
  {
    id: "rust",
    label: "Rust",
    lang: "rust",
    filename: "crates/server/src/decks.rs",
    code: `impl service::DecksServer for AppState {
    async fn list_decks(&self, ctx: RpcContext, _: Empty) -> Result<DeckList, RpcError> {
        let user = gapp::require_auth::<User>(&ctx)?;
        let decks = self.db.list_decks(&user.id).await.map_err(RpcError::internal)?;
        Ok(DeckList { decks })
    }

    async fn save_deck(&self, ctx: RpcContext, deck: Deck) -> Result<Deck, RpcError> {
        let user = gapp::require_auth::<User>(&ctx)?;
        self.db.save_deck(&user.id, deck).await.map_err(RpcError::validation)
    }
}`,
  },
  {
    id: "go",
    label: "Go",
    lang: "go",
    filename: "server/decks.go",
    code: `func (a *App) ListDecks(ctx context.Context, _ *pb.Empty) (*pb.DeckList, error) {
	user, ok := gapp.AuthToken[*User](ctx)
	if !ok {
		return nil, gapp.ErrUnauthenticated("sign in required")
	}
	decks, err := a.db.ListDecks(ctx, user.ID)
	if err != nil {
		return nil, gapp.ErrInternal(err.Error())
	}
	return &pb.DeckList{Decks: decks}, nil
}`,
  },
  {
    id: "react",
    label: "React",
    lang: "tsx",
    filename: "web/src/main.tsx",
    code: `const router = new Router(
  [{ path: "/decks", factory: () => ({ rpcs: [{ method: "app.decks.Decks/ListDecks" }] }) }],
  {
    rpc: { "app.decks.Decks": decksRpc },
    globalRpcs: [{ method: "app.Account/GetMe", preload: "inline" }],
  },
);

// Frame-0 sync hydration for GetMe + parallel binary /__preload for ListDecks
hydrate(registry, router);
createRoot(document.getElementById("root")!).render(<App router={router} />);`,
  },
  {
    id: "swift",
    label: "Swift",
    lang: "swift",
    filename: "ios/App/ApiClient.swift",
    code: `let rpc = GappClient(
    baseURL: URL(string: "https://api.example.com")!,
    tokenProvider: { KeychainStore.loadToken() }
)
let decks = DecksClient(client: rpc)

// Typed SwiftProtobuf message (auto-conforms to SwiftUI Identifiable)
let saved = try await decks.saveDeck(
    .with { $0.id = "d-1"; $0.name = "Brass & Frost" },
    options: .init(timeout: 4)
)`,
  },
] as const;

const PILLARS = [
  {
    badge: "Unified Core",
    title: "One .proto across every client",
    body: "Stop maintaining separate web and mobile API glue. First-party runtimes ship for Go, Rust, Vanilla JS, React, and Swift — and any protobuf language (Kotlin, Python, Dart) speaks the plain HTTP + Protobuf wire spec.",
    href: "/docs/protobuf-and-codegen",
  },
  {
    badge: "Web Without SSR",
    title: "Batched binary preloading + hydrate()",
    body: "Treat web as a first-class native client without running Node.js in production. Parallel binary /__preload overlaps with JS download, tiny inline RPCs hydrate synchronously on frame 0, and withPreload() works with TanStack Query too.",
    href: "/docs/preloading",
  },
  {
    badge: "Real-Time",
    title: "Typed binary WebSockets",
    body: "Full-duplex protobuf frames across server, browser, and native apps. Authenticates via headers, cookies, or subprotocols (never ?token= in URLs), with handshake & heartbeat deadlines and jittered reconnect.",
    href: "/docs/websockets",
  },
  {
    badge: "Operations",
    title: "Single binary, minimal footprint",
    body: "One Go or Rust binary serves RPCs, WebSockets, and web assets. Ships with pooled gzip, immutable asset caching, HttpOnly cookie helpers, bounded-cardinality RPC observability, and gapp call CLI inspection.",
    href: "/docs/deployment",
  },
];

const STATS = [
  { value: "13 KB", label: "Client runtime (gz)", note: "@gapp/client + @gapp/react, 0 deps" },
  { value: "~15 MB", label: "Server RSS at rest", note: "Single static Go or Rust binary" },
  { value: "0", label: "SSR servers needed", note: "Static Vite HTML + binary preload" },
];

export function LandingPage() {
  const [activeTab, setActiveTab] = useState<string>("proto");
  const [copiedInstall, setCopiedInstall] = useState(false);

  const installCmd = "go install github.com/germtb/gapp/cmd/gapp@v0.6.1";
  const currentTab = SHOWCASE_TABS.find((t) => t.id === activeTab) ?? SHOWCASE_TABS[0];

  const handleCopyInstall = () => {
    void navigator.clipboard?.writeText(installCmd);
    setCopiedInstall(true);
    window.setTimeout(() => setCopiedInstall(false), 1600);
  };

  return (
    <Column gap="xxlarge" jss={{ maxWidth: 920, paddingTop: 12 }}>
      {/* Hero */}
      <Column gap="large">
        <Row align="center" gap="small" wrap>
          <Badge size="small" tone="info">
            v0.6.1
          </Badge>
          <Badge size="small" tone="neutral">
            Unified App Framework
          </Badge>
          <Badge size="small" tone="positive">
            Zero runtime deps
          </Badge>
        </Row>

        <Column gap="medium" jss={{ maxWidth: 740 }}>
          <Text
            type="h1"
            bold
            ellipsis={false}
            jss={{
              fontSize: "clamp(32px, 4.8vw, 46px)",
              lineHeight: 1.12,
              letterSpacing: "-0.03em",
              margin: 0,
            }}
          >
            Native UI on every platform. One protobuf core underneath.
          </Text>
          <Text
            size="large"
            color="secondary"
            ellipsis={false}
            jss={{ lineHeight: 1.6, fontSize: 17 }}
          >
            Keep real native UI everywhere — React or Vanilla on web, SwiftUI on iOS &amp; macOS,
            native Android or desktop — unified around one{" "}
            <code style={{ fontFamily: '"JetBrains Mono", monospace', fontSize: "0.9em" }}>
              .proto
            </code>{" "}
            contract, single-binary Go or Rust server, binary preloading, and typed WebSockets.
          </Text>
        </Column>

        <Row align="center" gap="medium" wrap>
          <Link color="primary" size="large" href="/docs/quick-start" icon="arrow-right" iconPosition="right">
            Get Started
          </Link>
          <Button
            size="large"
            color="secondary"
            icon={copiedInstall ? "check" : "copy"}
            onClick={handleCopyInstall}
            jss={{
              fontFamily: '"JetBrains Mono", ui-monospace, monospace',
              fontSize: 13,
              fontWeight: 500,
            }}
          >
            {copiedInstall ? "Copied CLI install" : "go install gapp@v0.6.1"}
          </Button>
          <Link
            color="secondary"
            size="large"
            icon="github"
            href="https://github.com/germtb/gapp"
            target="_blank"
            rel="noreferrer"
          >
            GitHub
          </Link>
        </Row>
      </Column>

      {/* Interactive end-to-end code showcase */}
      <Column gap="small">
        <Row align="center" justify="space-between" wrap gap="small">
          <Text size="small" bold color="secondary" ellipsis={false}>
            One schema across server, web, and native
          </Text>
          <Tabs
            aria-controls="hero-code-panel"
            variant="segmented"
            tabs={SHOWCASE_TABS.map((t) => ({
              id: t.id,
              label: t.label,
              selected: t.id === activeTab,
              onClick: () => setActiveTab(t.id),
            }))}
          />
        </Row>
        <div id="hero-code-panel">
          <CodeBlock
            code={currentTab.code}
            lang={currentTab.lang}
            filename={currentTab.filename}
          />
        </div>
      </Column>

      {/* Visual preload timeline */}
      <Column gap="medium">
        <Column gap="xsmall">
          <H2 jss={{ margin: 0, letterSpacing: "-0.02em" }}>
            No SSR server. No cold-load waterfall.
          </H2>
          <Text color="secondary" ellipsis={false} jss={{ lineHeight: 1.6 }}>
            Instead of executing React on the server or waiting for JS to boot before fetching
            data, gapp overlaps binary protobuf preloading with asset download.
          </Text>
        </Column>

        <Card padding="large" variant="tonal">
          <Column gap="medium">
            <Column gap="xsmall">
              <Text size="small" bold color="secondary" ellipsis={false}>
                Typical SPA waterfall
              </Text>
              <BaseView
                jss={{
                  display: "grid",
                  gridTemplateColumns: "18fr 32fr 24fr 26fr",
                  gap: 6,
                }}
              >
                {["GET HTML", "Download JS", "Fetch auth", "Fetch data"].map((step) => (
                  <BaseView
                    key={step}
                    jss={{
                      padding: "7px 10px",
                      borderRadius: cssVar("--border-radius-m"),
                      backgroundColor: cssVar("--secondary-background"),
                      border: `1px solid ${cssVar("--divider")}`,
                      fontSize: 12,
                      fontFamily: '"JetBrains Mono", monospace',
                      color: cssVar("--secondary-text"),
                      textAlign: "center",
                      whiteSpace: "nowrap",
                      overflow: "hidden",
                      textOverflow: "ellipsis",
                    }}
                  >
                    {step}
                  </BaseView>
                ))}
              </BaseView>
            </Column>

            <Divider />

            <Column gap="xsmall">
              <Text size="small" bold color="primary" ellipsis={false}>
                gapp binary preload + inline frame-0 hydrate()
              </Text>
              <Column gap="xsmall">
                <BaseView
                  jss={{
                    display: "grid",
                    gridTemplateColumns: "28fr 38fr 34fr",
                    gap: 6,
                  }}
                >
                  <BaseView
                    jss={{
                      padding: "7px 10px",
                      borderRadius: cssVar("--border-radius-m"),
                      backgroundColor: cssVar("--light-highlight"),
                      color: cssVar("--highlight-text"),
                      fontSize: 12,
                      fontWeight: 600,
                      fontFamily: '"JetBrains Mono", monospace',
                      textAlign: "center",
                    }}
                  >
                    HTML + inline GetMe
                  </BaseView>
                  <BaseView
                    jss={{
                      padding: "7px 10px",
                      borderRadius: cssVar("--border-radius-m"),
                      backgroundColor: cssVar("--overlay-background"),
                      border: `1px solid ${cssVar("--divider")}`,
                      fontSize: 12,
                      fontFamily: '"JetBrains Mono", monospace',
                      color: cssVar("--primary-text"),
                      textAlign: "center",
                    }}
                  >
                    Download JS + render
                  </BaseView>
                  <span />
                </BaseView>
                <BaseView
                  jss={{
                    display: "grid",
                    gridTemplateColumns: "28fr 38fr 34fr",
                    gap: 6,
                  }}
                >
                  <span />
                  <BaseView
                    jss={{
                      padding: "7px 10px",
                      borderRadius: cssVar("--border-radius-m"),
                      backgroundColor: cssVar("--light-highlight"),
                      color: cssVar("--highlight-text"),
                      fontSize: 12,
                      fontWeight: 600,
                      fontFamily: '"JetBrains Mono", monospace',
                      textAlign: "center",
                    }}
                  >
                    Parallel /__preload (protobuf)
                  </BaseView>
                  <span />
                </BaseView>
              </Column>
            </Column>
          </Column>
        </Card>
      </Column>

      {/* Balanced 2x2 pillar cards */}
      <BaseView
        jss={{
          display: "grid",
          gridTemplateColumns: "1fr",
          gap: 16,
          "@media (min-width: 680px)": {
            gridTemplateColumns: "repeat(2, minmax(0, 1fr))",
          },
        }}
      >
        {PILLARS.map((f) => (
          <GappLink key={f.title} to={f.href} className="gapp-card-link">
            <Card padding="large" jss={{ height: "100%" }}>
              <Column gap="small" jss={{ height: "100%" }}>
                <Row align="center" justify="space-between">
                  <Badge size="small" tone="neutral">
                    {f.badge}
                  </Badge>
                  <Text size="small" color="secondary" ellipsis={false}>
                    →
                  </Text>
                </Row>
                <Text bold size="large" ellipsis={false} jss={{ marginTop: 2 }}>
                  {f.title}
                </Text>
                <Text
                  size="small"
                  color="secondary"
                  ellipsis={false}
                  jss={{ lineHeight: 1.6 }}
                >
                  {f.body}
                </Text>
              </Column>
            </Card>
          </GappLink>
        ))}
      </BaseView>

      {/* Footprint summary (grounded engineering numbers, no synthetic req/s hype) */}
      <BaseView
        jss={{
          display: "grid",
          gridTemplateColumns: "1fr",
          gap: 12,
          "@media (min-width: 680px)": {
            gridTemplateColumns: "repeat(3, minmax(0, 1fr))",
          },
        }}
      >
        {STATS.map((s) => (
          <Card key={s.label} padding="large" variant="tonal">
            <Column gap="xsmall">
              <Text
                bold
                ellipsis={false}
                jss={{
                  fontSize: 28,
                  letterSpacing: "-0.03em",
                  fontFamily: '"JetBrains Mono", monospace',
                }}
              >
                {s.value}
              </Text>
              <Text bold size="small" ellipsis={false}>
                {s.label}
              </Text>
              <Text size="small" color="secondary" ellipsis={false}>
                {s.note}
              </Text>
            </Column>
          </Card>
        ))}
      </BaseView>
    </Column>
  );
}
