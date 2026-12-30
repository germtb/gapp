//go:build parity

package gapp_test

import (
	"bufio"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// TestCrossLanguageE2EConformance executes the full generated-application matrix:
//
//	{Go server, Rust server} × {generated TypeScript client, generated Swift client}
//
// compiling every target from conformance/app/proto/app.proto via real `gapp codegen`.
func TestCrossLanguageE2EConformance(t *testing.T) {
	repoRoot, err := filepath.Abs(".")
	if err != nil {
		t.Fatal(err)
	}
	appDir := filepath.Join(repoRoot, "conformance", "app")
	protoFile := filepath.Join(appDir, "proto", "app.proto")
	goDir := filepath.Join(appDir, "go-server")
	rustDir := filepath.Join(appDir, "rust-server")
	tsDir := filepath.Join(appDir, "ts-client")
	swiftDir := filepath.Join(appDir, "swift-client")

	// 1. Build real gapp CLI binary
	gappBin := filepath.Join(t.TempDir(), "gapp")
	runCmd(t, filepath.Join(repoRoot, "cmd", "gapp"), nil, "go", "build", "-o", gappBin, ".")

	// 2. Ensure @gapp/client dist is built and ts-client deps installed
	if _, err := os.Stat(filepath.Join(repoRoot, "client", "dist", "index.js")); err != nil {
		runCmd(t, repoRoot, nil, "npm", "run", "build", "--workspace=client")
	}
	if _, err := os.Stat(filepath.Join(tsDir, "node_modules", ".bin", "protoc-gen-ts_proto")); err != nil {
		runCmd(t, tsDir, nil, "npm", "install", "--no-audit", "--no-fund")
	}

	// 3. Ensure protoc-gen-swift is available when swift toolchain is installed
	hasSwift := false
	extraPath := os.Getenv("PATH")
	if _, err := exec.LookPath("swift"); err == nil {
		hasSwift = true
		if _, err := exec.LookPath("protoc-gen-swift"); err != nil {
			runCmd(t, repoRoot, nil, "swift", "build", "--product", "protoc-gen-swift")
			binPath := strings.TrimSpace(runCmdOut(t, repoRoot, nil, "swift", "build", "--product", "protoc-gen-swift", "--show-bin-path"))
			extraPath = binPath + string(os.PathListSeparator) + extraPath
		}
	}
	envWithTools := append(os.Environ(), "PATH="+extraPath)

	// 4. Run real `gapp codegen` via gapp.json for Go + TS (+ Swift when installed) and Rust
	tsGenDir := filepath.Join(tsDir, "src", "generated")
	goGenDir := filepath.Join(goDir, "generated")
	rustGenDir := filepath.Join(rustDir, "src", "generated")
	swiftGenDir := filepath.Join(swiftDir, "Sources", "E2EClient", "Generated")

	writeTempCfg := func(cfg map[string]any) string {
		d := t.TempDir()
		raw, _ := json.Marshal(cfg)
		if err := os.WriteFile(filepath.Join(d, "gapp.json"), raw, 0644); err != nil {
			t.Fatal(err)
		}
		return d
	}

	goClients := map[string]any{
		"web": map[string]any{
			"lang":   "ts",
			"dir":    tsDir,
			"out":    tsGenDir,
			"routes": "",
		},
	}
	if hasSwift {
		goClients["swift"] = map[string]any{
			"lang": "swift",
			"out":  swiftGenDir,
		}
	}
	goCfgDir := writeTempCfg(map[string]any{
		"proto":   protoFile,
		"server":  map[string]any{"lang": "go", "dir": goDir, "out": goGenDir},
		"clients": goClients,
	})
	runCmd(t, tsDir, envWithTools, gappBin, "codegen", "--project", goCfgDir)

	rustCfgDir := writeTempCfg(map[string]any{
		"proto":  protoFile,
		"server": map[string]any{"lang": "rust", "dir": rustDir, "out": rustGenDir},
		"clients": map[string]any{
			"web": map[string]any{"lang": "ts", "dir": tsDir, "out": tsGenDir, "routes": ""},
		},
	})
	runCmd(t, tsDir, envWithTools, gappBin, "codegen", "--project", rustCfgDir)

	// 5. Compile all 4 real targets from generated artifacts
	goServerBin := filepath.Join(t.TempDir(), "e2e-go-server")
	runCmd(t, goDir, envWithTools, "go", "mod", "tidy")
	runCmd(t, goDir, envWithTools, "go", "build", "-o", goServerBin, ".")

	runCmd(t, rustDir, append(envWithTools, "RUSTFLAGS=-D warnings"), "cargo", "build")
	rustServerBin := filepath.Join(rustDir, "target", "debug", "e2e-rust-server")

	tscBin := filepath.Join(tsDir, "node_modules", ".bin", "tsc")
	runCmd(t, tsDir, envWithTools, tscBin, "--noEmit", "false")

	var swiftClientBin string
	if hasSwift {
		runCmd(t, swiftDir, envWithTools, "swift", "build")
		binDir := strings.TrimSpace(runCmdOut(t, swiftDir, envWithTools, "swift", "build", "--show-bin-path"))
		swiftClientBin = filepath.Join(binDir, "E2EClient")
	}

	// 6. Start live Go & Rust HTTP servers and execute every generated client against both
	type serverSpec struct {
		name string
		bin  string
	}
	servers := []serverSpec{
		{name: "go", bin: goServerBin},
		{name: "rust", bin: rustServerBin},
	}

	summaries := make(map[string]map[string]any)
	for _, srv := range servers {
		baseURL, stop := startE2EServer(t, srv.bin)
		defer stop()

		// Run generated TypeScript client
		tsOut := strings.TrimSpace(runCmdOut(t, tsDir, envWithTools, "node", filepath.Join(tsDir, "dist", "runner.js"), baseURL, srv.name+"_ts"))
		summaries[srv.name+"×ts"] = parseSummaryJSON(t, srv.name+"×ts", tsOut)

		// Run generated Swift client (if swift installed)
		if hasSwift {
			swiftOut := strings.TrimSpace(runCmdOut(t, swiftDir, envWithTools, swiftClientBin, baseURL, srv.name+"_swift"))
			summaries[srv.name+"×swift"] = parseSummaryJSON(t, srv.name+"×swift", swiftOut)
		}

		// Verify RPC-level observability recorded canonical registered method names
		observed := fetchObservedMethods(t, baseURL)
		wantMethods := []string{
			"Account/Bootstrap",
			"Account/Register",
			"Account/Login",
			"Account/Logout",
			"Decks/ListDecks",
			"Decks/SaveDeck",
			"Decks/DeleteDeck",
			"Decks/ValidateDeck",
			"Collection/Craft",
			"League/GetActive",
			"Sealed/GetActive",
		}
		seen := make(map[string]bool, len(observed))
		for _, m := range observed {
			seen[m] = true
		}
		for _, want := range wantMethods {
			if !seen[want] {
				t.Errorf("%s server did not observe canonical method %q; saw %v", srv.name, want, observed)
			}
		}
	}

	// 7. Assert ALL matrix cells produced byte-for-byte equivalent canonical state!
	baseline := summaries["go×ts"]
	for cell, got := range summaries {
		if !reflect.DeepEqual(baseline, got) {
			t.Errorf("matrix mismatch %s vs go×ts:\n  go×ts: %+v\n  %s:   %+v", cell, baseline, cell, got)
		}
	}
	t.Logf("All %d E2E matrix cells matched identically: %v", len(summaries), baseline)
}

func startE2EServer(t *testing.T, bin string) (string, func()) {
	t.Helper()
	cmd := exec.Command(bin)
	cmd.Env = append(os.Environ(), "E2E_ADDR=127.0.0.1:0")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("start %s: %v", bin, err)
	}

	readyCh := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			line := sc.Text()
			if after, ok := strings.CutPrefix(line, "READY "); ok {
				readyCh <- strings.TrimSpace(after)
				return
			}
		}
	}()

	var baseURL string
	select {
	case baseURL = <-readyCh:
	case <-time.After(15 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatalf("timeout waiting for %s to print READY", bin)
	}

	return baseURL, func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}
}

func fetchObservedMethods(t *testing.T, baseURL string) []string {
	t.Helper()
	resp, err := http.Get(baseURL + "/debug/observed")
	if err != nil {
		t.Fatalf("GET /debug/observed: %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("unmarshal observed (%s): %v", string(body), err)
	}
	return out
}

func parseSummaryJSON(t *testing.T, label, raw string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatalf("parse summary JSON for %s failed: %v\nraw: %s", label, err, raw)
	}
	return m
}

func runCmd(t *testing.T, dir string, env []string, name string, args ...string) {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	if env != nil {
		cmd.Env = env
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("command %s %v (dir=%s) failed: %v\n%s", name, args, dir, err, string(out))
	}
}

func runCmdOut(t *testing.T, dir string, env []string, name string, args ...string) string {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	if env != nil {
		cmd.Env = env
	}
	out, err := cmd.Output()
	if err != nil {
		var stderr string
		if ee, ok := err.(*exec.ExitError); ok {
			stderr = string(ee.Stderr)
		}
		t.Fatalf("command %s %v (dir=%s) failed: %v\nstderr:\n%s\nstdout:\n%s", name, args, dir, err, stderr, string(out))
	}
	return string(out)
}
