// Package compiler runs the embedded Protocol Buffers compiler with its built-in
// Go generator. Every invocation owns its WASI runtime and plugin state.
package compiler

import (
	"context"
	"crypto/rand"
	"embed"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"
)

//go:embed protoc.wasm
var compiler []byte

//go:embed include
var includes embed.FS

// Options controls a command invocation. Run has the caller's normal filesystem
// and native plugin access, like the standalone CLI. Use Generate when schemas
// should be read from an explicit filesystem instead.
type Options struct {
	WorkingDir string
	Stdin      io.Reader
	Stdout     io.Writer
	Stderr     io.Writer
	// CacheDir optionally caches compiled WebAssembly. An unwritable cache is
	// ignored; generation does not depend on a writable user home directory.
	CacheDir string
}

// Run executes protoc arguments without changing process working directory or
// environment. Relative paths and native plugins resolve from WorkingDir.
func Run(ctx context.Context, args []string, opts Options) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	cwd := opts.WorkingDir
	if cwd == "" {
		var err error
		cwd, err = os.Getwd()
		if err != nil {
			return err
		}
	}
	cwd, err := filepath.Abs(cwd)
	if err != nil {
		return err
	}
	if info, err := os.Stat(cwd); err != nil {
		return err
	} else if !info.IsDir() {
		return fmt.Errorf("protoc: working directory is not a directory: %s", cwd)
	}
	opts.WorkingDir = cwd
	mounts := wazero.NewFSConfig().WithDirMount("/", "/")
	if runtime.GOOS == "windows" {
		mounts, cwd, args = windowsPaths(cwd, args)
	}
	return execute(ctx, args, opts, cwd, mounts, true)
}

// GenerateOptions describes a self-contained Go generation request. Paths in
// Files are relative to Sources. Imported schemas use the same filesystem or
// the compiler's bundled standard imports. OutputDir must already exist.
type GenerateOptions struct {
	Sources   fs.FS
	Files     []string
	OutputDir string
	// Mode is upstream (the default) or static. All application message
	// dependencies of static schemas must also be generated in static mode.
	Mode     string
	CacheDir string
	Stderr   io.Writer
}

// Generate writes Go bindings to OutputDir using only the built-in Go plugin.
// Schemas are mounted read-only and no native plugin or PATH lookup is used.
// It is safe to invoke concurrently with separate output directories.
func Generate(ctx context.Context, opts GenerateOptions) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if opts.Sources == nil {
		return fmt.Errorf("protoc: schema filesystem is required")
	}
	if len(opts.Files) == 0 {
		return fmt.Errorf("protoc: at least one schema is required")
	}
	mode := opts.Mode
	if mode == "" {
		mode = "upstream"
	}
	if mode != "upstream" && mode != "static" {
		return fmt.Errorf("protoc: unknown Go generation mode %q", mode)
	}
	for _, name := range opts.Files {
		if name == "." || !fs.ValidPath(name) || strings.HasPrefix(name, "-") || strings.HasPrefix(name, "@") {
			return fmt.Errorf("protoc: invalid schema path %q", name)
		}
	}
	if opts.OutputDir == "" {
		return fmt.Errorf("protoc: output directory is required")
	}
	output, err := filepath.Abs(opts.OutputDir)
	if err != nil {
		return err
	}
	if info, err := os.Stat(output); err != nil {
		return err
	} else if !info.IsDir() {
		return fmt.Errorf("protoc: output is not a directory: %s", output)
	}
	mounts := wazero.NewFSConfig().WithFSMount(opts.Sources, "/__source").WithDirMount(output, "/__output")
	args := []string{"-I/__source", "--go_out=paths=source_relative:/__output", "--go_opt=mode=" + mode}
	args = append(args, opts.Files...)
	return execute(ctx, args, Options{CacheDir: opts.CacheDir, Stderr: opts.Stderr}, "/__source", mounts, false)
}

func execute(ctx context.Context, args []string, opts Options, cwd string, mounts wazero.FSConfig, native bool) error {
	std, err := fs.Sub(includes, "include")
	if err != nil {
		return err
	}
	mounts = mounts.WithFSMount(std, "/__protoc")
	config := wazero.NewRuntimeConfig().WithCloseOnContextDone(true)
	if opts.CacheDir != "" {
		if cache, err := wazero.NewCompilationCacheWithDir(opts.CacheDir); err == nil {
			defer cache.Close(context.Background())
			config = config.WithCompilationCache(cache)
		}
	}
	r := wazero.NewRuntimeWithConfig(ctx, config)
	defer r.Close(context.Background())
	if _, err := wasi_snapshot_preview1.Instantiate(ctx, r); err != nil {
		return err
	}
	p := &plugins{dir: opts.WorkingDir, stderr: opts.Stderr, native: native}
	if _, err := r.NewHostModuleBuilder("protoc").
		NewFunctionBuilder().WithFunc(p.run).Export("run").
		NewFunctionBuilder().WithFunc(p.read).Export("read").
		Instantiate(ctx); err != nil {
		return err
	}
	_, err = r.InstantiateWithConfig(ctx, compiler, wazero.NewModuleConfig().
		WithName("protoc.wasm").
		WithArgs(append([]string{"protoc"}, args...)...).
		WithEnv("PWD", cwd).WithFSConfig(mounts).
		WithStdin(opts.Stdin).WithStdout(opts.Stdout).WithStderr(opts.Stderr).
		WithRandSource(rand.Reader).WithSysWalltime().WithSysNanotime())
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}
