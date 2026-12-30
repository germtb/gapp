package cmd

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/germtb/gapp/cmd/gapp/internal/codegen"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"
)

type headerFlags []string

func (h *headerFlags) String() string { return strings.Join(*h, ", ") }
func (h *headerFlags) Set(val string) error {
	*h = append(*h, val)
	return nil
}

// RunCall invokes a binary protobuf RPC from the CLI using JSON input/output decoded via local .proto files.
// Usage: gapp call [--project .] [--proto proto] [-H "Key: Val"] <base-url> <Service/Method> ['{"field":"val"}']
func RunCall(args []string) error {
	fs := flag.NewFlagSet("call", flag.ContinueOnError)
	projectFlag := fs.String("project", ".", "Project root directory (reads gapp.json if present)")
	protoFlag := fs.String("proto", "", "Proto directory or file path")
	timeoutFlag := fs.Duration("timeout", 15*time.Second, "HTTP request timeout")
	var headers headerFlags
	fs.Var(&headers, "H", "Extra HTTP header (repeatable, e.g. -H 'Authorization: Bearer tok')")

	valueFlags := map[string]bool{"project": true, "proto": true, "timeout": true, "H": true}
	if err := fs.Parse(reorderCallArgs(args, valueFlags)); err != nil {
		return err
	}
	pos := fs.Args()
	if len(pos) < 2 || len(pos) > 3 {
		return fmt.Errorf("usage: gapp call [--project dir] [--proto path] [-H 'Key: Val'] <base-url> <Service/Method> [json-body]")
	}

	baseURL := strings.TrimSuffix(strings.TrimRight(pos[0], "/"), "/rpc")
	methodRef := strings.TrimPrefix(pos[1], "/")
	jsonBody := "{}"
	if len(pos) == 3 && strings.TrimSpace(pos[2]) != "" {
		jsonBody = pos[2]
	}

	layout, err := loadProjectLayout(*projectFlag)
	if err != nil {
		return err
	}
	protoPath := layout.Proto
	if *protoFlag != "" {
		protoPath = *protoFlag
	}

	methodDesc, err := resolveProtoMethod(protoPath, methodRef)
	if err != nil {
		return err
	}

	reqMsg := dynamicpb.NewMessage(methodDesc.Input())
	if err := protojson.Unmarshal([]byte(jsonBody), reqMsg); err != nil {
		return fmt.Errorf("invalid JSON request for %s: %w", methodRef, err)
	}
	reqBytes, err := proto.Marshal(reqMsg)
	if err != nil {
		return fmt.Errorf("encoding protobuf request: %w", err)
	}

	endpoint := baseURL + "/rpc/" + methodRef
	httpReq, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(reqBytes))
	if err != nil {
		return err
	}
	httpReq.Header.Set("Content-Type", "application/x-protobuf")
	for _, h := range headers {
		k, v, ok := strings.Cut(h, ":")
		if !ok {
			return fmt.Errorf("invalid header %q (expected 'Key: Value')", h)
		}
		httpReq.Header.Add(strings.TrimSpace(k), strings.TrimSpace(v))
	}

	client := &http.Client{Timeout: *timeoutFlag}
	resp, err := client.Do(httpReq)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	respBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var pretty bytes.Buffer
		if json.Indent(&pretty, respBytes, "", "  ") == nil {
			fmt.Fprintln(os.Stderr, pretty.String())
		} else {
			fmt.Fprintln(os.Stderr, strings.TrimSpace(string(respBytes)))
		}
		return fmt.Errorf("HTTP %d %s", resp.StatusCode, http.StatusText(resp.StatusCode))
	}

	respMsg := dynamicpb.NewMessage(methodDesc.Output())
	if err := proto.Unmarshal(respBytes, respMsg); err != nil {
		return fmt.Errorf("decoding protobuf response: %w", err)
	}
	outJSON, err := protojson.MarshalOptions{
		Multiline: true,
		Indent:    "  ",
	}.Marshal(respMsg)
	if err != nil {
		return err
	}
	fmt.Println(string(outJSON))
	return nil
}

func reorderCallArgs(args []string, valueFlags map[string]bool) []string {
	flags := make([]string, 0, len(args))
	pos := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			pos = append(pos, args[i:]...)
			break
		}
		if strings.HasPrefix(arg, "-") && arg != "-" {
			name := strings.TrimLeft(arg, "-")
			name, _, hasEq := strings.Cut(name, "=")
			flags = append(flags, arg)
			if !hasEq && valueFlags[name] && i+1 < len(args) {
				i++
				flags = append(flags, args[i])
			}
			continue
		}
		pos = append(pos, arg)
	}
	return append(flags, pos...)
}

func resolveProtoMethod(protoPath, methodRef string) (protoreflect.MethodDescriptor, error) {
	info, err := os.Stat(protoPath)
	if err != nil {
		return nil, fmt.Errorf("proto path %q: %w", protoPath, err)
	}
	var protoDir string
	var protoFiles []string
	if info.IsDir() {
		protoDir = protoPath
		protoFiles, err = codegen.FindProtoFiles(protoDir)
		if err != nil {
			return nil, err
		}
	} else {
		protoDir = filepath.Dir(protoPath)
		protoFiles = []string{filepath.Base(protoPath)}
	}
	if len(protoFiles) == 0 {
		return nil, fmt.Errorf("no .proto files found in %s", protoDir)
	}

	req, err := codegen.CompileProtos(protoDir, protoFiles)
	if err != nil {
		return nil, err
	}
	files, err := protodesc.NewFiles(&descriptorpb.FileDescriptorSet{File: req.ProtoFile})
	if err != nil {
		return nil, err
	}

	svcName, methodName, ok := strings.Cut(methodRef, "/")
	if !ok || svcName == "" || methodName == "" {
		return nil, fmt.Errorf("method must be <Service>/<Method>, got %q", methodRef)
	}

	var svcDesc protoreflect.ServiceDescriptor
	if desc, err := files.FindDescriptorByName(protoreflect.FullName(svcName)); err == nil {
		if s, ok := desc.(protoreflect.ServiceDescriptor); ok {
			svcDesc = s
		}
	}
	if svcDesc == nil {
		files.RangeFiles(func(fd protoreflect.FileDescriptor) bool {
			if s := fd.Services().ByName(protoreflect.Name(svcName)); s != nil {
				svcDesc = s
				return false
			}
			return true
		})
	}
	if svcDesc == nil {
		return nil, fmt.Errorf("service %q not found in %s", svcName, protoPath)
	}
	methodDesc := svcDesc.Methods().ByName(protoreflect.Name(methodName))
	if methodDesc == nil {
		return nil, fmt.Errorf("method %q not found on service %q", methodName, svcName)
	}
	if methodDesc.IsStreamingClient() || methodDesc.IsStreamingServer() {
		return nil, fmt.Errorf("%s is a streaming RPC; gapp call supports unary RPCs only", methodRef)
	}
	return methodDesc, nil
}
