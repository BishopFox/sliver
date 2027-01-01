package assets

import (
	"context"
	"errors"
	"fmt"
	"os"

	protobufs "github.com/bishopfox/sliver/protobuf"
	"github.com/bishopfox/sliver/util/protogen"
)

// SetupGoPath prepares generated protobufs and shared helpers for one implant.
func SetupGoPath(sourceDir string, includeDNS bool) error {
	return SetupGoPathContext(context.Background(), sourceDir, includeDNS)
}

// SetupGoPathContext generates static protobufs in the private build workspace.
// The canonical bindings embedded in the server remain upstream-generated.
func SetupGoPathContext(ctx context.Context, sourceDir string, includeDNS bool) error {
	if ctx == nil {
		return errors.New("missing protobuf generation context")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.MkdirAll(sourceDir, 0700); err != nil {
		return fmt.Errorf("create implant source directory %s: %w", sourceDir, err)
	}
	if err := protogen.Generate(ctx, sourceDir, includeDNS); err != nil {
		return fmt.Errorf("generate implant protobufs: %w", err)
	}
	root, err := os.OpenRoot(sourceDir)
	if err != nil {
		return fmt.Errorf("open implant source directory: %w", err)
	}
	defer func() { _ = root.Close() }()
	if err := root.MkdirAll("protobuf/sliverpb", 0700); err != nil {
		return fmt.Errorf("create implant protobuf helper directory: %w", err)
	}
	for _, name := range []string{"constants.go", "capabilities.go", "transport_timing.go"} {
		if err := ctx.Err(); err != nil {
			return err
		}
		source, err := protobufs.FS.ReadFile("sliverpb/" + name)
		if err != nil {
			return fmt.Errorf("read protobuf helper %s: %w", name, err)
		}
		source, err = protogen.RewriteRuntimeImports(name, source)
		if err != nil {
			return fmt.Errorf("prepare static protobuf helper %s: %w", name, err)
		}
		file, err := root.OpenFile("protobuf/sliverpb/"+name, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
		if err != nil {
			return fmt.Errorf("open protobuf helper %s: %w", name, err)
		}
		_, writeErr := file.Write(source)
		if err := errors.Join(writeErr, file.Close()); err != nil {
			return fmt.Errorf("write protobuf helper %s: %w", name, err)
		}
	}
	return nil
}
