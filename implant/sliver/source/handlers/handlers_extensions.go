//go:build linux || darwin || windows

package handlers

/*
	Sliver Implant Framework
	Copyright (C) 2021  Bishop Fox

	This program is free software: you can redistribute it and/or modify
	it under the terms of the GNU General Public License as published by
	the Free Software Foundation, either version 3 of the License, or
	(at your option) any later version.

	This program is distributed in the hope that it will be useful,
	but WITHOUT ANY WARRANTY; without even the implied warranty of
	MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
	GNU General Public License for more details.

	You should have received a copy of the GNU General Public License
	along with this program.  If not, see <https://www.gnu.org/licenses/>.
*/

import (
	"github.com/bishopfox/sliver/implant/sliver/source/extension"
	proto "github.com/bishopfox/sliver/implant/sliver/source/protobufcodec"
	"github.com/bishopfox/sliver/protobuf/commonpb"
	"github.com/bishopfox/sliver/protobuf/sliverpb"
)

type extensionFactory func(data []byte, id string, arch string, init string) extension.Extension

func registerExtensionHandler(data []byte, resp RPCResponse) {
	registerExtension(data, resp, newExtension)
}

func registerExtension(data []byte, resp RPCResponse, factory extensionFactory) {
	registerReq := &sliverpb.RegisterExtensionReq{}
	if err := proto.Unmarshal(data, registerReq); err != nil {
		return
	}

	ext := factory(registerReq.Data, registerReq.Name, registerReq.OS, registerReq.Init)
	err := extension.Register(ext)
	registerResp := &sliverpb.RegisterExtension{Response: &commonpb.Response{}}
	if err != nil {
		registerResp.Response.Err = err.Error()
	}
	data, err = proto.Marshal(registerResp)
	resp(data, err)
}

func callExtensionHandler(data []byte, resp RPCResponse) {
	callExtension(data, resp, executeBOF)
}

func callExtension(data []byte, resp RPCResponse, execute bofExecuteFunc) {
	callReq := &sliverpb.CallExtensionReq{}
	if err := proto.Unmarshal(data, callReq); err != nil {
		return
	}

	callResp := &sliverpb.CallExtension{Response: &commonpb.Response{}}
	if callReq.IsBOF {
		outputs, err := execute(callReq.BOFData, callReq.Export, callReq.Args)
		for _, output := range outputs {
			if callReq.WantBOFOutputs {
				callResp.BOFOutputs = append(callResp.BOFOutputs, &sliverpb.BOFOutput{
					Type: int32(output.Type),
					Data: append([]byte(nil), output.Data...),
				})
			} else {
				callResp.Output = append(callResp.Output, output.Data...)
			}
		}
		if err != nil {
			callResp.Response.Err = err.Error()
		}
		data, err = proto.Marshal(callResp)
		resp(data, err)
		return
	}

	gotOutput := false
	var output []byte
	err := extension.Run(callReq.Name, callReq.Export, callReq.Args, func(out []byte) {
		// Native callbacks run on the extension's call stack. Keep the first
		// result, copy it before the native buffer expires, and respond only
		// after the extension call has returned.
		if gotOutput {
			return
		}
		gotOutput = true
		output = append([]byte(nil), out...)
	})
	if gotOutput {
		callResp.Output = output
	} else if err != nil {
		callResp.Response.Err = err.Error()
	}
	data, err = proto.Marshal(callResp)
	resp(data, err)
}

func listExtensionsHandler(data []byte, resp RPCResponse) {
	lstReq := &sliverpb.ListExtensionsReq{}
	if err := proto.Unmarshal(data, lstReq); err != nil {
		return
	}

	lstResp := &sliverpb.ListExtensions{
		Response: &commonpb.Response{},
		Names:    extension.List(),
	}
	data, err := proto.Marshal(lstResp)
	resp(data, err)
}
