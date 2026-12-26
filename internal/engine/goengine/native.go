//go:build wazero_goengine && linux && amd64 && cgo

package goengine

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"plugin"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"

	"github.com/tetratelabs/wazero/internal/wasm"
)

const compilerVersion = "go1.27.5"

//go:embed compiler/ir.go
var adapterSource string

//go:embed compiler/guest.go
var guestSource string

//go:embed plan.go
var planSource string

// Go plugins cannot be unloaded or reloaded under a duplicate package path.
// Cache only their immutable entry points across engines. The engine's own
// cache bounds the lifetime of all module metadata and host bindings.
var plugins sync.Map // SHA-256 of the compiler input -> *nativeBuild

type nativeBuild struct {
	done  chan struct{}
	funcs []nativeFunc
	err   error
}

func compileNative(ctx context.Context, plans []functionPlan) ([]nativeFunc, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(plans) == 0 {
		return nil, nil
	}
	input := compilerInput{Functions: plans}
	for op := range input.Names {
		input.Names[op] = wasm.InstructionName(byte(op))
	}
	data, err := json.Marshal(input)
	if err != nil {
		return nil, fmt.Errorf("goengine: encode plans: %w", err)
	}
	id := sha256.Sum256(data)
	for {
		b := &nativeBuild{done: make(chan struct{})}
		if entry, loaded := plugins.LoadOrStore(id, b); loaded {
			other := entry.(*nativeBuild)
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-other.done:
				// Independent callers can outlive the first compiler's context.
				if errors.Is(other.err, context.Canceled) || errors.Is(other.err, context.DeadlineExceeded) {
					continue
				}
				return other.funcs, other.err
			}
		}
		b.funcs, b.err = buildPlugin(ctx, fmt.Sprintf("wazero/goengine/p%x", id), data, len(plans))
		if b.err != nil {
			plugins.Delete(id)
		}
		close(b.done)
		return b.funcs, b.err
	}
}

// buildPlugin owns a private workspace. Only the loaded code survives return.
// The compiler runs in its own process because cmd/compile uses package globals
// and may call os.Exit on malformed IR or an incompatible toolchain.
func buildPlugin(ctx context.Context, pkg string, data []byte, count int) ([]nativeFunc, error) {
	if runtime.Version() != compilerVersion {
		return nil, fmt.Errorf("goengine: need host built with %s, got %s", compilerVersion, runtime.Version())
	}
	dir, err := os.MkdirTemp("", "wazero-goengine-")
	if err != nil {
		return nil, fmt.Errorf("goengine: workspace: %w", err)
	}
	defer os.RemoveAll(dir)

	run := func(stage, name string, args ...string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, name, args...)
		cmd.Dir = dir
		cmd.Env = append(cmd.Environ(), "GOENV=off", "GOWORK=off", "GOFLAGS=", "GOTOOLCHAIN=local", "CGO_ENABLED=1")
		if name == "go" {
			cmd.Env = append(cmd.Env, "GOPROXY=off")
		}
		out, err := cmd.CombinedOutput()
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, fmt.Errorf("goengine: %s: %w\n%s", stage, err, out)
		}
		return out, nil
	}
	env, err := run("locate toolchain", "go", "env", "-json", "GOVERSION", "GOROOT", "GOTOOLDIR")
	if err != nil {
		return nil, err
	}
	var tool struct{ GOVERSION, GOROOT, GOTOOLDIR string }
	if err = json.Unmarshal(env, &tool); err != nil {
		return nil, fmt.Errorf("goengine: go env: %w", err)
	}
	if tool.GOVERSION != compilerVersion {
		return nil, fmt.Errorf("goengine: need %s on PATH, got %s", compilerVersion, tool.GOVERSION)
	}
	if err = writeOverlay(dir, tool.GOROOT); err != nil {
		return nil, fmt.Errorf("goengine: compiler overlay: %w", err)
	}
	compiler := filepath.Join(dir, "compile")
	if _, err = run("build compiler", "go", "build", "-pgo=off", "-ldflags=-s -w", "-overlay=overlay.json", "-o", compiler, "cmd/compile"); err != nil {
		return nil, err
	}
	// Plugins and the host must agree on shared packages and instrumentation.
	list := []string{"list", "-export", "-deps", "-buildmode=plugin", "-f", "{{if .Export}}packagefile {{.ImportPath}}={{.Export}}{{end}}"}
	packages := []string{"math/bits", "runtime", "runtime/cgo"}
	tools := []string{"-installsuffix", "dynlink"}
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, opt := range info.Settings {
			switch {
			case opt.Key == "-race" && opt.Value == "true":
				list = append(list, "-race")
				packages = append(packages, "runtime/race")
				tools = []string{"-installsuffix", "race_dynlink", "-race"}
			case opt.Key == "-trimpath" && opt.Value == "true":
				list = append(list, "-trimpath")
			}
		}
	}
	list = append(list, packages...)
	cfg, err := run("locate plugin dependencies", "go", list...)
	if err != nil {
		return nil, err
	}
	for name, content := range map[string][]byte{
		"deps.cfg": cfg, "guest.go": guestDeclarations(count), "plans.json": data,
	} {
		if err = os.WriteFile(filepath.Join(dir, name), content, 0o600); err != nil {
			return nil, fmt.Errorf("goengine: write %s: %w", name, err)
		}
	}
	compile := append(tools, "-o", "guest.a", "-p", pkg, "-lang=go1.27", "-complete", "-goversion", compilerVersion,
		"-dynlink", "-importcfg", "deps.cfg", "-pack", "guest.go")
	if _, err = run("compile IR", compiler, compile...); err != nil {
		return nil, err
	}
	lib := filepath.Join(dir, "guest.so")
	link := append(tools, "-o", lib, "-importcfg", "deps.cfg", "-pluginpath", pkg,
		"-buildmode=plugin", "-w", "-extld=gcc", "guest.a")
	if _, err = run("link plugin", filepath.Join(tool.GOTOOLDIR, "link"), link...); err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	p, err := plugin.Open(lib)
	if err != nil {
		return nil, fmt.Errorf("goengine: load plugin: %w", err)
	}
	sym, err := p.Lookup("Entries")
	if err != nil {
		return nil, fmt.Errorf("goengine: bind plugin: %w", err)
	}
	entries, ok := sym.(*[]nativeFunc)
	if !ok || len(*entries) != count {
		return nil, fmt.Errorf("goengine: unexpected plugin ABI for %d functions", count)
	}
	return *entries, nil
}

// writeOverlay adds a hook immediately before the unified reader typechecks
// bodies. Share the actual plan definitions with the compiler to prevent ABI
// drift. The virtual files are visible only while building the private compiler.
func writeOverlay(dir, root string) error {
	noder := filepath.Join(root, "src", "cmd", "compile", "internal", "noder")
	path := filepath.Join(noder, "unified.go")
	unified, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	const hook = "\tr.pkgInit(types.LocalPkg, target)\n"
	if strings.Count(string(unified), hook) != 1 {
		return errors.New("unsupported cmd/compile unified reader")
	}
	_, adapter, ok := strings.Cut(adapterSource, "package noder\n")
	_, plan, ok2 := strings.Cut(planSource, "package goengine\n")
	if !ok || !ok2 {
		return errors.New("missing embedded compiler sources")
	}
	files := map[string]string{
		"unified.go": strings.Replace(string(unified), hook, hook+"\tinstallWasmIR()\n", 1),
		"wasm_ir.go": "package noder\n" + adapter + "\n" + plan,
	}
	replace := map[string]string{}
	for name, contents := range files {
		local := filepath.Join(dir, name)
		if err := os.WriteFile(local, []byte(contents), 0o600); err != nil {
			return err
		}
		replace[filepath.Join(noder, name)] = local
	}
	overlay, err := json.Marshal(map[string]any{"Replace": replace})
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "overlay.json"), overlay, 0o600)
}

func guestDeclarations(count int) []byte {
	var b strings.Builder
	b.WriteString(guestSource)
	for i := range count {
		fmt.Fprintf(&b, "\nfunc guest%d(frame []uint64, host func(uint32, uint64, uint32)) { panic(\"missing compiled body\") }\n", i)
	}
	b.WriteString("\nvar Entries = []func([]uint64, func(uint32, uint64, uint32)){\n")
	for i := range count {
		fmt.Fprintf(&b, "guest%d,\n", i)
	}
	b.WriteString("}\n")
	return []byte(b.String())
}
