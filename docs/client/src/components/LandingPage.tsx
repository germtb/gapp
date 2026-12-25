import React from "react";
import {
  Badge,
  BaseLink,
  BaseView,
  Card,
  Column,
  H1,
  H2,
  Link,
  P,
  Row,
  Table,
  Text,
  cssVar,
} from "aidos-ui";
import { CodeBlock } from "./MarkdownView";

const FEATURES = [
  {
    badge: "Protocol",
    title: "One .proto, four languages",
    body: "Generate Go service interfaces, Rust Axum/Prost traits, TypeScript clients with per-call deadlines, and SwiftPM iOS/macOS clients with Identifiable models.",
    href: "/docs/rpc-and-codegen",
  },
  {
    badge: "Zero SSR",
    title: "Binary preloading + hydrate()",
    body: "Serve your built Vite index.html immediately while parallel binary /__preload streams route data and tiny inline RPCs hydrate synchronously on frame 0.",
    href: "/docs/preloading",
  },
  {
    badge: "Real-Time",
    title: "Typed binary WebSockets",
    body: "Full-duplex protobuf WebSockets across Go, Rust, TypeScript, and Swift — zero URL tokens, handshake & heartbeat deadlines, jittered reconnect.",
    href: "/docs/websockets",
  },
  {
    badge: "Minimal",
    title: "13 KB client, 0 allocs/op Go",
    body: "Zero runtime deps in @gapp/client (11.2 KB gz) and @gapp/react (1.8 KB gz). Single static binary deployment on Hetzner or Fly.io.",
    href: "/docs/benchmarks",
  },
];

export function LandingPage() {
  return (
    <Column gap="xlarge" jss={{ maxWidth: 960, paddingTop: 12 }}>
      <Column gap="medium">
        <Row gap="small" align="center">
          <Badge tone="info" size="small">
            v0.6.1
          </Badge>
          <Text size="small" color="secondary">
            Go · Rust · TypeScript · React · Swift
          </Text>
        </Row>

        <H1 jss={{ fontSize: "clamp(32px, 5vw, 48px)", lineHeight: 1.12, margin: 0 }}>
          Full-stack protobuf RPC without SSR bloat.
        </H1>

        <P jss={{ fontSize: 18, color: cssVar("--secondary-text"), maxWidth: 660, lineHeight: 1.6 }}>
          Define your API once in <code style={{ fontFamily: '"JetBrains Mono", monospace' }}>.proto</code>.
          Ship fast Go or Rust servers, a 13 KB React web client with binary preloading, and a native Swift client — all wire-verified together.
        </P>

        <Row gap="medium" jss={{ flexWrap: "wrap", paddingTop: 4 }}>
          <Link color="primary" href="/docs/quick-start">
            Get Started
          </Link>
          <Link color="secondary" href="/docs/introduction">
            Read the Docs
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
        </Row>
      </Column>

      <CodeBlock
        lang="bash"
        code={`go install github.com/germtb/gapp/cmd/gapp@v0.6.1\ngapp init myapp --backend rust --framework react -y\ncd myapp && gapp run --port 8080`}
      />

      <BaseView
        jss={{
          display: "grid",
          gridTemplateColumns: "repeat(auto-fit, minmax(260px, 1fr))",
          gap: 16,
        }}
      >
        {FEATURES.map((f) => (
          <BaseLink key={f.title} bare color="secondary" href={f.href} jss={{ padding: 0, display: "block" }}>
            <Card padding="large" jss={{ height: "100%" }}>
              <Column gap="small">
                <Row>
                  <Badge size="small">{f.badge}</Badge>
                </Row>
                <Text bold size="large">
                  {f.title}
                </Text>
                <Text size="small" color="secondary" jss={{ lineHeight: 1.55 }}>
                  {f.body}
                </Text>
              </Column>
            </Card>
          </BaseLink>
        ))}
      </BaseView>

      <Column gap="medium">
        <H2 jss={{ margin: 0 }}>Performance</H2>
        <Text color="secondary">
          100-item payload, 16 concurrent HTTP clients, gzip enabled (Apple M5 Max). This documentation site itself runs on a single Go gapp binary.
        </Text>
        <Table>
          <thead>
            <tr>
              <th>Framework</th>
              <th>RPC req/s</th>
              <th>Page + Preload req/s</th>
              <th>RSS Memory</th>
              <th>Client JS (gz)</th>
            </tr>
          </thead>
          <tbody>
            <tr>
              <td>
                <strong>Rust gapp</strong>
              </td>
              <td>48,105</td>
              <td>21,714</td>
              <td>15.8 MB</td>
              <td>13.0 KB</td>
            </tr>
            <tr>
              <td>
                <strong>Go gapp</strong>
              </td>
              <td>41,029</td>
              <td>20,149</td>
              <td>81.7 MB</td>
              <td>13.0 KB</td>
            </tr>
            <tr>
              <td>Next.js 15.5</td>
              <td>3,875</td>
              <td>660</td>
              <td>395.4 MB</td>
              <td>103 KB</td>
            </tr>
          </tbody>
        </Table>
      </Column>
    </Column>
  );
}
