import Prism from "prismjs";
import "prismjs/components/prism-bash";
import "prismjs/components/prism-docker";
import "prismjs/components/prism-go";
import "prismjs/components/prism-http";
import "prismjs/components/prism-json";
import "prismjs/components/prism-jsx";
import "prismjs/components/prism-kotlin";
import "prismjs/components/prism-protobuf";
import "prismjs/components/prism-rust";
import "prismjs/components/prism-swift";
import "prismjs/components/prism-tsx";
import "prismjs/components/prism-typescript";
import React, { useEffect, useMemo, useRef, useState } from "react";
import {
  Badge,
  BaseLink,
  BaseView,
  Card,
  Column,
  Divider,
  H1,
  H2,
  H3,
  IconButton,
  Li,
  Notice,
  P,
  Row,
  Table,
  Tabs,
  Text,
  cssVar,
} from "aidos-ui";
import type { DocPage } from "../generated/docs";

export function CardLink({
  href,
  padding = "large",
  children,
}: {
  href: string;
  padding?: "medium" | "large";
  children: React.ReactNode;
}) {
  return (
    <BaseLink
      bare
      color="secondary"
      href={href}
      jss={{
        display: "block",
        width: "100%",
        height: "100%",
        padding: 0,
        color: "inherit",
        textDecoration: "none",
        borderRadius: cssVar("--border-radius-l"),
      }}
    >
      <Card
        padding={padding}
        jss={{
          height: "100%",
          transition: "background-color 140ms ease, border-color 140ms ease",
          ":hover": {
            backgroundColor:
              "color-mix(in srgb, var(--primary-text) 2.5%, var(--overlay-background))",
            borderColor:
              "color-mix(in srgb, var(--primary-text) 22%, var(--divider))",
          },
        }}
      >
        {children}
      </Card>
    </BaseLink>
  );
}

const SPA_WATERFALL = [
  { label: "GET HTML", start: 0, width: 16 },
  { label: "Download JS", start: 16, width: 32 },
  { label: "Auth (GetMe)", start: 48, width: 24 },
  { label: "Route RPCs", start: 72, width: 28 },
] as const;

const GAPP_WATERFALL = [
  { label: "HTML + GetMe", start: 0, width: 20, accent: true },
  { label: "Download JS", start: 20, width: 32, accent: false },
  { label: "/__preload", start: 14, width: 34, accent: true },
] as const;

function WaterfallRows({
  rows,
  finishAt,
}: {
  rows: ReadonlyArray<{ label: string; start: number; width: number; accent?: boolean }>;
  finishAt?: number;
}) {
  return (
    <BaseView jss={{ position: "relative", display: "flex", flexDirection: "column", gap: 8 }}>
      {rows.map((row) => (
        <BaseView
          key={row.label}
          jss={{
            display: "grid",
            gridTemplateColumns: "96px minmax(0, 1fr)",
            alignItems: "center",
            gap: 10,
            "@media (min-width: 520px)": {
              gridTemplateColumns: "110px minmax(0, 1fr)",
              gap: 12,
            },
          }}
        >
          <Text
            size="small"
            color={row.accent ? "primary" : "secondary"}
            ellipsis={false}
            jss={{
              fontFamily: '"JetBrains Mono", ui-monospace, monospace',
              whiteSpace: "nowrap",
            }}
          >
            {row.label}
          </Text>
          <BaseView
            jss={{
              position: "relative",
              height: 10,
              borderRadius: 999,
              backgroundColor: "color-mix(in srgb, var(--primary-text) 5%, transparent)",
              overflow: "hidden",
            }}
          >
            <BaseView
              jss={{
                position: "absolute",
                top: 0,
                bottom: 0,
                left: `${row.start}%`,
                width: `${row.width}%`,
                borderRadius: 999,
                backgroundColor: row.accent
                  ? cssVar("--highlight")
                  : "color-mix(in srgb, var(--primary-text) 28%, transparent)",
              }}
            />
          </BaseView>
        </BaseView>
      ))}
      {finishAt != null && (
        <BaseView
          jss={{
            pointerEvents: "none",
            position: "absolute",
            top: -4,
            bottom: -4,
            left: `calc(106px + (100% - 106px) * ${finishAt / 100})`,
            borderInlineStart: "1px dashed color-mix(in srgb, var(--highlight) 55%, transparent)",
            "@media (min-width: 520px)": {
              left: `calc(122px + (100% - 122px) * ${finishAt / 100})`,
            },
          }}
        />
      )}
    </BaseView>
  );
}

function PreloadWaterfall() {
  return (
    <Card padding="large" jss={{ marginBlock: 8 }}>
      <Column gap="large">
        <Column gap="small">
          <Row align="center" justify="space-between" wrap gap="xsmall">
            <Text size="small" bold color="secondary" ellipsis={false}>
              Typical SPA
            </Text>
            <Text size="small" color="secondary" ellipsis={false}>
              4 sequential round-trips
            </Text>
          </Row>
          <WaterfallRows rows={SPA_WATERFALL} />
        </Column>

        <Divider />

        <Column gap="small">
          <Row align="center" justify="space-between" wrap gap="xsmall">
            <Text size="small" bold color="primary" ellipsis={false}>
              gapp
            </Text>
            <Text size="small" bold ellipsis={false} jss={{ color: cssVar("--highlight-text") }}>
              Frame-0 auth + parallel binary preload
            </Text>
          </Row>
          <WaterfallRows rows={GAPP_WATERFALL} finishAt={52} />
        </Column>
      </Column>
    </Card>
  );
}

const LANG_ALIAS: Record<string, string> = {
  ts: "typescript",
  tsx: "tsx",
  js: "javascript",
  sh: "bash",
  shell: "bash",
  proto: "protobuf",
  dockerfile: "docker",
  rs: "rust",
  kt: "kotlin",
};

const LANG_LABEL: Record<string, string> = {
  ts: "TypeScript",
  tsx: "TSX",
  typescript: "TypeScript",
  go: "Go",
  rust: "Rust",
  rs: "Rust",
  swift: "Swift",
  kotlin: "Kotlin",
  kt: "Kotlin",
  protobuf: "Protobuf",
  proto: "Protobuf",
  bash: "Shell",
  sh: "Shell",
  json: "JSON",
  http: "HTTP",
  dockerfile: "Dockerfile",
  docker: "Dockerfile",
  text: "Text",
};

function slugify(text: string): string {
  return text
    .toLowerCase()
    .replace(/`/g, "")
    .replace(/[^a-z0-9]+/g, "-")
    .replace(/^-+|-+$/g, "");
}

export function CodeBlock({
  code,
  lang,
  filename,
}: {
  code: string;
  lang: string;
  filename?: string;
}) {
  const [copied, setCopied] = useState(false);
  const timerRef = useRef<number | undefined>(undefined);
  const key = lang.toLowerCase();
  const prismLang = LANG_ALIAS[key] ?? key;
  const label = filename ?? LANG_LABEL[key] ?? (lang || "Code");
  const highlighted = useMemo(() => {
    const grammar = prismLang ? Prism.languages[prismLang] : undefined;
    return grammar ? Prism.highlight(code, grammar, prismLang) : null;
  }, [code, prismLang]);

  useEffect(() => () => window.clearTimeout(timerRef.current), []);

  const handleCopy = () => {
    if (!code || typeof navigator === "undefined" || !navigator.clipboard) return;
    navigator.clipboard.writeText(code).then(() => {
      setCopied(true);
      window.clearTimeout(timerRef.current);
      timerRef.current = window.setTimeout(() => setCopied(false), 1500);
    });
  };

  return (
    <BaseView
      jss={{
        position: "relative",
        width: "100%",
        maxWidth: "100%",
        minWidth: 0,
        margin: `${cssVar("--spacing-m")} 0`,
        borderRadius: cssVar("--border-radius-l"),
        backgroundColor: cssVar("--overlay-background"),
        border: `1px solid ${cssVar("--divider")}`,
        overflow: "hidden",
      }}
    >
      {filename ? (
        <Row
          align="center"
          justify="space-between"
          jss={{
            padding: "6px 10px 6px 14px",
            borderBottom: `1px solid ${cssVar("--divider")}`,
            backgroundColor: "color-mix(in srgb, var(--primary-text) 2.5%, transparent)",
          }}
        >
          <Text size="small" color="secondary" mono>
            {label}
          </Text>
          <IconButton
            bare
            size="small"
            icon={copied ? "check" : "copy"}
            color={copied ? "primary" : "secondary"}
            aria-label={copied ? "Copied" : "Copy code"}
            onClick={handleCopy}
          />
        </Row>
      ) : (
        <BaseView jss={{ position: "absolute", top: 8, insetInlineEnd: 8 }}>
          <IconButton
            bare
            size="small"
            icon={copied ? "check" : "copy"}
            color={copied ? "primary" : "secondary"}
            aria-label={copied ? "Copied" : "Copy code"}
            onClick={handleCopy}
          />
        </BaseView>
      )}
      <pre
        tabIndex={-1}
        className={`gapp-code gapp-code-pre${filename ? "" : " gapp-code-bare"} language-${prismLang || "text"}`}
      >
        {highlighted != null ? (
          <code dangerouslySetInnerHTML={{ __html: highlighted }} />
        ) : (
          <code>{code}</code>
        )}
      </pre>
    </BaseView>
  );
}

function renderInline(text: string, mode: "body" | "heading" | "table" = "body"): React.ReactNode[] {
  const nodes: React.ReactNode[] = [];
  const tokenRe = /(`[^`]+`|\*\*[^*]+\*\*|\*[^*]+\*|\[[^\]]+\]\([^)]+\))/g;
  let last = 0;
  let match: RegExpExecArray | null;
  let key = 0;

  while ((match = tokenRe.exec(text)) !== null) {
    if (match.index > last) {
      nodes.push(text.slice(last, match.index));
    }
    const tok = match[0];
    if (tok.startsWith("`")) {
      nodes.push(
        <code
          key={key++}
          style={
            mode === "table"
              ? undefined
              : mode === "heading"
                ? {
                    fontFamily: '"JetBrains Mono", ui-monospace, SFMono-Regular, monospace',
                    fontSize: "0.9em",
                    fontWeight: "inherit",
                  }
                : {
                    fontFamily: '"JetBrains Mono", ui-monospace, SFMono-Regular, monospace',
                    fontSize: "0.875em",
                    backgroundColor: "color-mix(in srgb, var(--primary-text) 5.5%, transparent)",
                    border: "1px solid color-mix(in srgb, var(--primary-text) 9%, transparent)",
                    color: cssVar("--primary-text"),
                    borderRadius: cssVar("--border-radius-s"),
                    padding: "1px 5px",
                  }
          }
        >
          {tok.slice(1, -1)}
        </code>,
      );
    } else if (tok.startsWith("**")) {
      nodes.push(
        <strong key={key++} style={{ fontWeight: 600, color: cssVar("--primary-text") }}>
          {renderInline(tok.slice(2, -2), mode)}
        </strong>,
      );
    } else if (tok.startsWith("*")) {
      nodes.push(<em key={key++}>{renderInline(tok.slice(1, -1), mode)}</em>);
    } else if (tok.startsWith("[")) {
      const mid = tok.indexOf("](");
      const label = tok.slice(1, mid);
      const href = tok.slice(mid + 2, -1);
      const external =
        href.startsWith("http://") ||
        href.startsWith("https://") ||
        href === "/llms.txt";
      nodes.push(
        <BaseLink
          key={key++}
          bare
          color="primary"
          href={href}
          target={external ? "_blank" : undefined}
          rel={external ? "noreferrer" : undefined}
          jss={{ padding: 0, textDecoration: "underline", textUnderlineOffset: 3 }}
        >
          {label}
        </BaseLink>,
      );
    }
    last = match.index + tok.length;
  }
  if (last < text.length) {
    nodes.push(text.slice(last));
  }
  return nodes;
}

type TabGroupKind = "client" | "server";

type TabItem = {
  id: string;
  label: string;
  blocks: Block[];
};

type Block =
  | { type: "h1" | "h2" | "h3"; text: string }
  | { type: "code"; lang: string; code: string }
  | { type: "quote"; text: string }
  | { type: "ul" | "ol"; items: string[] }
  | { type: "table"; headers: string[]; rows: string[][] }
  | { type: "p"; text: string }
  | { type: "tabs"; group: TabGroupKind; items: TabItem[] };

const TAB_HEADINGS: Record<string, { group: TabGroupKind; id: string; label: string }> = {
  web: { group: "client", id: "web", label: "Web" },
  typescript: { group: "client", id: "web", label: "Web" },
  react: { group: "client", id: "web", label: "Web" },
  swift: { group: "client", id: "swift", label: "Swift" },
  kotlin: { group: "client", id: "kotlin", label: "Kotlin" },
  go: { group: "server", id: "go", label: "Go" },
  rust: { group: "server", id: "rust", label: "Rust" },
};

const TAB_PREF_EVENT = "gapp:docs-tab-pref";

function readTabPref(group: TabGroupKind): string | null {
  try {
    return window.localStorage.getItem(`gapp-docs-tab-${group}`);
  } catch {
    return null;
  }
}

function writeTabPref(group: TabGroupKind, id: string): void {
  try {
    window.localStorage.setItem(`gapp-docs-tab-${group}`, id);
  } catch {
    // ignore storage errors
  }
  window.dispatchEvent(new CustomEvent(TAB_PREF_EVENT, { detail: { group, id } }));
}

function useTabPreference(group: TabGroupKind, items: TabItem[]): [string, (id: string) => void] {
  const resolve = (pref: string | null) =>
    items.find((it) => it.id === pref)?.id ?? items[0]!.id;

  const [selected, setSelected] = useState<string>(() => resolve(readTabPref(group)));

  useEffect(() => {
    setSelected(resolve(readTabPref(group)));
    const handler = (ev: Event) => {
      const detail = (ev as CustomEvent<{ group: TabGroupKind; id: string }>).detail;
      if (detail?.group === group) {
        setSelected(resolve(detail.id));
      }
    };
    window.addEventListener(TAB_PREF_EVENT, handler);
    return () => window.removeEventListener(TAB_PREF_EVENT, handler);
  }, [group, items]);

  const select = (id: string) => {
    setSelected(id);
    writeTabPref(group, id);
  };
  return [selected, select];
}

function groupLanguageTabs(blocks: Block[]): Block[] {
  const out: Block[] = [];
  let i = 0;

  while (i < blocks.length) {
    const start = blocks[i]!;
    const startMeta = start.type === "h3" ? TAB_HEADINGS[start.text.trim().toLowerCase()] : undefined;
    if (!startMeta) {
      out.push(start);
      i++;
      continue;
    }

    const items: TabItem[] = [];
    let j = i;
    while (j < blocks.length) {
      const b = blocks[j]!;
      const meta = b.type === "h3" ? TAB_HEADINGS[b.text.trim().toLowerCase()] : undefined;
      if (!meta || meta.group !== startMeta.group) break;

      // Collect blocks belonging to this tab up through its code block (so shared notes after the last tab stay outside)
      let k = j + 1;
      const tabBlocks: Block[] = [];
      let sawCode = false;
      while (k < blocks.length) {
        const next = blocks[k]!;
        if (next.type === "h1" || next.type === "h2" || next.type === "h3") break;
        tabBlocks.push(next);
        k++;
        if (next.type === "code") {
          sawCode = true;
          break;
        }
      }
      if (!sawCode) break;
      items.push({ id: meta.id, label: meta.label, blocks: tabBlocks });
      j = k;
    }

    if (items.length >= 2) {
      out.push({ type: "tabs", group: startMeta.group, items });
      i = j;
    } else {
      out.push(start);
      i++;
    }
  }

  return out;
}

function parseBlocks(md: string): Block[] {
  const lines = md.split("\n");
  const blocks: Block[] = [];
  let i = 0;

  while (i < lines.length) {
    const line = lines[i]!;
    const trimmed = line.trim();
    if (!trimmed) {
      i++;
      continue;
    }

    if (trimmed.startsWith("```")) {
      const lang = trimmed.slice(3).trim();
      const buf: string[] = [];
      i++;
      while (i < lines.length && !lines[i]!.trim().startsWith("```")) {
        buf.push(lines[i]!);
        i++;
      }
      i++;
      blocks.push({ type: "code", lang, code: buf.join("\n") });
      continue;
    }

    if (trimmed.startsWith("> ")) {
      const q: string[] = [];
      while (i < lines.length && lines[i]!.trim().startsWith("> ")) {
        q.push(lines[i]!.trim().slice(2));
        i++;
      }
      blocks.push({ type: "quote", text: q.join(" ") });
      continue;
    }

    if (trimmed.startsWith("# ")) {
      blocks.push({ type: "h1", text: trimmed.slice(2).trim() });
      i++;
      continue;
    }
    if (trimmed.startsWith("## ")) {
      blocks.push({ type: "h2", text: trimmed.slice(3).trim() });
      i++;
      continue;
    }
    if (trimmed.startsWith("### ")) {
      blocks.push({ type: "h3", text: trimmed.slice(4).trim() });
      i++;
      continue;
    }

    if (
      trimmed.startsWith("|") &&
      i + 1 < lines.length &&
      /^\|[\s:-]+\|/.test(lines[i + 1]!.trim())
    ) {
      const splitRow = (r: string) =>
        r
          .trim()
          .replace(/^\|/, "")
          .replace(/\|$/, "")
          .split("|")
          .map((c) => c.trim());
      const headers = splitRow(trimmed);
      i += 2;
      const rows: string[][] = [];
      while (i < lines.length && lines[i]!.trim().startsWith("|")) {
        rows.push(splitRow(lines[i]!));
        i++;
      }
      blocks.push({ type: "table", headers, rows });
      continue;
    }

    if (/^[-*] /.test(trimmed)) {
      const items: string[] = [];
      while (i < lines.length && /^\s*[-*] /.test(lines[i]!)) {
        items.push(lines[i]!.trim().replace(/^[-*] /, ""));
        i++;
      }
      blocks.push({ type: "ul", items });
      continue;
    }

    if (/^\d+\. /.test(trimmed)) {
      const items: string[] = [];
      while (i < lines.length && /^\s*\d+\. /.test(lines[i]!)) {
        items.push(lines[i]!.trim().replace(/^\d+\. /, ""));
        i++;
      }
      blocks.push({ type: "ol", items });
      continue;
    }

    const para: string[] = [trimmed];
    i++;
    while (
      i < lines.length &&
      lines[i]!.trim() !== "" &&
      !lines[i]!.trim().startsWith("#") &&
      !lines[i]!.trim().startsWith("```") &&
      !lines[i]!.trim().startsWith("> ") &&
      !lines[i]!.trim().startsWith("|") &&
      !/^([-*]|\d+\.) /.test(lines[i]!.trim())
    ) {
      para.push(lines[i]!.trim());
      i++;
    }
    blocks.push({ type: "p", text: para.join(" ") });
  }

  return groupLanguageTabs(blocks);
}

function LanguageTabBlock({
  group,
  items,
  panelId,
  renderBlock,
}: {
  group: TabGroupKind;
  items: TabItem[];
  panelId: string;
  renderBlock: (block: Block, key: string) => React.ReactNode;
}) {
  const [activeId, setActiveId] = useTabPreference(group, items);
  const current = items.find((it) => it.id === activeId) ?? items[0]!;

  return (
    <Column gap="small" jss={{ width: "100%", minWidth: 0, marginTop: 6, marginBottom: 4 }}>
      <BaseView jss={{ maxWidth: "100%", overflowX: "auto" }}>
        <Tabs
          aria-controls={panelId}
          variant="segmented"
          tabs={items.map((it) => ({
            id: it.id,
            label: it.label,
            selected: it.id === current.id,
            onClick: () => setActiveId(it.id),
          }))}
        />
      </BaseView>
      <Column id={panelId} gap="small" jss={{ width: "100%", minWidth: 0 }}>
        {current.blocks.map((b, i) => renderBlock(b, `${panelId}-${current.id}-${i}`))}
      </Column>
    </Column>
  );
}

export function DocPageView({ page }: { page: DocPage }) {
  const blocks = useMemo(() => parseBlocks(page.markdown), [page.markdown]);

  // Only list headings that actually render outside folded language tab groups
  const visibleHeadings = useMemo(() => {
    const renderedIds = new Set<string>();
    for (const b of blocks) {
      if (b.type === "h2" || b.type === "h3") {
        renderedIds.add(slugify(b.text));
      }
    }
    return page.headings.filter((h) => renderedIds.has(h.id));
  }, [blocks, page.headings]);

  const renderBlock = (block: Block, key: string | number, idx?: number): React.ReactNode => {
    switch (block.type) {
      case "h1":
        return (
          <H1
            key={key}
            bold
            jss={{
              marginTop: 4,
              marginBottom: 4,
              letterSpacing: "-0.025em",
            }}
          >
            {renderInline(block.text, "heading")}
          </H1>
        );
      case "h2":
        return (
          <H2
            key={key}
            bold
            id={slugify(block.text)}
            jss={{
              marginTop: 32,
              marginBottom: 4,
              letterSpacing: "-0.015em",
              scrollMarginTop: 84,
            }}
          >
            {renderInline(block.text, "heading")}
          </H2>
        );
      case "h3":
        return (
          <H3
            key={key}
            bold
            id={slugify(block.text)}
            jss={{ marginTop: 22, marginBottom: 4, scrollMarginTop: 84 }}
          >
            {renderInline(block.text, "heading")}
          </H3>
        );
      case "code":
        return <CodeBlock key={key} code={block.code} lang={block.lang} />;
      case "tabs":
        return (
          <LanguageTabBlock
            key={key}
            group={block.group}
            items={block.items}
            panelId={`doc-tabs-${page.slug}-${key}`}
            renderBlock={(inner, innerKey) => renderBlock(inner, innerKey)}
          />
        );
      case "quote":
        return (
          <Notice key={key} tone="info">
            <Text size="small" ellipsis={false} jss={{ lineHeight: 1.6 }}>
              {renderInline(block.text)}
            </Text>
          </Notice>
        );
      case "ul":
        return (
          <ul
            key={key}
            style={{
              margin: "6px 0 12px",
              paddingLeft: 20,
              display: "flex",
              flexDirection: "column",
              gap: 10,
              color: cssVar("--secondary-text"),
            }}
          >
            {block.items.map((item, j) => (
              <Li key={j} jss={{ lineHeight: 1.65 }}>
                {renderInline(item)}
              </Li>
            ))}
          </ul>
        );
      case "ol":
        return (
          <ol
            key={key}
            style={{
              margin: "6px 0 12px",
              paddingLeft: 20,
              display: "flex",
              flexDirection: "column",
              gap: 10,
              color: cssVar("--secondary-text"),
            }}
          >
            {block.items.map((item, j) => (
              <Li key={j} jss={{ lineHeight: 1.65 }}>
                {renderInline(item)}
              </Li>
            ))}
          </ol>
        );
      case "table":
        return (
          <div key={key} className="gapp-table" style={{ width: "100%", maxWidth: "100%", minWidth: 0 }}>
            <Table>
              <thead>
                <tr>
                  {block.headers.map((h, j) => (
                    <th key={j}>{renderInline(h, "table")}</th>
                  ))}
                </tr>
              </thead>
              <tbody>
                {block.rows.map((row, r) => (
                  <tr key={r}>
                    {row.map((cell, c) => (
                      <td key={c} data-label={block.headers[c] ?? ""}>
                        {renderInline(cell, "table")}
                      </td>
                    ))}
                  </tr>
                ))}
              </tbody>
            </Table>
          </div>
        );
      case "p":
        return (
          <React.Fragment key={key}>
            <P jss={{ color: cssVar("--secondary-text"), lineHeight: 1.72, margin: 0 }}>
              {renderInline(block.text)}
            </P>
            {page.slug === "preloading" && idx === 1 && <PreloadWaterfall />}
          </React.Fragment>
        );
    }
  };

  return (
    <Row gap="xxlarge" align="flex-start" jss={{ width: "100%", paddingTop: 8 }}>
      <Column gap="medium" jss={{ flex: 1, minWidth: 0, maxWidth: 740 }}>
        <Row gap="small" align="center">
          <Badge size="small" tone="neutral">
            {page.section}
          </Badge>
        </Row>

        {blocks.map((block, idx) => renderBlock(block, idx, idx))}

        <Divider jss={{ marginTop: 32, marginBottom: 12 }} />

        <BaseView
          jss={{
            display: "grid",
            gridTemplateColumns: "1fr",
            gap: 12,
            width: "100%",
            "@media (min-width: 560px)": {
              gridTemplateColumns: "repeat(2, minmax(0, 1fr))",
            },
          }}
        >
          {page.prev ? (
            <CardLink href={`/docs/${page.prev.slug}`} padding="medium">
              <Column gap="xsmall">
                <Text size="small" color="secondary" ellipsis={false}>
                  ← Previous
                </Text>
                <Text bold ellipsis={false}>
                  {page.prev.title}
                </Text>
              </Column>
            </CardLink>
          ) : (
            <BaseView
              jss={{
                display: "none",
                "@media (min-width: 560px)": { display: "block" },
              }}
            />
          )}
          {page.next && (
            <CardLink href={`/docs/${page.next.slug}`} padding="medium">
              <Column gap="xsmall" align="flex-end" jss={{ textAlign: "right" }}>
                <Text size="small" color="secondary" ellipsis={false}>
                  Next →
                </Text>
                <Text bold ellipsis={false}>
                  {page.next.title}
                </Text>
              </Column>
            </CardLink>
          )}
        </BaseView>
      </Column>

      {visibleHeadings.length > 0 && <OnThisPage headings={visibleHeadings} slug={page.slug} />}
    </Row>
  );
}

function findScrollParent(el: HTMLElement | null): HTMLElement | null {
  let cur = el?.parentElement ?? null;
  while (cur && cur !== document.documentElement && cur !== document.body) {
    const oy = getComputedStyle(cur).overflowY;
    if (oy === "auto" || oy === "scroll") return cur;
    cur = cur.parentElement;
  }
  return null;
}

function OnThisPage({ headings, slug }: { headings: DocPage["headings"]; slug: string }) {
  const asideRef = useRef<HTMLElement | null>(null);
  const [activeId, setActiveId] = useState<string>(headings[0]?.id ?? "");

  useEffect(() => {
    setActiveId(headings[0]?.id ?? "");
    const scrollEl = findScrollParent(asideRef.current);
    const target: EventTarget = scrollEl ?? window;

    let raf = 0;
    const update = () => {
      raf = 0;
      const rootRect = scrollEl ? scrollEl.getBoundingClientRect() : null;
      const rootTop = rootRect ? rootRect.top : 0;
      const threshold = Math.min(220, Math.round((rootRect ? rootRect.height : window.innerHeight) * 0.3));
      const atBottom = scrollEl
        ? scrollEl.scrollTop > 0 &&
          scrollEl.scrollTop + scrollEl.clientHeight >= scrollEl.scrollHeight - 24
        : window.scrollY > 0 &&
          window.scrollY + window.innerHeight >= document.documentElement.scrollHeight - 24;

      if (atBottom && headings.length > 0) {
        setActiveId(headings[headings.length - 1]!.id);
        return;
      }

      let current = headings[0]?.id ?? "";
      for (const h of headings) {
        const el = document.getElementById(h.id);
        if (!el) continue;
        if (el.getBoundingClientRect().top - rootTop <= threshold) {
          current = h.id;
        } else {
          break;
        }
      }
      setActiveId(current);
    };

    const onScroll = () => {
      if (!raf) raf = window.requestAnimationFrame(update);
    };

    update();
    target.addEventListener("scroll", onScroll, { passive: true });
    window.addEventListener("resize", onScroll, { passive: true });
    return () => {
      if (raf) window.cancelAnimationFrame(raf);
      target.removeEventListener("scroll", onScroll);
      window.removeEventListener("resize", onScroll);
    };
  }, [slug, headings]);

  return (
    <BaseView
      tag="aside"
      ref={asideRef as React.Ref<HTMLDivElement>}
      aria-label="On this page"
      jss={{
        width: 210,
        flexShrink: 0,
        position: "sticky",
        top: 84,
        borderInlineStart: `1px solid ${cssVar("--divider")}`,
        display: "none",
        "@media (min-width: 1080px)": {
          display: "block",
        },
      }}
    >
      <Column gap="xsmall">
        <Text
          size="small"
          bold
          color="primary"
          ellipsis={false}
          jss={{ paddingInlineStart: 16, marginBottom: 4 }}
        >
          On this page
        </Text>
        {headings.map((h) => {
          const active = h.id === activeId;
          return (
            <a
              key={h.id}
              href={`#${h.id}`}
              aria-current={active ? "location" : undefined}
              onClick={(e) => {
                const el = document.getElementById(h.id);
                if (!el) return;
                e.preventDefault();
                el.scrollIntoView({ behavior: "smooth", block: "start" });
                window.history.replaceState(window.history.state, "", `#${h.id}`);
                setActiveId(h.id);
              }}
              style={{
                display: "block",
                marginInlineStart: -1,
                borderInlineStart: active
                  ? `2px solid ${cssVar("--highlight")}`
                  : "2px solid transparent",
                paddingInlineStart: h.level === 3 ? 27 : 15,
                paddingBlock: 3,
                color: active ? cssVar("--highlight-text") : cssVar("--secondary-text"),
                fontWeight: active ? 600 : 400,
                fontSize: cssVar("--font-small"),
                lineHeight: 1.45,
                textDecoration: "none",
                transition: "color 120ms ease, border-color 120ms ease",
              }}
            >
              {h.text}
            </a>
          );
        })}
      </Column>
    </BaseView>
  );
}
