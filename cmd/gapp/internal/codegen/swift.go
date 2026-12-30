package codegen

import (
	"fmt"
	"slices"
	"strings"
	"unicode"

	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/pluginpb"
)

// SwiftOptions configures Swift service & Identifiable codegen.
type SwiftOptions struct {
	// Visibility matches protoc-gen-swift's Visibility option: "public" (default), "internal", or "package".
	Visibility string
	// IdentityFields maps proto full message names (e.g. "cards.MatchSummary") to scalar field names (e.g. "match_id").
	IdentityFields map[string]string
}

// ParseSwiftVisibility extracts the Swift access level from protoc-gen-swift options (default "public").
func ParseSwiftVisibility(opts string) string {
	for _, part := range strings.Split(opts, ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if ok && strings.EqualFold(strings.TrimSpace(k), "Visibility") {
			switch strings.ToLower(strings.TrimSpace(v)) {
			case "internal":
				return "internal"
			case "package":
				return "package"
			case "public":
				return "public"
			}
		}
	}
	return "public"
}

// GenerateSwiftService generates GappService.swift with typed Sendable async client structs
// matching configured Swift visibility, plus Identifiable conformances (automatic for `id`, validated for IdentityFields).
func GenerateSwiftService(req *pluginpb.CodeGeneratorRequest, protoFiles []string, opts ...SwiftOptions) (string, error) {
	var opt SwiftOptions
	if len(opts) > 0 {
		opt = opts[0]
	}
	vis := strings.ToLower(strings.TrimSpace(opt.Visibility))
	switch vis {
	case "", "public":
		vis = "public"
	case "internal", "package":
	default:
		return "", fmt.Errorf("unsupported Swift visibility %q (expected public, internal, or package)", opt.Visibility)
	}

	targetSet := make(map[string]struct{}, len(protoFiles))
	for _, f := range protoFiles {
		targetSet[f] = struct{}{}
	}
	msgFiles, msgDescs := indexMessages(req)

	// Validate configured identityFields up front so bad config fails codegen immediately
	customIdent := make(map[string]string, len(opt.IdentityFields)) // ".pkg.Msg" -> fieldName
	for rawMsg, fieldName := range opt.IdentityFields {
		full := rawMsg
		if !strings.HasPrefix(full, ".") {
			full = "." + full
		}
		desc, ok := msgDescs[full]
		if !ok {
			return "", fmt.Errorf("identityFields: unknown proto message %q", rawMsg)
		}
		f := findProtoField(desc, fieldName)
		if f == nil {
			return "", fmt.Errorf("identityFields: message %q has no field %q", rawMsg, fieldName)
		}
		if _, ok := swiftIdentifiableFieldType(f); !ok {
			return "", fmt.Errorf("identityFields: field %s.%s is not a non-repeated Hashable scalar/string", rawMsg, fieldName)
		}
		customIdent[full] = fieldName
	}

	type swiftMethod struct {
		protoName string
		swiftName string
		inType    string
		outType   string
		streaming bool
		bidi      bool
	}
	type swiftService struct {
		name        string
		fullService string
		methods     []swiftMethod
	}
	type identifiableDecl struct {
		swiftType string
		fieldProp string // empty when literal `id`
		fieldType string
	}

	var services []swiftService
	var identDecls []identifiableDecl
	seenIdent := make(map[string]struct{})

	for _, fd := range req.ProtoFile {
		if _, ok := targetSet[fd.GetName()]; !ok {
			continue
		}
		pkgPrefix := "."
		if pkg := fd.GetPackage(); pkg != "" {
			pkgPrefix = "." + pkg + "."
		}
		prefix := swiftFilePrefix(fd)
		for _, m := range fd.MessageType {
			full := pkgPrefix + m.GetName()
			swiftType := prefix + m.GetName()
			if _, dup := seenIdent[swiftType]; dup {
				continue
			}
			if customField, hasCustom := customIdent[full]; hasCustom {
				f := findProtoField(m, customField)
				ft, _ := swiftIdentifiableFieldType(f)
				prop := ""
				if customField != "id" {
					prop = protoFieldToSwiftName(customField)
				}
				seenIdent[swiftType] = struct{}{}
				identDecls = append(identDecls, identifiableDecl{
					swiftType: swiftType,
					fieldProp: prop,
					fieldType: ft,
				})
			} else if f := findProtoField(m, "id"); f != nil {
				if _, ok := swiftIdentifiableFieldType(f); ok {
					seenIdent[swiftType] = struct{}{}
					identDecls = append(identDecls, identifiableDecl{swiftType: swiftType})
				}
			}
		}

		for _, svc := range fd.Service {
			fullSvc := svc.GetName()
			if pkg := fd.GetPackage(); pkg != "" {
				fullSvc = pkg + "." + svc.GetName()
			}
			ss := swiftService{name: svc.GetName(), fullService: fullSvc}
			for _, m := range svc.Method {
				if m.GetClientStreaming() && !m.GetServerStreaming() {
					continue
				}
				ss.methods = append(ss.methods, swiftMethod{
					protoName: m.GetName(),
					swiftName: toLowerCamel(m.GetName()),
					inType:    swiftProtoType(m.GetInputType(), msgFiles, fd.GetPackage()),
					outType:   swiftProtoType(m.GetOutputType(), msgFiles, fd.GetPackage()),
					streaming: m.GetServerStreaming(),
					bidi:      m.GetClientStreaming() && m.GetServerStreaming(),
				})
			}
			if len(ss.methods) > 0 {
				services = append(services, ss)
			}
		}
	}

	var b strings.Builder
	b.WriteString("// Code generated by gapp codegen. DO NOT EDIT.\n\n")
	b.WriteString("import Foundation\n")
	b.WriteString("import Gapp\n")
	b.WriteString("import SwiftProtobuf\n")

	for _, svc := range services {
		b.WriteString(fmt.Sprintf("\n%s enum %sRpcEvent: GappRpcEventConvertible, @unchecked Sendable {\n", vis, svc.name))
		for _, m := range svc.methods {
			if !m.streaming {
				b.WriteString(fmt.Sprintf("    case %s(request: %s, result: Result<%s, Error>)\n", m.swiftName, m.inType, m.outType))
			} else {
				b.WriteString(fmt.Sprintf("    case %s(message: %s)\n", m.swiftName, m.outType))
			}
		}
		b.WriteString(fmt.Sprintf("\n    %s static func handles(method: String) -> Bool {\n", vis))
		b.WriteString("        switch method {\n")
		var cases []string
		for _, m := range svc.methods {
			cases = append(cases, fmt.Sprintf("%q", svc.fullService+"/"+m.protoName))
		}
		b.WriteString("        case " + strings.Join(cases, ", ") + ":\n")
		b.WriteString("            return true\n")
		b.WriteString("        default:\n")
		b.WriteString("            return false\n")
		b.WriteString("        }\n")
		b.WriteString("    }\n")
		b.WriteString(fmt.Sprintf("\n    %s init?(gappEvent: GappRpcEvent) {\n", vis))
		b.WriteString("        switch gappEvent.method {\n")
		for _, m := range svc.methods {
			qualified := svc.fullService + "/" + m.protoName
			b.WriteString(fmt.Sprintf("        case %q:\n", qualified))
			if !m.streaming {
				b.WriteString(fmt.Sprintf("            guard let req = gappEvent.request as? %s else { return nil }\n", m.inType))
				b.WriteString("            switch gappEvent.result {\n")
				b.WriteString("            case .success(let raw):\n")
				b.WriteString(fmt.Sprintf("                guard let resp = raw as? %s else { return nil }\n", m.outType))
				b.WriteString(fmt.Sprintf("                self = .%s(request: req, result: .success(resp))\n", m.swiftName))
				b.WriteString("            case .failure(let err):\n")
				b.WriteString(fmt.Sprintf("                self = .%s(request: req, result: .failure(err))\n", m.swiftName))
				b.WriteString("            }\n")
			} else {
				b.WriteString(fmt.Sprintf("            guard case .success(let raw) = gappEvent.result, let msg = raw as? %s else { return nil }\n", m.outType))
				b.WriteString(fmt.Sprintf("            self = .%s(message: msg)\n", m.swiftName))
			}
		}
		b.WriteString("        default:\n")
		b.WriteString("            return nil\n")
		b.WriteString("        }\n")
		b.WriteString("    }\n")
		b.WriteString("}\n")

		b.WriteString(fmt.Sprintf("\n%s struct %sClient: Sendable {\n", vis, svc.name))
		b.WriteString(fmt.Sprintf("    %s let client: GappClient\n\n", vis))
		b.WriteString(fmt.Sprintf("    %s init(client: GappClient) {\n", vis))
		b.WriteString("        self.client = client\n")
		b.WriteString("    }\n")
		for _, m := range svc.methods {
			qualified := svc.fullService + "/" + m.protoName
			if !m.streaming {
				b.WriteString(fmt.Sprintf(
					"\n    %s func %s(\n        _ request: %s = .init(),\n        options: GappCallOptions = .init()\n    ) async throws -> %s {\n",
					vis, m.swiftName, m.inType, m.outType,
				))
				b.WriteString(fmt.Sprintf("        return try await client.call(%q, request: request, options: options)\n", qualified))
				b.WriteString("    }\n")
			} else if m.bidi {
				b.WriteString("\n    #if !canImport(FoundationNetworking)\n")
				b.WriteString(fmt.Sprintf(
					"    %s func %s(\n        handshakeTimeoutMs: Int = 10_000,\n        pingIntervalMs: Int = 15_000,\n        pingTimeoutMs: Int = 4_000,\n        reconnect: Bool = true,\n        maxReconnectAttempts: Int? = nil,\n        backoffMs: Int = 500,\n        maxBackoffMs: Int = 15_000,\n        jitter: Double = 0.5,\n        onOpen: (@Sendable (GappWebSocket<%s, %s>, Bool) -> Void)? = nil,\n        onMessage: (@Sendable (%s) -> Void)? = nil,\n        onClose: (@Sendable (URLSessionWebSocketTask.CloseCode, String?) -> Void)? = nil,\n        onStateChange: (@Sendable (GappWebSocketState) -> Void)? = nil,\n        onError: (@Sendable (Error) -> Void)? = nil\n    ) -> GappWebSocket<%s, %s> {\n",
					vis, m.swiftName, m.outType, m.inType, m.outType, m.outType, m.inType,
				))
				b.WriteString(fmt.Sprintf(
					"        return client.webSocket(%q, handshakeTimeoutMs: handshakeTimeoutMs, pingIntervalMs: pingIntervalMs, pingTimeoutMs: pingTimeoutMs, reconnect: reconnect, maxReconnectAttempts: maxReconnectAttempts, backoffMs: backoffMs, maxBackoffMs: maxBackoffMs, jitter: jitter, onOpen: onOpen, onMessage: onMessage, onClose: onClose, onStateChange: onStateChange, onError: onError)\n",
					qualified,
				))
				b.WriteString("    }\n    #endif\n")
			} else {
				b.WriteString("\n    #if !canImport(FoundationNetworking)\n")
				b.WriteString(fmt.Sprintf(
					"    %s func %s(\n        _ request: %s = .init(),\n        handshakeTimeoutMs: Int = 10_000,\n        pingIntervalMs: Int = 15_000,\n        pingTimeoutMs: Int = 4_000,\n        reconnect: Bool = true,\n        maxReconnectAttempts: Int? = nil,\n        backoffMs: Int = 500,\n        maxBackoffMs: Int = 15_000,\n        jitter: Double = 0.5,\n        onOpen: (@Sendable (GappWebSocket<%s, %s>, Bool) -> Void)? = nil,\n        onMessage: (@Sendable (%s) -> Void)? = nil,\n        onClose: (@Sendable (URLSessionWebSocketTask.CloseCode, String?) -> Void)? = nil,\n        onStateChange: (@Sendable (GappWebSocketState) -> Void)? = nil,\n        onError: (@Sendable (Error) -> Void)? = nil\n    ) -> GappWebSocket<%s, %s> {\n",
					vis, m.swiftName, m.inType, m.outType, m.inType, m.outType, m.outType, m.inType,
				))
				b.WriteString(fmt.Sprintf(
					"        return client.webSocket(%q, initialMessage: request, handshakeTimeoutMs: handshakeTimeoutMs, pingIntervalMs: pingIntervalMs, pingTimeoutMs: pingTimeoutMs, reconnect: reconnect, maxReconnectAttempts: maxReconnectAttempts, backoffMs: backoffMs, maxBackoffMs: maxBackoffMs, jitter: jitter, onOpen: onOpen, onMessage: onMessage, onClose: onClose, onStateChange: onStateChange, onError: onError)\n",
					qualified,
				))
				b.WriteString("    }\n    #endif\n")
			}
		}
		b.WriteString("}\n")
	}

	if len(identDecls) > 0 {
		slices.SortFunc(identDecls, func(a, b identifiableDecl) int {
			return strings.Compare(a.swiftType, b.swiftType)
		})
		b.WriteString("\n")
		for _, d := range identDecls {
			if d.fieldProp == "" {
				b.WriteString(fmt.Sprintf("extension %s: Identifiable {}\n", d.swiftType))
			} else {
				b.WriteString(fmt.Sprintf("extension %s: Identifiable { %s var id: %s { %s } }\n", d.swiftType, vis, d.fieldType, d.fieldProp))
			}
		}
	}

	return b.String(), nil
}

func findProtoField(m *descriptorpb.DescriptorProto, name string) *descriptorpb.FieldDescriptorProto {
	for _, f := range m.Field {
		if f.GetName() == name {
			return f
		}
	}
	return nil
}

// swiftIdentifiableFieldType returns the Swift scalar type if f is a non-repeated Hashable field.
func swiftIdentifiableFieldType(f *descriptorpb.FieldDescriptorProto) (string, bool) {
	if f.GetLabel() == descriptorpb.FieldDescriptorProto_LABEL_REPEATED {
		return "", false
	}
	if f.OneofIndex != nil && !f.GetProto3Optional() {
		return "", false
	}
	switch f.GetType() {
	case descriptorpb.FieldDescriptorProto_TYPE_STRING:
		return "String", true
	case descriptorpb.FieldDescriptorProto_TYPE_INT32,
		descriptorpb.FieldDescriptorProto_TYPE_SINT32,
		descriptorpb.FieldDescriptorProto_TYPE_SFIXED32:
		return "Int32", true
	case descriptorpb.FieldDescriptorProto_TYPE_INT64,
		descriptorpb.FieldDescriptorProto_TYPE_SINT64,
		descriptorpb.FieldDescriptorProto_TYPE_SFIXED64:
		return "Int64", true
	case descriptorpb.FieldDescriptorProto_TYPE_UINT32,
		descriptorpb.FieldDescriptorProto_TYPE_FIXED32:
		return "UInt32", true
	case descriptorpb.FieldDescriptorProto_TYPE_UINT64,
		descriptorpb.FieldDescriptorProto_TYPE_FIXED64:
		return "UInt64", true
	case descriptorpb.FieldDescriptorProto_TYPE_BOOL:
		return "Bool", true
	default:
		return "", false
	}
}

// protoFieldToSwiftName reproduces SwiftProtobuf's snake_case -> lowerCamelCase property naming.
func protoFieldToSwiftName(name string) string {
	parts := strings.Split(name, "_")
	var b strings.Builder
	wordIdx := 0
	for _, part := range parts {
		if part == "" {
			continue
		}
		lower := strings.ToLower(part)
		if wordIdx == 0 {
			b.WriteString(lower)
		} else if lower == "id" || lower == "url" || lower == "http" || lower == "https" {
			b.WriteString(strings.ToUpper(lower))
		} else {
			runes := []rune(lower)
			b.WriteRune(unicode.ToUpper(runes[0]))
			b.WriteString(string(runes[1:]))
		}
		wordIdx++
	}
	out := b.String()
	switch out {
	case "description", "debugDescription", "hashValue":
		return out + "_p"
	}
	return out
}

// swiftFilePrefix matches apple/swift-protobuf's prefix resolution: `option swift_prefix` if set, else package prefix.
func swiftFilePrefix(fd *descriptorpb.FileDescriptorProto) string {
	if fd != nil && fd.GetOptions() != nil && fd.GetOptions().SwiftPrefix != nil {
		return fd.GetOptions().GetSwiftPrefix()
	}
	if fd == nil {
		return ""
	}
	return swiftPkgPrefix(fd.GetPackage())
}

// swiftProtoType maps a full protobuf type name (e.g. ".google.protobuf.Empty" or ".cards.Deck")
// to SwiftProtobuf's generated Swift type name, respecting `option swift_prefix`.
func swiftProtoType(fullName string, msgFiles map[string]*descriptorpb.FileDescriptorProto, fallbackPkg string) string {
	trimmed := strings.TrimPrefix(fullName, ".")
	if strings.HasPrefix(trimmed, "google.protobuf.") {
		return "Google_Protobuf_" + strings.TrimPrefix(trimmed, "google.protobuf.")
	}
	if defFD := msgFiles[fullName]; defFD != nil {
		pkg := defFD.GetPackage()
		rest := trimmed
		if pkg != "" && strings.HasPrefix(trimmed, pkg+".") {
			rest = strings.TrimPrefix(trimmed, pkg+".")
		}
		return swiftFilePrefix(defFD) + rest
	}
	if fallbackPkg != "" && strings.HasPrefix(trimmed, fallbackPkg+".") {
		rest := strings.TrimPrefix(trimmed, fallbackPkg+".")
		return swiftPkgPrefix(fallbackPkg) + rest
	}
	parts := strings.Split(trimmed, ".")
	if len(parts) <= 1 {
		return trimmed
	}
	pkg := strings.Join(parts[:len(parts)-1], ".")
	return swiftPkgPrefix(pkg) + parts[len(parts)-1]
}

// swiftPkgPrefix reproduces apple/swift-protobuf's default package prefixing (snake_case -> UpperCamel_).
func swiftPkgPrefix(pkg string) string {
	if pkg == "" {
		return ""
	}
	var out strings.Builder
	for _, seg := range strings.Split(pkg, ".") {
		for _, word := range strings.Split(seg, "_") {
			if word == "" {
				continue
			}
			runes := []rune(word)
			out.WriteRune(unicode.ToUpper(runes[0]))
			for _, r := range runes[1:] {
				out.WriteRune(r)
			}
		}
		out.WriteByte('_')
	}
	return out.String()
}

func toLowerCamel(s string) string {
	runes := []rune(s)
	if len(runes) == 0 {
		return s
	}
	runes[0] = unicode.ToLower(runes[0])
	return string(runes)
}
