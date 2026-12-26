//go:build wazero_goengine && linux && amd64 && cgo

package goengine

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"plugin"
	"runtime"
	"runtime/debug"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/tetratelabs/wazero/internal/wasm"
)

const compilerVersion = "go1.27.5"

//go:embed compiler/ir.go
var adapterSource string

//go:embed compiler/guest.go
var guestSource string

//go:embed plan.go
var planSource string

// compileNative is also used directly on pre-lowered plans. Engine builds
// hold their slot from before lowering and call compileAdmittedNative.
func compileNative(ctx context.Context, plans []functionPlan) ([]nativeFunc, error) {
	if err := ctx.Err(); err != nil || len(plans) == 0 {
		return nil, err
	}
	if err := reserveJob(); err != nil {
		return nil, err
	}
	return runAdmitted(ctx, func(ctx context.Context) ([]nativeFunc, error) {
		return compileAdmittedNative(ctx, plans)
	})
}

func newCompilerInput(plans []functionPlan) compilerInput {
	input := compilerInput{Functions: plans}
	for op := range input.Names {
		input.Names[op] = wasm.InstructionName(byte(op))
	}
	return input
}

// compilerInputID hashes fixed-width fields and delimits each code slice
// before marshaling. Names, embedded sources, ABI and instrumentation are
// fixed for the life of this process. Polls appear explicitly in Code.
func compilerInputID(plans []functionPlan) (id wasm.ModuleID) {
	h := sha256.New()
	var buf [21]byte
	for _, p := range plans {
		b := binary.LittleEndian.AppendUint32(buf[:0], p.Params)
		b = binary.LittleEndian.AppendUint32(b, p.Results)
		b = binary.LittleEndian.AppendUint32(b, p.Slots)
		b = binary.LittleEndian.AppendUint32(b, p.ResultBase)
		b = binary.LittleEndian.AppendUint32(b, uint32(len(p.Code)))
		h.Write(b)
		for _, i := range p.Code {
			b = append(buf[:0], i.Op)
			b = binary.LittleEndian.AppendUint32(b, i.D)
			b = binary.LittleEndian.AppendUint32(b, i.X)
			b = binary.LittleEndian.AppendUint32(b, i.Y)
			b = binary.LittleEndian.AppendUint64(b, i.Imm)
			h.Write(b)
		}
	}
	h.Sum(id[:0])
	return
}

func compileAdmittedNative(ctx context.Context, plans []functionPlan) ([]nativeFunc, error) {
	if err := checkPlanBudget(plans); err != nil {
		return nil, err
	}
	id := compilerInputID(plans)
	return nativeBuilds.join(ctx, nil, id, func(ctx context.Context) ([]nativeFunc, error) {
		r, err := processPlugins.reserve()
		if err != nil {
			return nil, err
		}
		defer r.refund()
		data, err := json.Marshal(newCompilerInput(plans))
		if err != nil {
			return nil, fmt.Errorf("goengine: encode plans: %w", err)
		}
		if len(data) > maxCompilerInputBytes {
			return nil, fmt.Errorf("goengine: compiler input bytes exceed limit %d", maxCompilerInputBytes)
		}
		pkg := fmt.Sprintf("wazero/goengine/p%x_%d", id, r.serial)
		return r.buildPlugin(ctx, pkg, data, len(plans))
	})
}

// Only package tests can supply an observer. Report actual tool and loader
// invocations, including attempts that fail. Never retain a caller in a plugin.
type stageObserverKey struct{}

func measureStage(ctx context.Context, name string) func() {
	if observe, ok := ctx.Value(stageObserverKey{}).(func(string, time.Duration)); ok {
		start := time.Now()
		return func() { observe(name, time.Since(start)) }
	}
	return func() {}
}

// Keep the linker, go command and their children in a private process group.
// Killing just the immediate process can leave compiler children holding
// output pipes and using the workspace after cancellation.
func runTool(ctx context.Context, dir, stage, name string, args ...string) ([]byte, error) {
	defer measureStage(ctx, stage)()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = append(cmd.Environ(), "GOENV=off", "GOWORK=off", "GOFLAGS=", "GOTOOLCHAIN=local", "CGO_ENABLED=1",
		"TMPDIR="+dir, "GOTMPDIR="+dir)
	if name == "go" {
		cmd.Env = append(cmd.Env, "GOPROXY=off")
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// Cmd.Wait normally reaps the leader and stops watching ctx before it
	// drains output inherited by grandchildren. Keep the leader waitable
	// until the last group signal, so its PID cannot be reused.
	cmd.Cancel = nil
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("goengine: %s: %w", stage, err)
	}
	cmd.Stderr = cmd.Stdout
	if err = cmd.Start(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("goengine: %s: %w", stage, err)
	}
	var out []byte
	var readErr error
	drained := make(chan struct{})
	go func() {
		out, readErr = io.ReadAll(pipe)
		close(drained)
	}()
	canceled := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		_ = pipe.Close()
		close(canceled)
	})
	var info unix.Siginfo
	for {
		err = unix.Waitid(unix.P_PID, cmd.Process.Pid, &info, unix.WEXITED|unix.WNOWAIT, nil)
		if err != unix.EINTR {
			break
		}
	}
	if err == nil {
		select {
		case <-drained:
		case <-time.After(2 * time.Second):
			err = exec.ErrWaitDelay
		}
	}
	// AfterFunc may already be sending the group signal. Join it before Wait.
	if !stop() {
		<-canceled
	} else if err != nil {
		if err != unix.ECHILD {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		_ = pipe.Close()
	}
	<-drained
	if waitErr := cmd.Wait(); err == nil {
		err = waitErr
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err == nil {
		err = readErr
	}
	if err != nil {
		return nil, fmt.Errorf("goengine: %s: %w\n%s", stage, err, out)
	}
	return out, nil
}

// buildPlugin owns a private workspace. Only the loaded code survives return.
// The compiler runs in its own process because cmd/compile uses package globals
// and may call os.Exit on malformed IR or an incompatible toolchain.
func (r *pluginReservation) buildPlugin(ctx context.Context, pkg string, data []byte, count int) ([]nativeFunc, error) {
	if runtime.Version() != compilerVersion {
		return nil, fmt.Errorf("goengine: need host built with %s, got %s", compilerVersion, runtime.Version())
	}
	dir, err := os.MkdirTemp("", "wazero-goengine-")
	if err != nil {
		return nil, fmt.Errorf("goengine: workspace: %w", err)
	}
	defer os.RemoveAll(dir)

	env, err := runTool(ctx, dir, "locate toolchain", "go", "env", "-json", "GOVERSION", "GOROOT", "GOTOOLDIR")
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
	if _, err = runTool(ctx, dir, "build compiler", "go", "build", "-pgo=off", "-ldflags=-s -w", "-overlay=overlay.json", "-o", compiler, "cmd/compile"); err != nil {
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
	cfg, err := runTool(ctx, dir, "locate plugin dependencies", "go", list...)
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
	if _, err = runTool(ctx, dir, "compile IR", compiler, compile...); err != nil {
		return nil, err
	}
	// plugin.Open caches the canonical file path even after RemoveAll. The
	// temporary directory name can recur, so include the plugin identity too.
	lib := filepath.Join(dir, filepath.Base(pkg)+".so")
	link := append(tools, "-o", lib, "-importcfg", "deps.cfg", "-pluginpath", pkg,
		"-buildmode=plugin", "-w", "-extld=gcc", "guest.a")
	if _, err = runTool(ctx, dir, "link plugin", filepath.Join(tool.GOTOOLDIR, "link"), link...); err != nil {
		return nil, err
	}
	return r.open(ctx, lib, count)
}

func (r *pluginReservation) open(ctx context.Context, lib string, count int) ([]nativeFunc, error) {
	info, err := os.Stat(lib)
	if err != nil {
		return nil, fmt.Errorf("goengine: stat plugin: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("goengine: plugin is not a regular file")
	}
	if info.Size() > maxPluginBytes {
		return nil, fmt.Errorf("goengine: plugin file size %d exceeds limit %d", info.Size(), maxPluginBytes)
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	// Open and even a failed symbol lookup can leave code mapped.
	r.settle(info.Size())
	defer measureStage(ctx, "open plugin")()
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
