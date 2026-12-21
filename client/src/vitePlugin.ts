import type { Plugin, ViteDevServer, Connect } from "vite";

export function gappPreloadPlugin(options?: {
  serverUrl?: string;
  preloadPath?: string;
}): Plugin {
  const serverUrl =
    options?.serverUrl ?? process.env.GAPP_SERVER_URL ?? "http://localhost:8080";
  const preloadPath = options?.preloadPath ?? "/__preload";

  return {
    name: "gapp-preload",
    apply: "serve",

    configureServer(server: ViteDevServer) {
      server.httpServer?.once("listening", () => {
        console.log(
          "[gapp-preload] Plugin active, proxying binary preloads to",
          serverUrl,
        );
      });

      // Proxy binary /__preload requests directly to the Go server
      server.middlewares.use(
        async (req: Connect.IncomingMessage, res, next) => {
          if (!req.url || !req.url.startsWith(preloadPath)) {
            next();
            return;
          }
          try {
            const upstream = await fetch(`${serverUrl}${req.url}`, {
              headers: req.headers.cookie
                ? { Cookie: req.headers.cookie }
                : {},
              signal: AbortSignal.timeout(2000),
            });
            res.statusCode = upstream.status;
            res.setHeader(
              "Content-Type",
              upstream.headers.get("Content-Type") ?? "application/x-protobuf",
            );
            res.setHeader("Cache-Control", "no-store");
            const buf = Buffer.from(await upstream.arrayBuffer());
            res.end(buf);
          } catch {
            res.statusCode = 200;
            res.setHeader("Content-Type", "application/x-protobuf");
            res.end();
          }
        },
      );
    },

    transformIndexHtml: {
      order: "pre",
      handler(html) {
        const script = `<script>window.__PRELOAD__=fetch(${JSON.stringify(preloadPath)}+"?path="+encodeURIComponent(location.pathname+location.search),{credentials:"same-origin"}).then(function(r){return r.ok?r.arrayBuffer():null});</script>`;
        return html.replace("</head>", `${script}</head>`);
      },
    },
  };
}
