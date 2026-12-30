// Copyright 2018 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package generator implements the Go plugin for both the native plugin
// executable and the embedded protoc host.
package generator

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"google.golang.org/protobuf/compiler/protogen"
	"google.golang.org/protobuf/internal/version"
	"google.golang.org/protobuf/proto"
	gengo "google.golang.org/protobuf/sliverarmory/internal_gengo"
	static "google.golang.org/protobuf/sliverarmory/internal_static"
	"google.golang.org/protobuf/types/pluginpb"
)

const genGoDocURL = "https://protobuf.dev/reference/go/go-generated"
const grpcDocURL = "https://grpc.io/docs/languages/go/quickstart/#regenerate-grpc-code"

// Main runs the standalone protoc-gen-go command. It may exit the process.
func Main() {
	if len(os.Args) == 2 && os.Args[1] == "--version" {
		fmt.Fprintf(os.Stdout, "%v %v\n", filepath.Base(os.Args[0]), version.String())
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "--help" {
		fmt.Fprintf(os.Stdout, "See "+genGoDocURL+" for usage information.\n")
		return
	}

	opts, generate := newPlugin()
	opts.Run(generate)
}

// Generate accepts a serialized CodeGeneratorRequest and returns a serialized
// CodeGeneratorResponse. Like protogen.Options.Run, it reports generation errors
// in the response and malformed requests as Go errors.
func Generate(input []byte) ([]byte, error) {
	req := new(pluginpb.CodeGeneratorRequest)
	if err := proto.Unmarshal(input, req); err != nil {
		return nil, err
	}
	opts, generate := newPlugin()
	gen, err := opts.New(req)
	if err != nil {
		return nil, err
	}
	if err := generate(gen); err != nil {
		gen.Error(err)
	}
	return proto.Marshal(gen.Response())
}

// Each invocation must have its own flag state, including in the same process.
func newPlugin() (protogen.Options, func(*protogen.Plugin) error) {
	var (
		flags                                 flag.FlagSet
		mode                                  = flags.String("mode", "upstream", "Go generation mode: upstream or static")
		plugins                               = flags.String("plugins", "", "deprecated option")
		experimentalStripNonFunctionalCodegen = flags.Bool("experimental_strip_nonfunctional_codegen", false, "experimental_strip_nonfunctional_codegen true means that the plugin will not emit certain parts of the generated code in order to make it possible to compare a proto2/proto3 file with its equivalent (according to proto spec) editions file. Primarily, this is the encoded descriptor.")
	)
	return protogen.Options{
		ImportRewriteFunc: func(path protogen.GoImportPath) protogen.GoImportPath {
			if *mode == "static" {
				return static.ImportPath(path)
			}
			return path
		},
		ParamFunc:                    flags.Set,
		InternalStripForEditionsDiff: experimentalStripNonFunctionalCodegen,
	}, func(gen *protogen.Plugin) error {
		if *plugins != "" {
			return errors.New("protoc-gen-go: plugins are not supported; use 'protoc --go-grpc_out=...' to generate gRPC\n\n" +
				"See " + grpcDocURL + " for more information.")
		}
		switch *mode {
		case "upstream":
			for _, f := range gen.Files {
				if !f.Generate {
					continue
				}
				gengo.GenerateFile(gen, f)
			}
		case "static":
			if *experimentalStripNonFunctionalCodegen {
				return errors.New("mode=static does not support experimental_strip_nonfunctional_codegen")
			}
			if err := static.Generate(gen); err != nil {
				return err
			}
		default:
			return fmt.Errorf("unknown Go generation mode %q: want upstream or static", *mode)
		}
		gen.SupportedFeatures = gengo.SupportedFeatures
		gen.SupportedEditionsMinimum = gengo.SupportedEditionsMinimum
		gen.SupportedEditionsMaximum = gengo.SupportedEditionsMaximum
		return nil
	}
}
