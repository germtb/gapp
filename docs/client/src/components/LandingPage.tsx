import React, { useState } from "react";
import {
  Badge,
  BaseView,
  Button,
  Column,
  H1,
  Link,
  Row,
  Tabs,
  Text,
  cssVar,
} from "aidos-ui";
import { CardLink, CodeBlock } from "./MarkdownView";

const SHOWCASE_TABS = [
  {
    id: "proto",
    label: "Proto",
    lang: "protobuf",
    filename: "proto/tasks.proto",
    code: `syntax = "proto3";
package app.tasks;

service Tasks {
  rpc ListTasks(ListTasksRequest) returns (ListTasksResponse);
  rpc CreateTask(CreateTaskRequest) returns (CreateTaskResponse);
}

message Task {
  string id = 1;
  string title = 2;
  bool completed = 3;
}

message ListTasksRequest  { optional bool completed = 1; }
message ListTasksResponse { repeated Task tasks = 1; }
message CreateTaskRequest { string title = 1; }
message CreateTaskResponse { Task task = 1; }`,
  },
  {
    id: "rust",
    label: "Rust",
    lang: "rust",
    filename: "crates/server/src/tasks.rs",
    code: `impl service::TasksServer for AppState {
    async fn list_tasks(&self, ctx: RpcContext, req: ListTasksRequest) -> Result<ListTasksResponse, RpcError> {
        let user = gapp::require_auth::<User>(&ctx)?;
        let tasks = self.db.list_tasks(&user.id, req.completed).await.map_err(RpcError::internal)?;
        Ok(ListTasksResponse { tasks })
    }

    async fn create_task(&self, ctx: RpcContext, req: CreateTaskRequest) -> Result<CreateTaskResponse, RpcError> {
        let user = gapp::require_auth::<User>(&ctx)?;
        let task = self.db.create_task(&user.id, &req.title).await.map_err(RpcError::validation)?;
        Ok(CreateTaskResponse { task: Some(task) })
    }
}`,
  },
  {
    id: "go",
    label: "Go",
    lang: "go",
    filename: "server/tasks.go",
    code: `func (a *App) ListTasks(ctx context.Context, req *pb.ListTasksRequest) (*pb.ListTasksResponse, error) {
	user, ok := gapp.AuthToken[*User](ctx)
	if !ok {
		return nil, gapp.ErrUnauthenticated("sign in required")
	}
	tasks, err := a.db.ListTasks(ctx, user.ID, req.Completed)
	if err != nil {
		return nil, gapp.ErrInternal(err.Error())
	}
	return &pb.ListTasksResponse{Tasks: tasks}, nil
}`,
  },
  {
    id: "react",
    label: "React",
    lang: "tsx",
    filename: "web/src/main.tsx",
    code: `const client = createClient({ timeoutMs: 15_000 });
const router = createRouter(
  [{ path: "/tasks", factory: () => ({ rpcs: [{ method: "app.tasks.Tasks/ListTasks" }] }) }],
  { client, globalRpcs: [{ method: "app.Account/GetMe", preload: "inline" }] },
);

// Frame-0 sync hydration for GetMe + parallel binary /__preload for ListTasks
hydrate(client, router);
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
let tasks = TasksClient(client: rpc)

// Task auto-conforms to SwiftUI Identifiable via its string id field
let res = try await tasks.createTask(
    .with { $0.title = "Ship iOS client" },
    options: .init(timeout: 4)
)`,
  },
  {
    id: "kotlin",
    label: "Kotlin",
    lang: "kotlin",
    filename: "kotlin/src/main/kotlin/ApiClient.kt",
    code: `val rpc = GappClient(
    baseUrl = "https://api.example.com",
    tokenProvider = { tokenStore.loadToken() },
)
val tasks = TasksClient(rpc)

// End-to-end coroutine deadline covering auth, headers, and HTTP I/O
val res = tasks.createTask(
    CreateTaskRequest.newBuilder().setTitle("Ship Kotlin client").build(),
    options = GappCallOptions(timeoutMs = 4_000L),
)`,
  },
] as const;

const PILLARS = [
  {
    badge: "Unified Core",
    title: "One .proto across every client",
    body: "Define services and messages once. Generate typed bindings for your server and every client — Web, Swift, Kotlin, or any language speaking the plain HTTP + Protobuf wire spec.",
    href: "/docs/protobuf-and-codegen",
  },
  {
    badge: "Real-Time",
    title: "Typed binary WebSockets",
    body: "Full-duplex protobuf frames across server, browser, and native apps. Authenticates via headers, cookies, or subprotocols (never ?token= in URLs), with deadlines and jittered reconnect.",
    href: "/docs/websockets",
  },
  {
    badge: "Web Performance",
    title: "Batched binary preloading",
    body: "Overlap web route RPCs with JS download over /__preload, hydrate tiny RPCs like GetMe synchronously on frame 0, and prefetch routes quietly on hover.",
    href: "/docs/preloading",
  },
  {
    badge: "Operations",
    title: "One server, minimal footprint",
    body: "Your gapp server serves RPCs, WebSockets, and web assets directly with pooled gzip, immutable asset caching, HttpOnly cookie helpers, bounded observability, and gapp call CLI inspection.",
    href: "/docs/deployment",
  },
];

const STATS = [
  { value: "1", label: "Shared .proto contract", note: "Server, web, mobile, and desktop" },
  { value: "13 KB", label: "Web runtime (gz)", note: "@gapp/client + @gapp/react, 0 deps" },
  { value: "~15 MB", label: "Server RSS at rest", note: "Single compiled server binary" },
];

export function LandingPage() {
  const [activeTab, setActiveTab] = useState<string>("proto");
  const [copiedInstall, setCopiedInstall] = useState(false);

  const installCmd = "go install github.com/germtb/gapp/cmd/gapp@v0.9.0";
  const currentTab = SHOWCASE_TABS.find((t) => t.id === activeTab) ?? SHOWCASE_TABS[0];

  const handleCopyInstall = () => {
    void navigator.clipboard?.writeText(installCmd);
    setCopiedInstall(true);
    window.setTimeout(() => setCopiedInstall(false), 1600);
  };

  return (
    <Column gap="xxlarge" jss={{ maxWidth: 920, width: "100%", minWidth: 0, paddingTop: 12 }}>
      {/* Hero */}
      <Column gap="large" jss={{ minWidth: 0 }}>
        <Row align="center" gap="small" wrap>
          <Badge size="small" tone="info">
            v0.9.0
          </Badge>
          <Badge size="small" tone="neutral">
            Unified App Framework
          </Badge>
          <Badge size="small" tone="positive">
            Zero runtime deps
          </Badge>
        </Row>

        <Column gap="small" jss={{ maxWidth: 680 }}>
          <H1
            bold
            ellipsis={false}
            jss={{
              lineHeight: 1.2,
              letterSpacing: "-0.02em",
              margin: 0,
            }}
          >
            Native UI on every platform. One protobuf core underneath.
          </H1>
          <Text color="secondary" ellipsis={false} jss={{ lineHeight: 1.6 }}>
            Keep real native UI everywhere — React or Vanilla on web, SwiftUI on Apple platforms,
            Kotlin on Android &amp; desktop — unified around one{" "}
            <code
              style={{
                fontFamily: '"JetBrains Mono", ui-monospace, monospace',
                fontSize: "0.875em",
                backgroundColor: "color-mix(in srgb, var(--primary-text) 5.5%, transparent)",
                border: "1px solid color-mix(in srgb, var(--primary-text) 9%, transparent)",
                color: cssVar("--primary-text"),
                borderRadius: cssVar("--border-radius-s"),
                padding: "1px 5px",
              }}
            >
              .proto
            </code>{" "}
            contract, one gapp server, typed WebSockets, and fast binary web preloading.
          </Text>
        </Column>

        <Row align="center" gap="small" wrap>
          <Link color="primary" href="/docs/quick-start" icon="arrow-right" iconPosition="right">
            Get Started
          </Link>
          <Link
            color="secondary"
            icon="github"
            href="https://github.com/germtb/gapp"
            target="_blank"
            rel="noreferrer"
          >
            GitHub
          </Link>
          <Button
            color="secondary"
            icon={copiedInstall ? "check" : "copy"}
            onClick={handleCopyInstall}
            jss={{
              fontFamily: '"JetBrains Mono", ui-monospace, monospace',
              fontWeight: 500,
            }}
          >
            {copiedInstall ? "Copied CLI install" : "go install gapp@v0.9.0"}
          </Button>
        </Row>
      </Column>

      {/* Interactive end-to-end code showcase */}
      <Column gap="small" jss={{ minWidth: 0, width: "100%" }}>
        <Row align="center" justify="space-between" wrap gap="small">
          <Text size="small" bold color="secondary" ellipsis={false}>
            One schema across server, web, and native
          </Text>
          <BaseView jss={{ maxWidth: "100%", overflowX: "auto" }}>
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
          </BaseView>
        </Row>
        <BaseView id="hero-code-panel" jss={{ minWidth: 0, width: "100%" }}>
          <CodeBlock
            code={currentTab.code}
            lang={currentTab.lang}
            filename={currentTab.filename}
          />
        </BaseView>
      </Column>

      {/* Balanced 2x2 pillar cards */}
      <BaseView
        jss={{
          display: "grid",
          gridTemplateColumns: "1fr",
          gap: 16,
          width: "100%",
          "@media (min-width: 680px)": {
            gridTemplateColumns: "repeat(2, minmax(0, 1fr))",
          },
        }}
      >
        {PILLARS.map((f) => (
          <CardLink key={f.title} href={f.href}>
            <Column gap="small" jss={{ height: "100%" }}>
              <Row align="center" justify="space-between">
                <Badge size="small" tone="neutral">
                  {f.badge}
                </Badge>
                <Text size="small" color="secondary" ellipsis={false}>
                  →
                </Text>
              </Row>
              <Text bold ellipsis={false} jss={{ marginTop: 2 }}>
                {f.title}
              </Text>
              <Text color="secondary" ellipsis={false} jss={{ lineHeight: 1.6 }}>
                {f.body}
              </Text>
            </Column>
          </CardLink>
        ))}
      </BaseView>

      {/* Footprint summary */}
      <BaseView
        jss={{
          display: "grid",
          gridTemplateColumns: "1fr",
          gap: 12,
          width: "100%",
          "@media (min-width: 680px)": {
            gridTemplateColumns: "repeat(3, minmax(0, 1fr))",
          },
        }}
      >
        {STATS.map((s) => (
          <BaseView
            key={s.label}
            jss={{
              padding: "18px 20px",
              borderRadius: cssVar("--border-radius-l"),
              backgroundColor: cssVar("--overlay-background"),
              border: `1px solid ${cssVar("--divider")}`,
            }}
          >
            <Column gap="xsmall">
              <Text
                bold
                size="xlarge"
                ellipsis={false}
                jss={{
                  letterSpacing: "-0.02em",
                  fontFamily: '"JetBrains Mono", monospace',
                }}
              >
                {s.value}
              </Text>
              <Text bold ellipsis={false}>
                {s.label}
              </Text>
              <Text size="small" color="secondary" ellipsis={false}>
                {s.note}
              </Text>
            </Column>
          </BaseView>
        ))}
      </BaseView>
    </Column>
  );
}
