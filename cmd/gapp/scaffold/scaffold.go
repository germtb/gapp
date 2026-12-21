package scaffold

import (
	"embed"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"text/template"
	"unicode"
)

//go:embed all:templates
var templateFS embed.FS

type Framework string

const (
	FrameworkReact   Framework = "react"
	FrameworkVanilla Framework = "vanilla"
)

type ProjectConfig struct {
	Name           string
	Module         string
	Framework      Framework
	GappClientPath string // absolute path to @gapp/client (dev checkouts only)
	GappReactPath  string // absolute path to @gapp/react (dev checkouts only)
	GappServerPath string // absolute path to gapp Go module (dev checkouts only)
}

type templateFile struct {
	src string
	dst string
}

var sharedFiles = []templateFile{
	{"proto/service.proto", "proto/service.proto"},
	{"server/go.mod.tmpl", "server/go.mod"},
	{"server/main.go.tmpl", "server/main.go"},
	{"client/src/rpc.ts.tmpl", "client/src/rpc.ts"},
	{"client/src/rpcTypes.ts.tmpl", "client/src/rpcTypes.ts"},
	{"client/src/stores/ItemStore.ts.tmpl", "client/src/stores/ItemStore.ts"},
	{"Dockerfile.tmpl", "Dockerfile"},
}

var reactFiles = []templateFile{
	{"client/package.json.tmpl", "client/package.json"},
	{"client/tsconfig.json.tmpl", "client/tsconfig.json"},
	{"client/vite.config.ts.tmpl", "client/vite.config.ts"},
	{"client/index.html.tmpl", "client/index.html"},
	{"client/src/main.tsx.tmpl", "client/src/main.tsx"},
	{"client/src/routes/HomeRoute.tsx.tmpl", "client/src/routes/HomeRoute.tsx"},
}

var vanillaFiles = []templateFile{
	{"client/package.json.tmpl", "client/package.json"},
	{"client/tsconfig.json.tmpl", "client/tsconfig.json"},
	{"client/vite.config.ts.tmpl", "client/vite.config.ts"},
	{"client/index.html.tmpl", "client/index.html"},
	{"client/src/main.ts.tmpl", "client/src/main.ts"},
	{"client/src/routes/HomeRoute.ts.tmpl", "client/src/routes/HomeRoute.ts"},
}

func filesForFramework(fw Framework) []struct {
	prefix string
	files  []templateFile
} {
	fwFiles := reactFiles
	fwPrefix := "react"
	if fw == FrameworkVanilla {
		fwFiles = vanillaFiles
		fwPrefix = "vanilla"
	}
	return []struct {
		prefix string
		files  []templateFile
	}{
		{"shared", sharedFiles},
		{fwPrefix, fwFiles},
	}
}

// Generate creates a new gapp project in dir and returns the created relative file paths.
func Generate(config ProjectConfig, dir string) ([]string, error) {
	if config.Framework == "" {
		config.Framework = FrameworkReact
	}

	for _, d := range []string{
		dir,
		filepath.Join(dir, "server", "generated"),
		filepath.Join(dir, "client", "src", "generated"),
	} {
		if err := os.MkdirAll(d, 0755); err != nil {
			return nil, fmt.Errorf("creating directory %s: %w", d, err)
		}
	}

	var created []string
	for _, group := range filesForFramework(config.Framework) {
		for _, f := range group.files {
			outPath := filepath.Join(dir, f.dst)
			if err := os.MkdirAll(filepath.Dir(outPath), 0755); err != nil {
				return nil, fmt.Errorf("creating directory for %s: %w", f.dst, err)
			}

			content, err := templateFS.ReadFile("templates/" + group.prefix + "/" + f.src)
			if err != nil {
				return nil, fmt.Errorf("reading template %s/%s: %w", group.prefix, f.src, err)
			}

			rendered, err := renderTemplate(f.src, string(content), config)
			if err != nil {
				return nil, fmt.Errorf("rendering template %s: %w", f.src, err)
			}

			if err := os.WriteFile(outPath, []byte(rendered), 0644); err != nil {
				return nil, fmt.Errorf("writing %s: %w", f.dst, err)
			}
			created = append(created, f.dst)
		}
	}
	return created, nil
}

// ProtoPackage returns the project name sanitized into a valid protobuf package identifier.
func (c ProjectConfig) ProtoPackage() string {
	var b strings.Builder
	for i, r := range c.Name {
		if unicode.IsLetter(r) || r == '_' || (i > 0 && unicode.IsDigit(r)) {
			b.WriteRune(unicode.ToLower(r))
		} else {
			b.WriteByte('_')
		}
	}
	out := b.String()
	if out == "" {
		return "app"
	}
	return out
}

func renderTemplate(name, content string, data ProjectConfig) (string, error) {
	tmpl, err := template.New(name).Delims("<<", ">>").Parse(content)
	if err != nil {
		return "", err
	}
	var buf strings.Builder
	if err := tmpl.Execute(&buf, data); err != nil {
		return "", err
	}
	return buf.String(), nil
}
