package compiler

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"math"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/tetratelabs/wazero/api"
	generator "google.golang.org/protobuf/sliverarmory"
)

// One synchronous plugin call at a time, per compiler instance. The guest
// obtains the reply size, allocates its own buffer, then calls read.
type plugins struct {
	reply  []byte
	dir    string
	stderr io.Writer
	native bool
}

func (p *plugins) run(ctx context.Context, m api.Module, argvPtr, argvLen, search, inPtr, inLen uint32) int32 {
	argv, ok := m.Memory().Read(argvPtr, argvLen)
	input, valid := m.Memory().Read(inPtr, inLen)
	if !ok || !valid || len(argv) == 0 {
		panic("invalid plugin request")
	}
	output, err := p.invoke(ctx, strings.Split(string(argv), "\x00"), search != 0, input)
	if len(output) > math.MaxInt32 {
		err = fmt.Errorf("plugin response exceeds 2 GiB")
	}
	if err != nil {
		p.reply = []byte(err.Error())
		return -int32(len(p.reply))
	}
	p.reply = output
	return int32(len(output))
}

func (p *plugins) read(_ context.Context, m api.Module, ptr, size uint32) {
	if size != uint32(len(p.reply)) || !m.Memory().Write(ptr, p.reply) {
		panic("invalid plugin response buffer")
	}
	p.reply = nil
}

func (p *plugins) invoke(ctx context.Context, argv []string, search bool, input []byte) ([]byte, error) {
	name := argv[0]
	if search && name == "protoc-gen-go" && len(argv) == 1 {
		return generator.Generate(input)
	}
	if !p.native {
		return nil, fmt.Errorf("native plugins are disabled")
	}
	if !search {
		// An explicit --plugin path must not fall through to a PATH search.
		if !filepath.IsAbs(name) {
			name = filepath.Join(p.dir, name)
		}
		path, err := filepath.Abs(name)
		if err != nil {
			return nil, err
		}
		name = path
	}
	cmd := exec.CommandContext(ctx, name, argv[1:]...)
	cmd.Dir = p.dir
	cmd.Stdin, cmd.Stderr = bytes.NewReader(input), p.stderr
	return cmd.Output()
}
