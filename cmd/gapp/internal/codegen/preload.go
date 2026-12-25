package codegen

import (
	"cmp"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// RpcSpec defines an RPC to preload with optional parameter mappings and inline mode.
type RpcSpec struct {
	Method string
	Params map[string]string
	Inline bool
}

// RoutePreload defines preload configuration for a route pattern.
type RoutePreload struct {
	Path string
	Rpcs []RpcSpec
}

var (
	constStrRe       = regexp.MustCompile(`\bconst\s+([A-Za-z_][A-Za-z0-9_]*)(?:\s*:\s*[^=]+)?\s*=\s*(?:"([^"]+)"|'([^']+)'|` + "`([^`$`]+)`" + `)`)
	constArrRe       = regexp.MustCompile(`\bconst\s+([A-Za-z_][A-Za-z0-9_]*)(?:\s*:\s*[^=]+)?\s*=\s*\[`)
	pathPropRe       = regexp.MustCompile(`\bpath\s*:\s*(?:"([^"]+)"|'([^']+)'|` + "`([^`$`]+)`" + `|([A-Za-z_][A-Za-z0-9_]*))`)
	factoryPropRe    = regexp.MustCompile(`\bfactory\s*:`)
	rpcsPropRe       = regexp.MustCompile(`\brpcs\s*(?::\s*(\[|[A-Za-z_][A-Za-z0-9_]*)|[,}\s])`)
	globalRpcsPropRe = regexp.MustCompile(`\bglobalRpcs\s*(?::\s*(\[|[A-Za-z_][A-Za-z0-9_]*)|[,}\s])`)
	methodRe         = regexp.MustCompile(`\bmethod\s*:\s*(?:"([^"]+)"|'([^']+)'|` + "`([^`$`]+)`" + `|([A-Za-z_][A-Za-z0-9_]*))`)
	preloadFalseRe   = regexp.MustCompile(`\bpreload\s*:\s*false\b`)
	preloadInlineRe  = regexp.MustCompile(`\bpreload\s*:\s*(?:"inline"|'inline')`)
	paramsRe         = regexp.MustCompile(`\bparams\s*:\s*\{([^}]+)\}`)
	paramKV          = regexp.MustCompile(`(?:"([^"]+)"|'([^']+)'|([A-Za-z_][A-Za-z0-9_]*))\s*:\s*(?:"([^"]+)"|'([^']+)'|` + "`([^`$`]+)`" + `|([A-Za-z_][A-Za-z0-9_]*))`)
)

// ParseRouteFile extracts route definitions (including 0-RPC routes for HTTP 404/HeadFunc) from a TS route file.
func ParseRouteFile(filePath string) ([]RoutePreload, error) {
	routes, _, err := ParseRouteFileWithGlobals(filePath)
	return routes, err
}

// ParseRouteFileWithGlobals extracts route definitions and any `globalRpcs` declarations from a TS route file.
func ParseRouteFileWithGlobals(filePath string) ([]RoutePreload, []RpcSpec, error) {
	data, err := os.ReadFile(filePath)
	if err != nil {
		return nil, nil, err
	}
	content := stripJSComments(string(data))

	constStrings := make(map[string]string)
	for _, m := range constStrRe.FindAllStringSubmatch(content, -1) {
		constStrings[m[1]] = firstNonEmpty(m[2], m[3], m[4])
	}
	constArrays := make(map[string]string)
	for _, loc := range constArrRe.FindAllStringSubmatchIndex(content, -1) {
		name := content[loc[2]:loc[3]]
		if block, _, ok := extractBracketBlock(content[loc[1]-1:], '[', ']'); ok {
			constArrays[name] = block
		}
	}

	var globals []RpcSpec
	matchedGlobalProp := false
	for _, loc := range globalRpcsPropRe.FindAllStringSubmatchIndex(content, -1) {
		if isConstDecl(content, loc[0]) {
			continue
		}
		var arrayContent string
		if loc[2] != -1 {
			val := content[loc[2]:loc[3]]
			if val == "[" {
				if block, _, ok := extractBracketBlock(content[loc[2]:], '[', ']'); ok {
					arrayContent = block
				}
			} else {
				arrayContent = constArrays[val]
			}
		} else {
			arrayContent = constArrays["globalRpcs"]
		}
		if arrayContent != "" {
			matchedGlobalProp = true
			globals = append(globals, parseRpcArray(arrayContent, constStrings)...)
		}
	}
	if !matchedGlobalProp {
		if arrayContent := constArrays["globalRpcs"]; arrayContent != "" {
			globals = append(globals, parseRpcArray(arrayContent, constStrings)...)
		}
	}

	var routes []RoutePreload
	searchFrom := 0
	for {
		loc := pathPropRe.FindStringSubmatchIndex(content[searchFrom:])
		if loc == nil {
			break
		}
		pathAbsStart := searchFrom + loc[0]
		pathAbsEnd := searchFrom + loc[1]

		// Extract enclosing `{ ... }` route object containing `path:` and either `factory:` or `rpcs:`
		openBrace := findEnclosingOpenBrace(content, pathAbsStart)
		if openBrace == -1 {
			searchFrom = pathAbsEnd
			continue
		}
		objBlock, endOff, ok := extractBracketBlock(content[openBrace:], '{', '}')
		if !ok {
			searchFrom = pathAbsEnd
			continue
		}
		blockEnd := openBrace + endOff + 1
		if blockEnd <= searchFrom {
			searchFrom = pathAbsEnd
			continue
		}
		searchFrom = blockEnd

		if !factoryPropRe.MatchString(objBlock) && !rpcsPropRe.MatchString(objBlock) {
			continue
		}

		pm := pathPropRe.FindStringSubmatch(content[pathAbsStart:pathAbsEnd])
		routePath := firstNonEmpty(pm[1], pm[2], pm[3])
		if routePath == "" && pm[4] != "" {
			routePath = constStrings[pm[4]]
		}
		if routePath == "" {
			continue
		}

		var rpcs []RpcSpec
		if rLoc := rpcsPropRe.FindStringSubmatchIndex(objBlock); rLoc != nil {
			var arrayContent string
			if rLoc[2] != -1 {
				val := objBlock[rLoc[2]:rLoc[3]]
				if val == "[" {
					if block, _, ok := extractBracketBlock(objBlock[rLoc[2]:], '[', ']'); ok {
						arrayContent = block
					}
				} else {
					arrayContent = constArrays[val]
				}
			} else {
				arrayContent = constArrays["rpcs"]
			}
			if arrayContent != "" {
				rpcs = parseRpcArray(arrayContent, constStrings)
			}
		}

		routes = append(routes, RoutePreload{Path: routePath, Rpcs: rpcs})
	}

	return routes, globals, nil
}

func findEnclosingOpenBrace(s string, pos int) int {
	depth := 0
	for i := pos - 1; i >= 0; i-- {
		switch s[i] {
		case '}':
			depth++
		case '{':
			if depth == 0 {
				return i
			}
			depth--
		}
	}
	return -1
}

// isConstDecl reports whether the identifier at idx is immediately preceded by a JS/TS variable keyword.
func isConstDecl(s string, idx int) bool {
	prefix := strings.TrimRight(s[:idx], " \t\r\n")
	for _, kw := range []string{"const", "let", "var"} {
		if strings.HasSuffix(prefix, kw) {
			before := len(prefix) - len(kw)
			if before == 0 || !isIdentChar(prefix[before-1]) {
				return true
			}
		}
	}
	return false
}

func isIdentChar(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_' || b == '$'
}

func parseRpcArray(arrayContent string, constStrings map[string]string) []RpcSpec {
	var rpcs []RpcSpec
	objStart := -1
	depth := 0
	var quote byte

	for i := 0; i < len(arrayContent); i++ {
		c := arrayContent[i]
		if quote != 0 {
			if c == '\\' && i+1 < len(arrayContent) {
				i++
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '"' || c == '\'' || c == '`' {
			quote = c
			continue
		}
		if c == '{' {
			if depth == 0 {
				objStart = i
			}
			depth++
		} else if c == '}' {
			depth--
			if depth == 0 && objStart != -1 {
				objContent := arrayContent[objStart : i+1]
				objStart = -1

				if preloadFalseRe.MatchString(objContent) {
					continue
				}
				m := methodRe.FindStringSubmatch(objContent)
				if m == nil {
					continue
				}
				method := firstNonEmpty(m[1], m[2], m[3])
				if method == "" && m[4] != "" {
					method = constStrings[m[4]]
				}
				if method == "" {
					continue
				}
				rpc := RpcSpec{
					Method: method,
					Inline: preloadInlineRe.MatchString(objContent),
				}

				if p := paramsRe.FindStringSubmatch(objContent); p != nil {
					rpc.Params = make(map[string]string)
					for _, kv := range paramKV.FindAllStringSubmatch(p[1], -1) {
						k := firstNonEmpty(kv[1], kv[2], kv[3])
						v := firstNonEmpty(kv[4], kv[5], kv[6])
						if v == "" && kv[7] != "" {
							v = constStrings[kv[7]]
						}
						if k != "" && v != "" {
							rpc.Params[k] = v
						}
					}
				}
				rpcs = append(rpcs, rpc)
			}
		}
	}
	return rpcs
}

func extractBracketBlock(s string, open, close byte) (string, int, bool) {
	start := strings.IndexByte(s, open)
	if start == -1 {
		return "", 0, false
	}
	depth := 0
	var quote byte
	for i := start; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == '\\' && i+1 < len(s) {
				i++
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '"', '\'', '`':
			quote = c
		case open:
			depth++
		case close:
			depth--
			if depth == 0 {
				return s[start : i+1], i, true
			}
		}
	}
	return "", 0, false
}

// stripJSComments removes // and /* */ comments while preserving string literals.
func stripJSComments(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			b.WriteByte(c)
			if c == '\\' && i+1 < len(s) {
				i++
				b.WriteByte(s[i])
			} else if c == quote {
				quote = 0
			}
			continue
		}
		if c == '"' || c == '\'' || c == '`' {
			quote = c
			b.WriteByte(c)
			continue
		}
		if c == '/' && i+1 < len(s) && s[i+1] == '/' {
			for i < len(s) && s[i] != '\n' {
				i++
			}
			if i < len(s) {
				b.WriteByte('\n')
			}
			continue
		}
		if c == '/' && i+1 < len(s) && s[i+1] == '*' {
			i += 2
			for i+1 < len(s) && !(s[i] == '*' && s[i+1] == '/') {
				i++
			}
			i++
			continue
		}
		b.WriteByte(c)
	}
	return b.String()
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// ScanRoutes recursively scans routesDir for .ts/.tsx files and returns routes sorted by specificity.
func ScanRoutes(routesDir string) ([]RoutePreload, error) {
	routes, _, err := ScanPreloads(routesDir)
	return routes, err
}

// ScanPreloads recursively scans routesDir for route definitions and globalRpcs declarations.
func ScanPreloads(routesDir string) ([]RoutePreload, []RpcSpec, error) {
	var routes []RoutePreload
	var globals []RpcSpec
	err := filepath.WalkDir(routesDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		name := d.Name()
		if !strings.HasSuffix(name, ".ts") && !strings.HasSuffix(name, ".tsx") {
			return nil
		}
		found, foundGlobals, err := ParseRouteFileWithGlobals(path)
		if err != nil {
			return fmt.Errorf("parsing %s: %w", name, err)
		}
		routes = append(routes, found...)
		globals = append(globals, foundGlobals...)
		return nil
	})
	if err != nil {
		return nil, nil, fmt.Errorf("reading routes directory: %w", err)
	}

	slices.SortFunc(routes, compareRoutePreload)
	return routes, globals, nil
}

func segmentRank(seg string) int {
	if !strings.HasPrefix(seg, ":") {
		return 3
	}
	if strings.HasSuffix(seg, "?") {
		return 1
	}
	return 2
}

func splitPattern(pattern string) []string {
	pattern = strings.Trim(pattern, "/")
	if pattern == "" {
		return nil
	}
	return strings.Split(pattern, "/")
}

func compareRoutePreload(a, b RoutePreload) int {
	aParts := splitPattern(a.Path)
	bParts := splitPattern(b.Path)
	n := min(len(aParts), len(bParts))
	for i := range n {
		if c := cmp.Compare(segmentRank(bParts[i]), segmentRank(aParts[i])); c != 0 {
			return c
		}
	}
	if c := cmp.Compare(len(aParts), len(bParts)); c != 0 {
		return c
	}
	return cmp.Compare(a.Path, b.Path)
}

func formatGoRpcSpec(rpc RpcSpec) string {
	params := "nil"
	if len(rpc.Params) > 0 {
		var kvs []string
		for k, v := range rpc.Params {
			kvs = append(kvs, fmt.Sprintf("%q: %q", k, v))
		}
		sort.Strings(kvs)
		params = "map[string]string{" + strings.Join(kvs, ", ") + "}"
	}
	if rpc.Inline {
		return fmt.Sprintf("{Method: %q, Params: %s, Inline: true}", rpc.Method, params)
	}
	return fmt.Sprintf("{Method: %q, Params: %s}", rpc.Method, params)
}

// GeneratePreloadGo generates Go source code for RoutePreloads & GlobalPreloads compatible with gapp.NewPreloadEngine.
func GeneratePreloadGo(routes []RoutePreload, packageName string, globalRpcs ...RpcSpec) string {
	sorted := slices.Clone(routes)
	slices.SortFunc(sorted, compareRoutePreload)

	var b strings.Builder
	b.WriteString("// Code generated by gapp codegen. DO NOT EDIT.\n\n")
	b.WriteString("package " + packageName + "\n\n")
	b.WriteString("import gapp \"github.com/germtb/gapp\"\n\n")
	b.WriteString("var RoutePreloads = []gapp.RouteSpec{\n")

	for _, route := range sorted {
		b.WriteString("\t{\n")
		b.WriteString(fmt.Sprintf("\t\tPattern: %q,\n", route.Path))
		if len(route.Rpcs) == 0 {
			b.WriteString("\t\tRpcs: nil,\n")
		} else {
			b.WriteString("\t\tRpcs: []gapp.RpcSpec{\n")
			for _, rpc := range route.Rpcs {
				b.WriteString("\t\t\t" + formatGoRpcSpec(rpc) + ",\n")
			}
			b.WriteString("\t\t},\n")
		}
		b.WriteString("\t},\n")
	}

	b.WriteString("}\n\nvar GlobalPreloads = []gapp.RpcSpec{\n")
	for _, rpc := range globalRpcs {
		b.WriteString("\t" + formatGoRpcSpec(rpc) + ",\n")
	}
	b.WriteString("}\n")
	return b.String()
}
