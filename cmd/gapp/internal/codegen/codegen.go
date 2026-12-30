package codegen

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bufbuild/protocompile"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/pluginpb"
)

const protocGenGoVersion = "v1.36.5"

// CompileProto parses a single .proto file using protocompile.
func CompileProto(protoDir, protoFile string) (*pluginpb.CodeGeneratorRequest, error) {
	return CompileProtos(protoDir, []string{protoFile})
}

// CompileProtos parses one or more .proto files in protoDir and returns a CodeGeneratorRequest.
func CompileProtos(protoDir string, protoFiles []string) (*pluginpb.CodeGeneratorRequest, error) {
	compiler := &protocompile.Compiler{
		Resolver: protocompile.WithStandardImports(
			&protocompile.SourceResolver{
				ImportPaths: []string{protoDir},
			},
		),
		SourceInfoMode: protocompile.SourceInfoStandard,
	}

	linkedFiles, err := compiler.Compile(context.Background(), protoFiles...)
	if err != nil {
		return nil, fmt.Errorf("compiling proto: %w", err)
	}

	seen := make(map[string]struct{})
	var fileDescriptors []*descriptorpb.FileDescriptorProto
	var addFile func(f protoreflect.FileDescriptor)
	addFile = func(f protoreflect.FileDescriptor) {
		if _, ok := seen[f.Path()]; ok {
			return
		}
		imports := f.Imports()
		for i := range imports.Len() {
			addFile(imports.Get(i).FileDescriptor)
		}
		seen[f.Path()] = struct{}{}
		fileDescriptors = append(fileDescriptors, protodesc.ToFileDescriptorProto(f))
	}
	for _, f := range linkedFiles {
		addFile(f)
	}

	return &pluginpb.CodeGeneratorRequest{
		FileToGenerate: protoFiles,
		ProtoFile:      fileDescriptors,
	}, nil
}

// ValidateServices fails fast if any target proto declares an unsupported RPC shape (client-only streaming).
func ValidateServices(req *pluginpb.CodeGeneratorRequest, protoFiles []string) error {
	targetSet := make(map[string]bool, len(protoFiles))
	for _, f := range protoFiles {
		targetSet[f] = true
	}
	for _, fd := range req.ProtoFile {
		if !targetSet[fd.GetName()] {
			continue
		}
		for _, svc := range fd.Service {
			for _, m := range svc.Method {
				if m.GetClientStreaming() && !m.GetServerStreaming() {
					q := qualifiedRPCName(fd.GetPackage(), svc.GetName(), m.GetName())
					return fmt.Errorf("unsupported client-only streaming RPC %s (%s): use bidirectional streaming (stream -> stream) or an HTTP upload endpoint", q, fd.GetName())
				}
			}
		}
	}
	return nil
}

// StripStreamingMethods returns a clone of req with streaming RPC methods removed so unary-only plugins like ts-proto don't pull in rxjs.
func StripStreamingMethods(req *pluginpb.CodeGeneratorRequest) *pluginpb.CodeGeneratorRequest {
	r := proto.Clone(req).(*pluginpb.CodeGeneratorRequest)
	for _, fd := range r.ProtoFile {
		if len(fd.Service) == 0 {
			continue
		}
		keptServices := fd.Service[:0]
		for _, svc := range fd.Service {
			keptMethods := svc.Method[:0]
			for _, m := range svc.Method {
				if !m.GetClientStreaming() && !m.GetServerStreaming() {
					keptMethods = append(keptMethods, m)
				}
			}
			svc.Method = keptMethods
			if len(svc.Method) > 0 {
				keptServices = append(keptServices, svc)
			}
		}
		fd.Service = keptServices
	}
	return r
}

// RunPlugin invokes a protoc plugin binary with req on stdin and reads CodeGeneratorResponse from stdout.
func RunPlugin(req *pluginpb.CodeGeneratorRequest, pluginPath string, param string) (*pluginpb.CodeGeneratorResponse, error) {
	return runPluginCmd(req, param, pluginPath)
}

// RunGoPlugin invokes protoc-gen-go (from PATH or pinned `go run` fallback).
func RunGoPlugin(req *pluginpb.CodeGeneratorRequest, param string) (*pluginpb.CodeGeneratorResponse, error) {
	if pluginPath, err := exec.LookPath("protoc-gen-go"); err == nil {
		return runPluginCmd(req, param, pluginPath)
	}
	return runPluginCmd(req, param, "go", "run", "google.golang.org/protobuf/cmd/protoc-gen-go@"+protocGenGoVersion)
}

func runPluginCmd(req *pluginpb.CodeGeneratorRequest, param string, name string, args ...string) (*pluginpb.CodeGeneratorResponse, error) {
	r := proto.Clone(req).(*pluginpb.CodeGeneratorRequest)
	if param != "" {
		r.Parameter = proto.String(param)
	}

	data, err := proto.Marshal(r)
	if err != nil {
		return nil, fmt.Errorf("marshaling request: %w", err)
	}

	cmd := exec.Command(name, args...)
	cmd.Stdin = bytes.NewReader(data)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	output, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("running %s: %w\n%s", name, err, stderr.String())
	}

	var resp pluginpb.CodeGeneratorResponse
	if err := proto.Unmarshal(output, &resp); err != nil {
		return nil, fmt.Errorf("unmarshaling response: %w", err)
	}

	if resp.GetError() != "" {
		return nil, fmt.Errorf("plugin error: %s", resp.GetError())
	}
	return &resp, nil
}

// WriteFileIfChanged writes data to path only when content differs, avoiding spurious file-watcher restarts.
func WriteFileIfChanged(path string, data []byte) (bool, error) {
	if existing, err := os.ReadFile(path); err == nil && bytes.Equal(existing, data) {
		return false, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return false, err
	}
	if err := os.WriteFile(path, data, 0644); err != nil {
		return false, err
	}
	return true, nil
}

// WriteResponse writes changed files from a CodeGeneratorResponse to outDir and returns all expected filenames.
func WriteResponse(resp *pluginpb.CodeGeneratorResponse, outDir string) ([]string, error) {
	var files []string
	for _, file := range resp.File {
		outPath := filepath.Join(outDir, file.GetName())
		if _, err := WriteFileIfChanged(outPath, []byte(file.GetContent())); err != nil {
			return nil, fmt.Errorf("writing %s: %w", file.GetName(), err)
		}
		files = append(files, file.GetName())
	}
	return files, nil
}

func indexMessages(req *pluginpb.CodeGeneratorRequest) (map[string]*descriptorpb.FileDescriptorProto, map[string]*descriptorpb.DescriptorProto) {
	byFile := make(map[string]*descriptorpb.FileDescriptorProto)
	byDesc := make(map[string]*descriptorpb.DescriptorProto)
	for _, fd := range req.ProtoFile {
		prefix := "."
		if pkg := fd.GetPackage(); pkg != "" {
			prefix = "." + pkg + "."
		}
		var walk func(scope string, msgs []*descriptorpb.DescriptorProto)
		walk = func(scope string, msgs []*descriptorpb.DescriptorProto) {
			for _, m := range msgs {
				full := scope + m.GetName()
				byFile[full] = fd
				byDesc[full] = m
				if len(m.NestedType) > 0 {
					walk(full+".", m.NestedType)
				}
			}
		}
		walk(prefix, fd.MessageType)
	}
	return byFile, byDesc
}

func parseGoPackage(goPkg string) (importPath, alias string) {
	if idx := strings.LastIndex(goPkg, ";"); idx != -1 {
		return goPkg[:idx], goPkg[idx+1:]
	}
	importPath = goPkg
	if idx := strings.LastIndex(goPkg, "/"); idx != -1 {
		alias = goPkg[idx+1:]
	} else {
		alias = goPkg
	}
	return importPath, alias
}

// qualifiedRPCName returns "<pkg>.<Service>/<Method>" (or "<Service>/<Method>" when package is empty).
func qualifiedRPCName(pkg, service, method string) string {
	if pkg != "" {
		return pkg + "." + service + "/" + method
	}
	return service + "/" + method
}

// GenerateServiceGo generates typed Go server interfaces, Dispatcher registrations (unary),
// and WebSocket StreamServer registrations (server-streaming & bidi) for services in protoFile.
func GenerateServiceGo(req *pluginpb.CodeGeneratorRequest, protoFile, packageName string) string {
	var svcFD *descriptorpb.FileDescriptorProto
	var services []*descriptorpb.ServiceDescriptorProto
	for _, fd := range req.ProtoFile {
		if fd.GetName() != protoFile {
			continue
		}
		svcFD = fd
		for _, svc := range fd.Service {
			for _, m := range svc.Method {
				if !m.GetClientStreaming() || m.GetServerStreaming() {
					services = append(services, svc)
					break
				}
			}
		}
	}
	if len(services) == 0 || svcFD == nil {
		return ""
	}

	msgFiles, _ := indexMessages(req)
	svcGoPkg, _ := parseGoPackage(svcFD.GetOptions().GetGoPackage())

	extraImports := make(map[string]string) // importPath -> alias
	resolveGoType := func(fullType string) string {
		short := shortProtoType(fullType)
		defFD := msgFiles[fullType]
		if defFD == nil || defFD == svcFD {
			return short
		}
		defImport, defAlias := parseGoPackage(defFD.GetOptions().GetGoPackage())
		if defImport == "" || defImport == svcGoPkg {
			return short
		}
		extraImports[defImport] = defAlias
		return defAlias + "." + short
	}

	type resolvedMethod struct {
		name, qualified, inType, outType string
		bidi                             bool // true = client+server streaming; false = server-streaming (when in streams)
	}
	type resolvedService struct {
		name    string
		unary   []resolvedMethod
		streams []resolvedMethod
	}
	var resolved []resolvedService
	hasStreams := false
	for _, svc := range services {
		rs := resolvedService{name: svc.GetName()}
		for _, m := range svc.Method {
			if m.GetClientStreaming() && !m.GetServerStreaming() {
				continue
			}
			rm := resolvedMethod{
				name:      m.GetName(),
				qualified: qualifiedRPCName(svcFD.GetPackage(), svc.GetName(), m.GetName()),
				inType:    resolveGoType(m.GetInputType()),
				outType:   resolveGoType(m.GetOutputType()),
				bidi:      m.GetClientStreaming() && m.GetServerStreaming(),
			}
			if m.GetServerStreaming() {
				hasStreams = true
				rs.streams = append(rs.streams, rm)
			} else {
				rs.unary = append(rs.unary, rm)
			}
		}
		resolved = append(resolved, rs)
	}

	var importPaths []string
	for p := range extraImports {
		importPaths = append(importPaths, p)
	}
	slices.Sort(importPaths)

	var b strings.Builder
	b.WriteString("// Code generated by gapp codegen. DO NOT EDIT.\n\n")
	b.WriteString("package " + packageName + "\n\n")
	b.WriteString("import (\n")
	b.WriteString("\t\"context\"\n")
	if hasStreams {
		b.WriteString("\t\"net/http\"\n")
	}
	b.WriteString("\n\tgapp \"github.com/germtb/gapp\"\n")
	for _, p := range importPaths {
		alias := extraImports[p]
		defaultAlias := p
		if idx := strings.LastIndex(p, "/"); idx != -1 {
			defaultAlias = p[idx+1:]
		}
		if alias != "" && alias != defaultAlias {
			b.WriteString(fmt.Sprintf("\t%s %q\n", alias, p))
		} else {
			b.WriteString(fmt.Sprintf("\t%q\n", p))
		}
	}
	b.WriteString(")\n")

	for _, svc := range resolved {
		if len(svc.unary) > 0 {
			b.WriteString(fmt.Sprintf("\ntype %sServer interface {\n", svc.name))
			for _, m := range svc.unary {
				b.WriteString(fmt.Sprintf("\t%s(ctx context.Context, req *%s) (*%s, error)\n", m.name, m.inType, m.outType))
			}
			b.WriteString("}\n\n")

			b.WriteString(fmt.Sprintf("func Register%s(d *gapp.Dispatcher, srv %sServer) {\n", svc.name, svc.name))
			for _, m := range svc.unary {
				b.WriteString(fmt.Sprintf("\tgapp.Handle(d, %q, srv.%s)\n", m.qualified, m.name))
			}
			b.WriteString("}\n")
		}

		if len(svc.streams) > 0 {
			b.WriteString(fmt.Sprintf("\ntype %sStreamServer interface {\n", svc.name))
			for _, m := range svc.streams {
				if m.bidi {
					b.WriteString(fmt.Sprintf("\t%s(ctx context.Context, conn *gapp.WsConn[%s, *%s, *%s])\n", m.name, m.inType, m.outType, m.inType))
				} else {
					b.WriteString(fmt.Sprintf("\t%s(ctx context.Context, req *%s, conn *gapp.WsConn[%s, *%s, *%s])\n", m.name, m.inType, m.inType, m.outType, m.inType))
				}
			}
			b.WriteString("}\n\n")

			b.WriteString(fmt.Sprintf("func Register%sStreams(mux *http.ServeMux, cfg gapp.WsConfig, srv %sStreamServer) {\n", svc.name, svc.name))
			for _, m := range svc.streams {
				wsPath := "/ws/" + m.qualified
				if m.bidi {
					b.WriteString(fmt.Sprintf("\tmux.Handle(%q, gapp.HandleWs[%s, *%s](cfg, srv.%s))\n", wsPath, m.inType, m.outType, m.name))
				} else {
					b.WriteString(fmt.Sprintf("\tmux.Handle(%q, gapp.HandleWs[%s, *%s](cfg, func(ctx context.Context, conn *gapp.WsConn[%s, *%s, *%s]) {\n", wsPath, m.inType, m.outType, m.inType, m.outType, m.inType))
					b.WriteString("\t\treq, err := conn.Recv(ctx)\n")
					b.WriteString("\t\tif err != nil {\n\t\t\treturn\n\t\t}\n")
					b.WriteString(fmt.Sprintf("\t\tsrv.%s(ctx, req, conn)\n", m.name))
					b.WriteString("\t}))\n")
				}
			}
			b.WriteString("}\n")
		}
	}

	return b.String()
}

// GeneratePreloadTS generates client/src/generated/preload.ts decoders and typed RpcMethod union for all unary RPCs.
// Emits canonical service-qualified keys ("pkg.Service/Method").
func GeneratePreloadTS(req *pluginpb.CodeGeneratorRequest, protoFiles ...string) string {
	targetSet := make(map[string]struct{}, len(protoFiles))
	for _, f := range protoFiles {
		targetSet[f] = struct{}{}
	}

	msgFiles, _ := indexMessages(req)

	type unaryRPC struct {
		methodName, qualified, reqType, respType string
	}
	type streamRPC struct {
		methodName, qualified, reqType, respType string
		bidi                                     bool
	}
	type streamServiceRef struct {
		shortName, fullName, propName string
		methods                       []streamRPC
	}
	type serviceRef struct {
		shortName   string // e.g. "Tasks"
		fullName    string // e.g. "app.tasks.Tasks"
		propName    string // key on exported `rpc` object (shortName unless colliding)
		clientIdent string // local TS identifier (usually "<Service>ClientImpl")
		unary       []unaryRPC
	}
	type eventServiceRef struct {
		shortName, fullName, propName string
		unary                         []unaryRPC
		streams                       []streamRPC
	}

	var rpcs []unaryRPC
	var services []serviceRef
	var streamServices []streamServiceRef
	importsByModule := make(map[string]map[string]string) // modPath -> origName -> localAlias ("" if unaliased)
	var moduleOrder []string
	// Pre-seed all top-level imports & declarations in preload.ts so proto messages like `Store` or `Router` alias cleanly
	usedIdents := map[string]bool{
		"Router": true, "Store": true, "StoreRegistry": true,
		"createRpcProxy": true, "createRpcTransport": true, "createRpcWebSocket": true,
		"hydratePreloaded": true, "readInlinePreloads": true,
		"DecoderMap": true, "HydratePreloadOptions": true, "Result": true, "Route": true, "RouterOptions": true,
		"RpcDeclaration": true, "RpcTransport": true, "RpcTransportConfig": true,
		"RpcWebSocket": true, "RpcWebSocketConfig": true,
		"RpcMethod": true, "AppRpcDeclaration": true, "AppClientConfig": true, "AppClient": true, "AppRouterOptions": true,
		"StreamOptions": true, "deriveWsUrl": true, "CLIENT_INTERNAL": true,
		"createClient": true, "createRouter": true, "hydrate": true,
		"requestDecoders": true, "responseDecoders": true, "readInline": true,
	}

	for _, fd := range req.ProtoFile {
		if _, ok := targetSet[fd.GetName()]; !ok {
			continue
		}
		for _, svc := range fd.Service {
			usedIdents[svc.GetName()+"RpcEvent"] = true
		}
	}

	addModuleImport := func(fileName, symbol string) string {
		modPath := "./" + strings.TrimSuffix(fileName, ".proto")
		if importsByModule[modPath] == nil {
			importsByModule[modPath] = make(map[string]string)
			moduleOrder = append(moduleOrder, modPath)
		}
		if existing, ok := importsByModule[modPath][symbol]; ok {
			if existing != "" {
				return existing
			}
			return symbol
		}
		local := symbol
		if usedIdents[local] {
			for n := 1; ; n++ {
				cand := fmt.Sprintf("%s_%d", symbol, n)
				if !usedIdents[cand] {
					local = cand
					break
				}
			}
		}
		usedIdents[local] = true
		if local == symbol {
			importsByModule[modPath][symbol] = ""
		} else {
			importsByModule[modPath][symbol] = local
		}
		return local
	}

	addImport := func(fallbackFile, fullType string) string {
		short := shortProtoType(fullType)
		fileName := fallbackFile
		if defFD := msgFiles[fullType]; defFD != nil {
			fileName = defFD.GetName()
		}
		return addModuleImport(fileName, short)
	}

	var eventServices []eventServiceRef
	for _, fd := range req.ProtoFile {
		if _, ok := targetSet[fd.GetName()]; !ok {
			continue
		}
		for _, svc := range fd.Service {
			var svcUnary []unaryRPC
			var svcStreams []streamRPC
			for _, m := range svc.Method {
				if m.GetClientStreaming() && !m.GetServerStreaming() {
					continue
				}
				reqType := addImport(fd.GetName(), m.GetInputType())
				respType := addImport(fd.GetName(), m.GetOutputType())
				qName := qualifiedRPCName(fd.GetPackage(), svc.GetName(), m.GetName())
				if m.GetServerStreaming() {
					svcStreams = append(svcStreams, streamRPC{
						methodName: m.GetName(),
						qualified:  qName,
						reqType:    reqType,
						respType:   respType,
						bidi:       m.GetClientStreaming() && m.GetServerStreaming(),
					})
					continue
				}
				u := unaryRPC{
					methodName: m.GetName(),
					qualified:  qName,
					reqType:    reqType,
					respType:   respType,
				}
				svcUnary = append(svcUnary, u)
				rpcs = append(rpcs, u)
			}
			fullSvc := svc.GetName()
			if fd.GetPackage() != "" {
				fullSvc = fd.GetPackage() + "." + svc.GetName()
			}
			if len(svcUnary) > 0 {
				clientIdent := addModuleImport(fd.GetName(), svc.GetName()+"ClientImpl")
				services = append(services, serviceRef{
					shortName:   svc.GetName(),
					fullName:    fullSvc,
					clientIdent: clientIdent,
					unary:       svcUnary,
				})
			}
			if len(svcStreams) > 0 {
				streamServices = append(streamServices, streamServiceRef{
					shortName: svc.GetName(),
					fullName:  fullSvc,
					methods:   svcStreams,
				})
			}
			if len(svcUnary) > 0 || len(svcStreams) > 0 {
				eventServices = append(eventServices, eventServiceRef{
					shortName: svc.GetName(),
					fullName:  fullSvc,
					unary:     svcUnary,
					streams:   svcStreams,
				})
			}
		}
	}

	shortCounts := make(map[string]int, len(services))
	for _, s := range services {
		shortCounts[s.shortName]++
	}
	for i := range services {
		if shortCounts[services[i].shortName] == 1 {
			services[i].propName = services[i].shortName
		} else {
			services[i].propName = strings.ReplaceAll(services[i].fullName, ".", "_")
		}
	}
	streamShortCounts := make(map[string]int, len(streamServices))
	for _, s := range streamServices {
		streamShortCounts[s.shortName]++
	}
	for i := range streamServices {
		if streamShortCounts[streamServices[i].shortName] == 1 {
			streamServices[i].propName = streamServices[i].shortName
		} else {
			streamServices[i].propName = strings.ReplaceAll(streamServices[i].fullName, ".", "_")
		}
	}
	eventShortCounts := make(map[string]int, len(eventServices))
	for _, s := range eventServices {
		eventShortCounts[s.shortName]++
	}
	for i := range eventServices {
		if eventShortCounts[eventServices[i].shortName] == 1 {
			eventServices[i].propName = eventServices[i].shortName
		} else {
			eventServices[i].propName = strings.ReplaceAll(eventServices[i].fullName, ".", "_")
		}
	}

	var b strings.Builder
	b.WriteString("// Code generated by gapp codegen. DO NOT EDIT.\n\n")
	b.WriteString("import {\n")
	b.WriteString("  Router,\n")
	b.WriteString("  Store,\n")
	b.WriteString("  StoreRegistry,\n")
	b.WriteString("  createRpcProxy,\n")
	b.WriteString("  createRpcTransport,\n")
	if len(streamServices) > 0 {
		b.WriteString("  createRpcWebSocket,\n")
	}
	b.WriteString("  hydratePreloaded,\n")
	b.WriteString("  readInlinePreloads,\n")
	b.WriteString("  type DecoderMap,\n")
	b.WriteString("  type HydratePreloadOptions,\n")
	if len(rpcs) > 0 {
		b.WriteString("  type Result,\n")
	}
	b.WriteString("  type Route,\n")
	b.WriteString("  type RouterOptions,\n")
	b.WriteString("  type RpcDeclaration,\n")
	b.WriteString("  type RpcTransport,\n")
	b.WriteString("  type RpcTransportConfig,\n")
	if len(streamServices) > 0 {
		b.WriteString("  type RpcWebSocket,\n")
		b.WriteString("  type RpcWebSocketConfig,\n")
	}
	b.WriteString("} from \"@gapp/client\";\n")

	for _, mod := range moduleOrder {
		var syms []string
		for sym := range importsByModule[mod] {
			syms = append(syms, sym)
		}
		slices.Sort(syms)
		b.WriteString("import {\n")
		for _, sym := range syms {
			if alias := importsByModule[mod][sym]; alias != "" {
				b.WriteString("  " + sym + " as " + alias + ",\n")
			} else {
				b.WriteString("  " + sym + ",\n")
			}
		}
		b.WriteString("} from \"" + mod + ".js\";\n")
	}

	if len(rpcs) > 0 {
		var methodLiterals []string
		for _, r := range rpcs {
			methodLiterals = append(methodLiterals, fmt.Sprintf("%q", r.qualified))
		}
		b.WriteString("\nexport type RpcMethod = " + strings.Join(methodLiterals, " | ") + ";\n")
	} else {
		b.WriteString("\nexport type RpcMethod = never;\n")
	}
	b.WriteString("export type AppRpcDeclaration = RpcDeclaration<RpcMethod>;\n")
	b.WriteString("export type AppClientConfig = Partial<RpcTransportConfig>;\n")
	b.WriteString("export type AppClient = ReturnType<typeof createClient>;\n")
	b.WriteString("export type AppRouterOptions = Omit<RouterOptions, \"rpc\" | \"registry\"> & {\n")
	b.WriteString("  client: AppClient;\n")
	b.WriteString("};\n")
	if len(streamServices) > 0 {
		b.WriteString("export type StreamOptions<In, Out> = Omit<RpcWebSocketConfig<In, Out>, \"url\" | \"encode\" | \"decode\"> & {\n")
		b.WriteString("  url?: string | (() => string);\n")
		b.WriteString("};\n")
	}
	for _, es := range eventServices {
		var variants []string
		for _, u := range es.unary {
			variants = append(variants, fmt.Sprintf(
				"  | { service?: %q; method: %q; fullMethod?: %q; request: %s; result: Result<%s, Error> }",
				es.fullName, u.methodName, u.qualified, u.reqType, u.respType,
			))
		}
		for _, sm := range es.streams {
			if sm.bidi {
				variants = append(variants, fmt.Sprintf(
					"  | { service: %q; method: %q; fullMethod: %q; result: { ok: true; value: %s } }",
					es.fullName, sm.methodName, sm.qualified, sm.respType,
				))
			} else {
				variants = append(variants, fmt.Sprintf(
					"  | { service: %q; method: %q; fullMethod: %q; request: %s; result: { ok: true; value: %s } }",
					es.fullName, sm.methodName, sm.qualified, sm.reqType, sm.respType,
				))
			}
		}
		b.WriteString(fmt.Sprintf("export type %sRpcEvent =\n%s;\n", es.propName, strings.Join(variants, "\n")))
	}

	b.WriteString("\nconst CLIENT_INTERNAL = Symbol(\"gapp.clientInternal\");\n")

	b.WriteString("\nexport const requestDecoders: DecoderMap = {\n")
	for _, r := range rpcs {
		b.WriteString(fmt.Sprintf("  %q: (bytes) => %s.decode(bytes),\n", r.qualified, r.reqType))
	}
	b.WriteString("};\n\nexport const responseDecoders: DecoderMap = {\n")
	for _, r := range rpcs {
		b.WriteString(fmt.Sprintf("  %q: (bytes) => %s.decode(bytes),\n", r.qualified, r.respType))
	}
	b.WriteString("};\n\nexport function readInline(\n")
	b.WriteString("  options?: Omit<HydratePreloadOptions, \"router\">,\n")
	b.WriteString(") {\n")
	b.WriteString("  return readInlinePreloads(requestDecoders, responseDecoders, options);\n")
	b.WriteString("}\n")

	if len(streamServices) > 0 {
		b.WriteString("\nfunction deriveWsUrl(rpcUrl: string | (() => string), qualifiedMethod: string): string {\n")
		b.WriteString("  const raw = typeof rpcUrl === \"function\" ? rpcUrl() : rpcUrl;\n")
		b.WriteString("  const base = raw.replace(/\\/+$/, \"\").replace(/\\/rpc$/, \"\");\n")
		b.WriteString("  if (base.startsWith(\"https://\")) return \"wss://\" + base.slice(8) + \"/ws/\" + qualifiedMethod;\n")
		b.WriteString("  if (base.startsWith(\"http://\")) return \"ws://\" + base.slice(7) + \"/ws/\" + qualifiedMethod;\n")
		b.WriteString("  if (typeof location !== \"undefined\") {\n")
		b.WriteString("    const proto = location.protocol === \"https:\" ? \"wss://\" : \"ws://\";\n")
		b.WriteString("    return proto + location.host + base + \"/ws/\" + qualifiedMethod;\n")
		b.WriteString("  }\n")
		b.WriteString("  return base + \"/ws/\" + qualifiedMethod;\n")
		b.WriteString("}\n")
	}

	b.WriteString("\n/** Creates an isolated gapp client owning its transport, typed rpc/streams, and store registration. */\n")
	b.WriteString("export function createClient(config?: AppClientConfig | RpcTransport) {\n")
	b.WriteString("  const registry = new StoreRegistry();\n")
	b.WriteString("  const isTransport = Boolean(config && \"request\" in config && typeof config.request === \"function\");\n")
	b.WriteString("  const transport: RpcTransport = isTransport\n")
	b.WriteString("    ? (config as RpcTransport)\n")
	b.WriteString("    : createRpcTransport({ url: \"/rpc\", ...(config as AppClientConfig | undefined) });\n")
	if len(streamServices) > 0 {
		b.WriteString("  const clientCfg = isTransport ? undefined : (config as AppClientConfig | undefined);\n")
		b.WriteString("  const rpcUrl: string | (() => string) = clientCfg?.url !== undefined ? clientCfg.url : \"/rpc\";\n")
		b.WriteString("  const defaultAuthToken = clientCfg?.authToken;\n")
		b.WriteString("  const defaultOnUnauthorized = clientCfg?.onUnauthorized;\n")
	}

	if len(services) > 0 {
		b.WriteString("\n  const serviceClients = {\n")
		for _, s := range services {
			b.WriteString(fmt.Sprintf("    %q: createRpcProxy(new %s(transport), { registry }),\n", s.fullName, s.clientIdent))
		}
		b.WriteString("  };\n\n  const rpc = {\n")
		for _, s := range services {
			b.WriteString(fmt.Sprintf("    %s: serviceClients[%q],\n", s.propName, s.fullName))
		}
		b.WriteString("  };\n")
	} else {
		b.WriteString("\n  const serviceClients = {};\n  const rpc = {};\n")
	}

	if len(streamServices) > 0 {
		b.WriteString("\n  const streams = {\n")
		for _, ss := range streamServices {
			b.WriteString(fmt.Sprintf("    %s: {\n", ss.propName))
			for _, m := range ss.methods {
				if m.bidi {
					b.WriteString(fmt.Sprintf("      %s(options?: StreamOptions<%s, %s>): RpcWebSocket<%s, %s> {\n", m.methodName, m.respType, m.reqType, m.respType, m.reqType))
					b.WriteString("        const { url, authToken, onUnauthorized, onMessage, ...rest } = options ?? {};\n")
					b.WriteString(fmt.Sprintf("        return createRpcWebSocket<%s, %s>({\n", m.respType, m.reqType))
					b.WriteString("          ...rest,\n")
					b.WriteString("          authToken: authToken ?? defaultAuthToken,\n")
					b.WriteString("          onUnauthorized: onUnauthorized ?? defaultOnUnauthorized,\n")
					b.WriteString(fmt.Sprintf("          url: url ?? (() => deriveWsUrl(rpcUrl, %q)),\n", m.qualified))
					b.WriteString(fmt.Sprintf("          encode: (msg) => %s.encode(%s.fromPartial(msg)).finish(),\n", m.reqType, m.reqType))
					b.WriteString(fmt.Sprintf("          decode: (bytes) => %s.decode(bytes),\n", m.respType))
					b.WriteString("          onMessage: (msg) => {\n")
					b.WriteString(fmt.Sprintf("            registry.dispatchRpc({ service: %q, method: %q, fullMethod: %q, result: { ok: true, value: msg } });\n", ss.fullName, m.methodName, m.qualified))
					b.WriteString("            onMessage?.(msg);\n")
					b.WriteString("          },\n")
					b.WriteString("        });\n")
					b.WriteString("      },\n")
				} else {
					b.WriteString(fmt.Sprintf("      %s(request: Partial<%s> = {}, options?: StreamOptions<%s, %s>): RpcWebSocket<%s, %s> {\n", m.methodName, m.reqType, m.respType, m.reqType, m.respType, m.reqType))
					b.WriteString("        const { url, authToken, onUnauthorized, onOpen, onMessage, ...rest } = options ?? {};\n")
					b.WriteString(fmt.Sprintf("        const initMsg = %s.fromPartial(request);\n", m.reqType))
					b.WriteString(fmt.Sprintf("        const ws = createRpcWebSocket<%s, %s>({\n", m.respType, m.reqType))
					b.WriteString("          ...rest,\n")
					b.WriteString("          authToken: authToken ?? defaultAuthToken,\n")
					b.WriteString("          onUnauthorized: onUnauthorized ?? defaultOnUnauthorized,\n")
					b.WriteString(fmt.Sprintf("          url: url ?? (() => deriveWsUrl(rpcUrl, %q)),\n", m.qualified))
					b.WriteString(fmt.Sprintf("          encode: (msg) => %s.encode(%s.fromPartial(msg)).finish(),\n", m.reqType, m.reqType))
					b.WriteString(fmt.Sprintf("          decode: (bytes) => %s.decode(bytes),\n", m.respType))
					b.WriteString("          onOpen: (info) => {\n")
					b.WriteString("            ws.send(initMsg);\n")
					b.WriteString("            onOpen?.(info);\n")
					b.WriteString("          },\n")
					b.WriteString("          onMessage: (msg) => {\n")
					b.WriteString(fmt.Sprintf("            registry.dispatchRpc({ service: %q, method: %q, fullMethod: %q, request: initMsg, result: { ok: true, value: msg } });\n", ss.fullName, m.methodName, m.qualified))
					b.WriteString("            onMessage?.(msg);\n")
					b.WriteString("          },\n")
					b.WriteString("        });\n")
					b.WriteString("        return ws;\n")
					b.WriteString("      },\n")
				}
			}
			b.WriteString("    },\n")
		}
		b.WriteString("  };\n")
	}

	b.WriteString("\n  return {\n")
	b.WriteString("    rpc,\n")
	if len(streamServices) > 0 {
		b.WriteString("    streams,\n")
	}
	b.WriteString("    register: <S extends Store<any, any, any, any>>(store: S): S => registry.register(store),\n")
	b.WriteString("    unregister: (store: Store<any, any, any, any>): void => registry.unregister(store),\n")
	b.WriteString("    [CLIENT_INTERNAL]: { registry, serviceClients },\n")
	b.WriteString("  };\n")
	b.WriteString("}\n\nexport function createRouter<Metadata>(\n")
	b.WriteString("  routes: Route<any, Metadata>[],\n")
	b.WriteString("  options: AppRouterOptions,\n")
	b.WriteString("): Router<Metadata> {\n")
	b.WriteString("  const { client, ...rest } = options;\n")
	b.WriteString("  const { registry, serviceClients } = client[CLIENT_INTERNAL];\n")
	if len(services) > 0 {
		b.WriteString("  return new Router(routes, { ...rest, registry, rpc: serviceClients });\n")
	} else {
		b.WriteString("  void serviceClients;\n")
		b.WriteString("  return new Router(routes, { ...rest, registry });\n")
	}
	b.WriteString("}\n\nexport function hydrate(\n")
	b.WriteString("  client: AppClient,\n")
	b.WriteString("  router?: { loadInitial(): Promise<void> },\n")
	b.WriteString("  options?: Omit<HydratePreloadOptions, \"router\">,\n")
	b.WriteString(") {\n")
	b.WriteString("  return hydratePreloaded(client[CLIENT_INTERNAL].registry, requestDecoders, responseDecoders, { ...options, router });\n")
	b.WriteString("}\n")
	return b.String()
}

func shortProtoType(fullName string) string {
	if idx := strings.LastIndex(fullName, "."); idx != -1 {
		return fullName[idx+1:]
	}
	return fullName
}

// FindProtoFiles returns all .proto file paths relative to dir, sorted.
func FindProtoFiles(dir string) ([]string, error) {
	var files []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.HasSuffix(d.Name(), ".proto") {
			rel, err := filepath.Rel(dir, path)
			if err != nil {
				return err
			}
			files = append(files, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.Sort(files)
	return files, nil
}

// CleanStaleGenerated removes generated files in dir matching suffixes that are not in keepSet.
// Only removes files carrying a "Code generated" header so hand-written files are never touched.
func CleanStaleGenerated(dir string, suffixes []string, keepSet map[string]struct{}) error {
	return filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		matched := false
		for _, suf := range suffixes {
			if strings.HasSuffix(d.Name(), suf) {
				matched = true
				break
			}
		}
		if !matched {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return nil
		}
		if _, keep := keepSet[filepath.ToSlash(rel)]; keep {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		head := string(data[:min(len(data), 256)])
		if strings.Contains(head, "Code generated") {
			_ = os.Remove(path)
		}
		return nil
	})
}
