package main

import (
	"context"
	"embed"
	"encoding/json"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"

	"github.com/germtb/gapp"
	pb "github.com/germtb/gapp/docs/server/generated"
)

//go:embed content/*.md
var contentFS embed.FS

type docEntry struct {
	page      *pb.DocPage
	summary   *pb.DocSummary
	plainText string
}

type docsService struct {
	list   *pb.DocList
	bySlug map[string]*docEntry
	order  []*docEntry
}

func loadDocs() *docsService {
	names, err := fs.Glob(contentFS, "content/*.md")
	if err != nil {
		panic(err)
	}
	sort.Strings(names)

	svc := &docsService{
		list:   &pb.DocList{},
		bySlug: make(map[string]*docEntry, len(names)),
	}

	for _, name := range names {
		raw, err := contentFS.ReadFile(name)
		if err != nil {
			panic(err)
		}
		meta, body := parseFrontmatter(string(raw))
		slug := meta["slug"]
		if slug == "" {
			continue
		}
		summary := &pb.DocSummary{
			Slug:        slug,
			Title:       meta["title"],
			Section:     meta["section"],
			Description: meta["description"],
		}
		page := &pb.DocPage{
			Slug:        slug,
			Title:       summary.Title,
			Section:     summary.Section,
			Description: summary.Description,
			Markdown:    body,
			Headings:    extractHeadings(body),
		}
		entry := &docEntry{
			page:      page,
			summary:   summary,
			plainText: strings.ToLower(summary.Title + " " + summary.Section + " " + summary.Description + "\n" + body),
		}
		svc.order = append(svc.order, entry)
		svc.bySlug[slug] = entry
		svc.list.Docs = append(svc.list.Docs, summary)
	}

	for i, entry := range svc.order {
		if i > 0 {
			entry.page.Prev = svc.order[i-1].summary
		}
		if i+1 < len(svc.order) {
			entry.page.Next = svc.order[i+1].summary
		}
	}
	return svc
}

func parseFrontmatter(raw string) (map[string]string, string) {
	meta := make(map[string]string)
	if !strings.HasPrefix(raw, "---\n") {
		return meta, strings.TrimSpace(raw)
	}
	rest := raw[4:]
	end := strings.Index(rest, "\n---\n")
	if end == -1 {
		return meta, strings.TrimSpace(raw)
	}
	for _, line := range strings.Split(rest[:end], "\n") {
		if k, v, ok := strings.Cut(line, ":"); ok {
			meta[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	return meta, strings.TrimSpace(rest[end+5:])
}

func slugifyHeading(s string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			prevDash = false
		} else if !prevDash && b.Len() > 0 {
			b.WriteByte('-')
			prevDash = true
		}
	}
	return strings.TrimRight(b.String(), "-")
}

func extractHeadings(md string) []*pb.Heading {
	var out []*pb.Heading
	inFence := false
	for _, line := range strings.Split(md, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		if strings.HasPrefix(trimmed, "## ") {
			text := strings.TrimSpace(strings.TrimPrefix(trimmed, "## "))
			out = append(out, &pb.Heading{Id: slugifyHeading(text), Text: strings.ReplaceAll(text, "`", ""), Level: 2})
		} else if strings.HasPrefix(trimmed, "### ") {
			text := strings.TrimSpace(strings.TrimPrefix(trimmed, "### "))
			out = append(out, &pb.Heading{Id: slugifyHeading(text), Text: strings.ReplaceAll(text, "`", ""), Level: 3})
		}
	}
	return out
}

func (s *docsService) ListDocs(_ context.Context, _ *pb.Empty) (*pb.DocList, error) {
	return s.list, nil
}

func (s *docsService) GetDoc(_ context.Context, req *pb.GetDocRequest) (*pb.DocPage, error) {
	entry, ok := s.bySlug[strings.TrimSpace(req.GetSlug())]
	if !ok {
		return nil, gapp.ErrNotFound("documentation page not found")
	}
	return entry.page, nil
}

func (s *docsService) SearchDocs(_ context.Context, req *pb.SearchRequest) (*pb.SearchResponse, error) {
	q := strings.ToLower(strings.TrimSpace(req.GetQuery()))
	if q == "" {
		hits := make([]*pb.SearchHit, 0, len(s.order))
		for _, e := range s.order {
			hits = append(hits, &pb.SearchHit{
				Slug:    e.summary.Slug,
				Title:   e.summary.Title,
				Section: e.summary.Section,
				Snippet: e.summary.Description,
			})
		}
		return &pb.SearchResponse{Hits: hits}, nil
	}

	type scored struct {
		hit   *pb.SearchHit
		score int
	}
	var results []scored
	for _, e := range s.order {
		score := 0
		titleLower := strings.ToLower(e.summary.Title)
		secLower := strings.ToLower(e.summary.Section)
		if strings.Contains(titleLower, q) {
			score += 10
		}
		if strings.Contains(secLower, q) {
			score += 4
		}
		idx := strings.Index(e.plainText, q)
		if idx != -1 {
			score += 2
		}
		if score == 0 {
			continue
		}
		snippet := e.summary.Description
		if idx != -1 && !strings.Contains(titleLower, q) {
			bodyLower := strings.ToLower(e.page.Markdown)
			if bIdx := strings.Index(bodyLower, q); bIdx != -1 {
				start := max(0, bIdx-40)
				end := min(len(e.page.Markdown), bIdx+len(q)+80)
				rawSnip := e.page.Markdown[start:end]
				replacer := strings.NewReplacer("\n", " ", "`", "", "**", "", "## ", "", "### ", "", "# ", "", "> ", "")
				snippet = strings.TrimSpace(replacer.Replace(rawSnip))
				for strings.Contains(snippet, "  ") {
					snippet = strings.ReplaceAll(snippet, "  ", " ")
				}
				if start > 0 {
					snippet = "…" + snippet
				}
				if end < len(e.page.Markdown) {
					snippet += "…"
				}
			}
		}
		results = append(results, scored{
			hit: &pb.SearchHit{
				Slug:    e.summary.Slug,
				Title:   e.summary.Title,
				Section: e.summary.Section,
				Snippet: snippet,
			},
			score: score,
		})
	}
	sort.SliceStable(results, func(i, j int) bool { return results[i].score > results[j].score })
	hits := make([]*pb.SearchHit, 0, len(results))
	for _, r := range results {
		hits = append(hits, r.hit)
	}
	return &pb.SearchResponse{Hits: hits}, nil
}

func main() {
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	baseURL := strings.TrimRight(os.Getenv("BASE_URL"), "/")
	publicDir := os.Getenv("PUBLIC_DIR")
	if publicDir == "" {
		if _, err := os.Stat("public"); err == nil {
			publicDir = "public"
		} else {
			publicDir = "/public"
		}
	}

	svc := loadDocs()
	d := gapp.NewDispatcher()
	d.Observe(func(_ context.Context, ev gapp.RpcEvent) {
		slog.Info("rpc", "method", ev.Method, "source", ev.Source.String(), "status", ev.Status, "ms", ev.Duration.Milliseconds())
	})
	pb.RegisterDocs(d, svc)

	preload := gapp.NewPreloadEngine(gapp.PreloadEngineConfig{
		Routes:     pb.RoutePreloads,
		GlobalRpcs: pb.GlobalPreloads,
		Dispatcher: d,
		PublicDir:  publicDir,
		HtmlPath:   filepath.Join(publicDir, "index.html"),
		HeadFunc: func(_ *http.Request, pattern string, params map[string]string) gapp.PageMeta {
			if pattern == "/docs/:slug" {
				if e, ok := svc.bySlug[params["slug"]]; ok {
					meta := gapp.PageMeta{
						Title:       e.summary.Title + " — gapp",
						Description: e.summary.Description,
					}
					if baseURL != "" {
						meta.Canonical = baseURL + "/docs/" + e.summary.Slug
					}
					return meta
				}
				return gapp.PageMeta{Title: "Not Found — gapp"}
			}
			meta := gapp.PageMeta{
				Title:       "gapp — Unified App Framework",
				Description: "Native UI on every platform. One protobuf core underneath — one gapp server, web app, and native mobile & desktop clients.",
				OGImage:     baseURL + "/og-image.png",
			}
			if baseURL != "" {
				meta.Canonical = baseURL + "/"
			}
			return meta
		},
	})

	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
	})
	mux.HandleFunc("/llms.txt", func(w http.ResponseWriter, _ *http.Request) {
		var b strings.Builder
		b.WriteString("# gapp Documentation\n\n")
		b.WriteString("> Unified app framework: native UI on every platform, one protobuf core underneath (open HTTP + Protobuf wire spec with first-party server and client SDKs).\n\n")
		for _, e := range svc.order {
			b.WriteString("## " + e.summary.Section + ": " + e.summary.Title + " (/docs/" + e.summary.Slug + ")\n\n")
			b.WriteString(e.page.Markdown + "\n\n---\n\n")
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte(b.String()))
	})
	mux.Handle("/assets/", http.StripPrefix("/assets/", gapp.StaticAssets(filepath.Join(publicDir, "assets"))))
	mux.Handle("/rpc/", d)
	mux.HandleFunc("/__preload", preload.HandlePreloadEndpoint)
	mux.HandleFunc("/", preload.ServeHTML)

	slog.Info("gapp docs listening", "url", "http://localhost:"+port, "docs", len(svc.order))
	if err := gapp.ListenAndServe(":"+port, gapp.Compress(mux)); err != nil {
		slog.Error("server exited", "error", err)
		os.Exit(1)
	}
}
