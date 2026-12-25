import Prism from "prismjs";
import "prismjs/components/prism-bash";
import "prismjs/components/prism-docker";
import "prismjs/components/prism-go";
import "prismjs/components/prism-http";
import "prismjs/components/prism-json";
import "prismjs/components/prism-jsx";
import "prismjs/components/prism-protobuf";
import "prismjs/components/prism-rust";
import "prismjs/components/prism-swift";
import "prismjs/components/prism-tsx";
import "prismjs/components/prism-typescript";
import React, { useEffect, useRef, useState } from "react";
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
  P,
  Row,
  Table,
  Text,
  cssVar,
} from "aidos-ui";
import type { DocPage } from "../generated/docs";

const LANG_ALIAS: Record<string, string> = {
  ts: "typescript",
  tsx: "tsx",
  js: "javascript",
  sh: "bash",
  shell: "bash",
  proto: "protobuf",
  dockerfile: "docker",
  rs: "rust",
};

function slugify(text: string): string {
  return text
    .toLowerCase()
    .replace(/`/g, "")
    .replace(/[^a-z0-9]+/g, "-")
    .replace(/^-+|-+$/g, "");
}

export function CodeBlock({ code, lang }: { code: string; lang: string }) {
  const [copied, setCopied] = useState(false);
  const timerRef = useRef<number | undefined>(undefined);
  const prismLang = LANG_ALIAS[lang.toLowerCase()] ?? lang.toLowerCase();
  const grammar = prismLang ? Prism.languages[prismLang] : undefined;
  const highlighted = grammar ? Prism.highlight(code, grammar, prismLang) : null;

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
        margin: `${cssVar("--spacing-l")} 0`,
        borderRadius: cssVar("--border-radius-l"),
        backgroundColor: cssVar("--overlay-background"),
        border: `1px solid ${cssVar("--divider")}`,
        overflow: "hidden",
      }}
    >
      <pre
        tabIndex={-1}
        className={`gapp-code language-${prismLang || "text"}`}
        style={{
          margin: 0,
          padding: "14px 44px 14px 18px",
          overflowX: "auto",
          fontSize: 13,
          lineHeight: 1.65,
          color: cssVar("--primary-text"),
          tabSize: 2,
          outline: "none",
        }}
      >
        {highlighted != null ? (
          <code dangerouslySetInnerHTML={{ __html: highlighted }} />
        ) : (
          <code>{code}</code>
        )}
      </pre>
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
    </BaseView>
  );
}

function renderInline(text: string): React.ReactNode[] {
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
          style={{
            fontFamily: '"JetBrains Mono", ui-monospace, SFMono-Regular, monospace',
            fontSize: "0.88em",
            backgroundColor: cssVar("--secondary-background"),
            color: cssVar("--primary-text"),
            borderRadius: cssVar("--border-radius-s"),
            padding: "2px 6px",
          }}
        >
          {tok.slice(1, -1)}
        </code>,
      );
    } else if (tok.startsWith("**")) {
      nodes.push(
        <strong key={key++} style={{ fontWeight: 600, color: cssVar("--primary-text") }}>
          {renderInline(tok.slice(2, -2))}
        </strong>,
      );
    } else if (tok.startsWith("*")) {
      nodes.push(<em key={key++}>{renderInline(tok.slice(1, -1))}</em>);
    } else if (tok.startsWith("[")) {
      const mid = tok.indexOf("](");
      const label = tok.slice(1, mid);
      const href = tok.slice(mid + 2, -1);
      const external = href.startsWith("http://") || href.startsWith("https://");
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

type Block =
  | { type: "h1" | "h2" | "h3"; text: string }
  | { type: "code"; lang: string; code: string }
  | { type: "ul" | "ol"; items: string[] }
  | { type: "table"; headers: string[]; rows: string[][] }
  | { type: "p"; text: string };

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

    if (trimmed.startsWith("|") && i + 1 < lines.length && /^\|[\s:-]+\|/.test(lines[i + 1]!.trim())) {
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
      !lines[i]!.trim().startsWith("|") &&
      !/^([-*]|\d+\.) /.test(lines[i]!.trim())
    ) {
      para.push(lines[i]!.trim());
      i++;
    }
    blocks.push({ type: "p", text: para.join(" ") });
  }

  return blocks;
}

export function DocPageView({ page }: { page: DocPage }) {
  const blocks = parseBlocks(page.markdown);

  return (
    <Row gap="xlarge" align="flex-start" jss={{ width: "100%" }}>
      <Column gap="medium" jss={{ flex: 1, minWidth: 0, maxWidth: 780 }}>
        <Row gap="small" align="center">
          <Badge size="small">{page.section}</Badge>
        </Row>

        {blocks.map((block, idx) => {
          switch (block.type) {
            case "h1":
              return (
                <H1 key={idx} jss={{ marginTop: 4, marginBottom: 4 }}>
                  {renderInline(block.text)}
                </H1>
              );
            case "h2":
              return (
                <H2
                  key={idx}
                  id={slugify(block.text)}
                  jss={{ marginTop: 28, marginBottom: 6 }}
                >
                  {renderInline(block.text)}
                </H2>
              );
            case "h3":
              return (
                <H3
                  key={idx}
                  id={slugify(block.text)}
                  jss={{ marginTop: 20, marginBottom: 4 }}
                >
                  {renderInline(block.text)}
                </H3>
              );
            case "code":
              return <CodeBlock key={idx} code={block.code} lang={block.lang} />;
            case "ul":
              return (
                <ul
                  key={idx}
                  style={{
                    margin: "8px 0 12px",
                    paddingLeft: 22,
                    display: "flex",
                    flexDirection: "column",
                    gap: 6,
                  }}
                >
                  {block.items.map((item, j) => (
                    <Li key={j}>{renderInline(item)}</Li>
                  ))}
                </ul>
              );
            case "ol":
              return (
                <ol
                  key={idx}
                  style={{
                    margin: "8px 0 12px",
                    paddingLeft: 22,
                    display: "flex",
                    flexDirection: "column",
                    gap: 6,
                  }}
                >
                  {block.items.map((item, j) => (
                    <Li key={j}>{renderInline(item)}</Li>
                  ))}
                </ol>
              );
            case "table":
              return (
                <Table key={idx}>
                  <thead>
                    <tr>
                      {block.headers.map((h, j) => (
                        <th key={j}>{renderInline(h)}</th>
                      ))}
                    </tr>
                  </thead>
                  <tbody>
                    {block.rows.map((row, r) => (
                      <tr key={r}>
                        {row.map((cell, c) => (
                          <td key={c}>{renderInline(cell)}</td>
                        ))}
                      </tr>
                    ))}
                  </tbody>
                </Table>
              );
            case "p":
              return (
                <P key={idx} jss={{ color: cssVar("--secondary-text"), lineHeight: 1.7 }}>
                  {renderInline(block.text)}
                </P>
              );
          }
        })}

        <Divider jss={{ marginTop: 28, marginBottom: 12 }} />

        <Row justify="space-between" gap="medium" jss={{ width: "100%", flexWrap: "wrap" }}>
          {page.prev ? (
            <BaseLink bare color="secondary" href={`/docs/${page.prev.slug}`} jss={{ padding: 0 }}>
              <Card padding="medium" jss={{ minWidth: 200 }}>
                <Column gap="xsmall">
                  <Text size="small" color="secondary">
                    ← Previous
                  </Text>
                  <Text bold>{page.prev.title}</Text>
                </Column>
              </Card>
            </BaseLink>
          ) : (
            <span />
          )}
          {page.next && (
            <BaseLink bare color="secondary" href={`/docs/${page.next.slug}`} jss={{ padding: 0 }}>
              <Card padding="medium" jss={{ minWidth: 200, textAlign: "right" }}>
                <Column gap="xsmall" align="flex-end">
                  <Text size="small" color="secondary">
                    Next →
                  </Text>
                  <Text bold>{page.next.title}</Text>
                </Column>
              </Card>
            </BaseLink>
          )}
        </Row>
      </Column>

      {page.headings.length > 0 && (
        <BaseView
          tag="aside"
          aria-label="On this page"
          jss={{
            width: 210,
            flexShrink: 0,
            position: "sticky",
            top: 72,
            display: "none",
            "@media (min-width: 1080px)": {
              display: "block",
            },
          }}
        >
          <Column gap="small">
            <Text size="small" bold color="secondary">
              On this page
            </Text>
            {page.headings.map((h) => (
              <BaseLink
                key={h.id}
                bare
                color="secondary"
                href={`#${h.id}`}
                jss={{
                  padding: "3px 0",
                  paddingLeft: h.level === 3 ? 12 : 0,
                  fontSize: 13,
                  lineHeight: 1.4,
                  textDecoration: "none",
                }}
              >
                {h.text}
              </BaseLink>
            ))}
          </Column>
        </BaseView>
      )}
    </Row>
  );
}
