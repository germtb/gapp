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

type ClientKind string

const (
	ClientReact   ClientKind = "react"
	ClientVanilla ClientKind = "vanilla"
	ClientIOS     ClientKind = "ios"
	ClientKotlin  ClientKind = "kotlin"
)

type ServerLang string

const (
	ServerGo   ServerLang = "go"
	ServerRust ServerLang = "rust"
)

// ClientSpec identifies one client to scaffold (reused by both `gapp init` and `gapp add client`).
type ClientSpec struct {
	Kind ClientKind
	Name string // key in gapp.json "clients" (defaults: "web" for react/vanilla, "ios" for ios)
	Dir  string // relative directory (defaults: "client" for web, "ios" for ios, or Name for custom names)
}

// ClientMeta describes the gapp.json entry produced by AddClient.
type ClientMeta struct {
	Name       string
	Lang       string // "ts" | "swift"
	Dir        string
	Out        string // explicit out path when non-default (e.g. SwiftPM Sources/App/Generated)
	NeedsNpm   bool
	NeedsSwift bool
}

type ProjectConfig struct {
	Name            string
	Module          string
	Server          ServerLang
	Clients         []ClientSpec
	WithStarterDemo bool   // true when proto/service.proto defines AppService
	GappClientPath  string // absolute path to @gapp/client (dev checkouts only)
	GappReactPath   string // absolute path to @gapp/react (dev checkouts only)
	GappServerPath  string // absolute path to gapp Go module (dev checkouts only)
	GappRustPath    string // absolute path to gapp Rust crate (dev checkouts only)
	GappSwiftPath   string // absolute path to gapp SwiftPM root (dev checkouts only)
	GappKotlinPath  string // absolute path to gapp Kotlin/Gradle dir (dev checkouts only)
}

// NormalizeClientSpec validates kind and fills default Name and Dir.
func NormalizeClientSpec(spec ClientSpec) (ClientSpec, error) {
	switch spec.Kind {
	case ClientReact, ClientVanilla:
		if spec.Name == "" {
			spec.Name = "web"
		}
		if spec.Dir == "" {
			if spec.Name == "web" {
				spec.Dir = "client"
			} else {
				spec.Dir = spec.Name
			}
		}
	case ClientIOS:
		if spec.Name == "" {
			spec.Name = "ios"
		}
		if spec.Dir == "" {
			spec.Dir = spec.Name
		}
	case ClientKotlin:
		if spec.Name == "" {
			spec.Name = "kotlin"
		}
		if spec.Dir == "" {
			spec.Dir = spec.Name
		}
	default:
		return ClientSpec{}, fmt.Errorf("unknown client kind %q (supported: react, vanilla, ios, kotlin)", spec.Kind)
	}
	return spec, nil
}

// ParseClientList parses comma-separated client kinds (e.g. "react,ios").
func ParseClientList(raw string) ([]ClientSpec, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var out []ClientSpec
	seenNames := make(map[string]bool)
	for _, part := range strings.Split(raw, ",") {
		p := strings.TrimSpace(part)
		if p == "" {
			continue
		}
		spec, err := NormalizeClientSpec(ClientSpec{Kind: ClientKind(p)})
		if err != nil {
			return nil, err
		}
		if seenNames[spec.Name] {
			return nil, fmt.Errorf("duplicate client target %q in --clients %q", spec.Name, raw)
		}
		seenNames[spec.Name] = true
		out = append(out, spec)
	}
	return out, nil
}

type templateFile struct {
	src string
	dst string
}

var goServerFiles = []templateFile{
	{"server/go.mod.tmpl", "server/go.mod"},
	{"server/main.go.tmpl", "server/main.go"},
	{"Dockerfile.tmpl", "Dockerfile"},
}

var rustServerFiles = []templateFile{
	{"server/Cargo.toml.tmpl", "server/Cargo.toml"},
	{"server/build.rs.tmpl", "server/build.rs"},
	{"server/src/main.rs.tmpl", "server/src/main.rs"},
	{"Dockerfile.tmpl", "Dockerfile"},
}

var webCommonFiles = []templateFile{
	{"client/src/client.ts.tmpl", "src/client.ts"},
}

var webStarterOnlyFiles = []templateFile{
	{"client/src/stores/ItemStore.ts.tmpl", "src/stores/ItemStore.ts"},
}

var reactClientFiles = []templateFile{
	{"client/package.json.tmpl", "package.json"},
	{"client/tsconfig.json.tmpl", "tsconfig.json"},
	{"client/vite.config.ts.tmpl", "vite.config.ts"},
	{"client/index.html.tmpl", "index.html"},
	{"client/src/main.tsx.tmpl", "src/main.tsx"},
	{"client/src/routes/HomeRoute.tsx.tmpl", "src/routes/HomeRoute.tsx"},
}

var vanillaClientFiles = []templateFile{
	{"client/package.json.tmpl", "package.json"},
	{"client/tsconfig.json.tmpl", "tsconfig.json"},
	{"client/vite.config.ts.tmpl", "vite.config.ts"},
	{"client/index.html.tmpl", "index.html"},
	{"client/src/main.ts.tmpl", "src/main.ts"},
	{"client/src/routes/HomeRoute.ts.tmpl", "src/routes/HomeRoute.ts"},
}

var iosClientFiles = []templateFile{
	{"Package.swift.tmpl", "Package.swift"},
	{"Sources/App/App.swift.tmpl", "Sources/App/App.swift"},
	{"Sources/App/AppModel.swift.tmpl", "Sources/App/AppModel.swift"},
	{"Sources/App/ContentView.swift.tmpl", "Sources/App/ContentView.swift"},
}

var kotlinClientFiles = []templateFile{
	{"settings.gradle.kts.tmpl", "settings.gradle.kts"},
	{"build.gradle.kts.tmpl", "build.gradle.kts"},
	{"src/main/kotlin/App.kt.tmpl", "src/main/kotlin/App.kt"},
}

// GenerateServer creates proto/service.proto, server/, and Dockerfile in dir.
func GenerateServer(config ProjectConfig, dir string) ([]string, error) {
	if config.Server == "" {
		config.Server = ServerGo
	}

	serverGenDir := filepath.Join(dir, "server", "generated")
	if config.Server == ServerRust {
		serverGenDir = filepath.Join(dir, "server", "src", "generated")
	}
	if err := os.MkdirAll(serverGenDir, 0755); err != nil {
		return nil, fmt.Errorf("creating directory %s: %w", serverGenDir, err)
	}

	var created []string
	// Proto starter schema
	if f, err := writeTemplate(dir, "shared", "proto/service.proto", "proto/service.proto", config); err != nil {
		return nil, err
	} else {
		created = append(created, f)
	}

	srvPrefix := "shared"
	srvFiles := goServerFiles
	if config.Server == ServerRust {
		srvPrefix = "rust-server"
		srvFiles = rustServerFiles
	}
	for _, tf := range srvFiles {
		f, err := writeTemplate(dir, srvPrefix, tf.src, tf.dst, config)
		if err != nil {
			return nil, err
		}
		created = append(created, f)
	}
	return created, nil
}

// AddClient scaffolds a single client into <projectDir>/<spec.Dir> and returns created paths + gapp.json metadata.
func AddClient(config ProjectConfig, spec ClientSpec, projectDir string) ([]string, ClientMeta, error) {
	spec, err := NormalizeClientSpec(spec)
	if err != nil {
		return nil, ClientMeta{}, err
	}

	clientRoot := filepath.Join(projectDir, spec.Dir)
	var created []string

	switch spec.Kind {
	case ClientReact, ClientVanilla:
		genDir := filepath.Join(clientRoot, "src", "generated")
		if err := os.MkdirAll(genDir, 0755); err != nil {
			return nil, ClientMeta{}, fmt.Errorf("creating directory %s: %w", genDir, err)
		}
		for _, tf := range webCommonFiles {
			f, err := writeTemplate(projectDir, "shared", tf.src, filepath.ToSlash(filepath.Join(spec.Dir, tf.dst)), config)
			if err != nil {
				return nil, ClientMeta{}, err
			}
			created = append(created, f)
		}
		if config.WithStarterDemo {
			for _, tf := range webStarterOnlyFiles {
				f, err := writeTemplate(projectDir, "shared", tf.src, filepath.ToSlash(filepath.Join(spec.Dir, tf.dst)), config)
				if err != nil {
					return nil, ClientMeta{}, err
				}
				created = append(created, f)
			}
		}
		fwPrefix := "react"
		fwFiles := reactClientFiles
		if spec.Kind == ClientVanilla {
			fwPrefix = "vanilla"
			fwFiles = vanillaClientFiles
		}
		for _, tf := range fwFiles {
			f, err := writeTemplate(projectDir, fwPrefix, tf.src, filepath.ToSlash(filepath.Join(spec.Dir, tf.dst)), config)
			if err != nil {
				return nil, ClientMeta{}, err
			}
			created = append(created, f)
		}
		return created, ClientMeta{
			Name:     spec.Name,
			Lang:     "ts",
			Dir:      filepath.ToSlash(spec.Dir),
			NeedsNpm: true,
		}, nil

	case ClientIOS:
		genRel := filepath.ToSlash(filepath.Join(spec.Dir, "Sources", "App", "Generated"))
		if err := os.MkdirAll(filepath.Join(projectDir, filepath.FromSlash(genRel)), 0755); err != nil {
			return nil, ClientMeta{}, fmt.Errorf("creating directory %s: %w", genRel, err)
		}
		for _, tf := range iosClientFiles {
			f, err := writeTemplate(projectDir, "ios", tf.src, filepath.ToSlash(filepath.Join(spec.Dir, tf.dst)), config)
			if err != nil {
				return nil, ClientMeta{}, err
			}
			created = append(created, f)
		}
		return created, ClientMeta{
			Name:       spec.Name,
			Lang:       "swift",
			Dir:        filepath.ToSlash(spec.Dir),
			Out:        genRel,
			NeedsSwift: true,
		}, nil

	case ClientKotlin:
		genRel := filepath.ToSlash(filepath.Join(spec.Dir, "src", "main", "kotlin", "generated"))
		if err := os.MkdirAll(filepath.Join(projectDir, filepath.FromSlash(genRel)), 0755); err != nil {
			return nil, ClientMeta{}, fmt.Errorf("creating directory %s: %w", genRel, err)
		}
		for _, tf := range kotlinClientFiles {
			f, err := writeTemplate(projectDir, "kotlin", tf.src, filepath.ToSlash(filepath.Join(spec.Dir, tf.dst)), config)
			if err != nil {
				return nil, ClientMeta{}, err
			}
			created = append(created, f)
		}
		return created, ClientMeta{
			Name: spec.Name,
			Lang: "kotlin",
			Dir:  filepath.ToSlash(spec.Dir),
			Out:  genRel,
		}, nil
	}

	return nil, ClientMeta{}, fmt.Errorf("unsupported client kind %q", spec.Kind)
}

// Generate scaffolds a full project (server + all configured clients) in dir.
func Generate(config ProjectConfig, dir string) ([]string, []ClientMeta, error) {
	if config.Server == "" {
		config.Server = ServerGo
	}
	if len(config.Clients) == 0 {
		config.Clients = []ClientSpec{{Kind: ClientReact}}
	}
	config.WithStarterDemo = true

	// Normalize clients up front so HasWebClient/WebClientDir are accurate for Dockerfile rendering
	norm := make([]ClientSpec, len(config.Clients))
	for i, c := range config.Clients {
		nc, err := NormalizeClientSpec(c)
		if err != nil {
			return nil, nil, err
		}
		norm[i] = nc
	}
	config.Clients = norm

	created, err := GenerateServer(config, dir)
	if err != nil {
		return nil, nil, err
	}

	var metas []ClientMeta
	for _, c := range config.Clients {
		files, meta, err := AddClient(config, c, dir)
		if err != nil {
			return nil, nil, err
		}
		created = append(created, files...)
		metas = append(metas, meta)
	}
	return created, metas, nil
}

func (c ProjectConfig) HasWebClient() bool {
	return c.WebClientDir() != ""
}

func (c ProjectConfig) WebClientDir() string {
	for _, cl := range c.Clients {
		if cl.Kind == ClientReact || cl.Kind == ClientVanilla {
			if cl.Dir != "" {
				return filepath.ToSlash(cl.Dir)
			}
			return "client"
		}
	}
	return ""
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

// SwiftProtoPrefix reproduces apple/swift-protobuf's package prefix (snake_case -> UpperCamel_).
func (c ProjectConfig) SwiftProtoPrefix() string {
	var out strings.Builder
	for _, word := range strings.Split(c.ProtoPackage(), "_") {
		if word == "" {
			continue
		}
		runes := []rune(word)
		out.WriteRune(unicode.ToUpper(runes[0]))
		out.WriteString(string(runes[1:]))
	}
	if out.Len() == 0 {
		return "App_"
	}
	out.WriteByte('_')
	return out.String()
}

// SwiftAppName returns an UpperCamelCase Swift identifier derived from the project name.
func (c ProjectConfig) SwiftAppName() string {
	return strings.TrimSuffix(c.SwiftProtoPrefix(), "_")
}

// GappSwiftPkgIdentity returns the SwiftPM package identity for Gapp ("gapp" remotely, or local dir basename).
func (c ProjectConfig) GappSwiftPkgIdentity() string {
	if c.GappSwiftPath != "" {
		return filepath.Base(c.GappSwiftPath)
	}
	return "gapp"
}

func writeTemplate(projectDir, prefix, src, dst string, data ProjectConfig) (string, error) {
	outPath := filepath.Join(projectDir, filepath.FromSlash(dst))
	if err := os.MkdirAll(filepath.Dir(outPath), 0755); err != nil {
		return "", fmt.Errorf("creating directory for %s: %w", dst, err)
	}
	content, err := templateFS.ReadFile("templates/" + prefix + "/" + src)
	if err != nil {
		return "", fmt.Errorf("reading template %s/%s: %w", prefix, src, err)
	}
	rendered, err := renderTemplate(src, string(content), data)
	if err != nil {
		return "", fmt.Errorf("rendering template %s: %w", src, err)
	}
	if err := os.WriteFile(outPath, []byte(rendered), 0644); err != nil {
		return "", fmt.Errorf("writing %s: %w", dst, err)
	}
	return dst, nil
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
