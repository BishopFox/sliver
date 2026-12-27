package generate

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/bishopfox/sliver/client/console"
	"github.com/bishopfox/sliver/protobuf/clientpb"
	"github.com/bishopfox/sliver/util"
	"github.com/spf13/cobra"
)

// generateWithCore sends an alternate core through the neutral build request.
// The compatibility config is deliberately absent: its Go-only defaults and
// options cannot describe other core toolchains.
func generateWithCore(cmd *cobra.Command, con *console.SliverClient, beacon, retainWorkspace bool) error {
	request, err := planRequestFromFlags(cmd, beacon)
	if err != nil {
		return err
	}
	save, err := selectedCoreSaveDirectory(cmd)
	if err != nil {
		return err
	}
	if request.Mode == "beacon" {
		interval := time.Duration(request.BeaconSettings.GetIntervalSeconds()) * time.Second
		con.PrintInfof("Generating new %s/%s beacon implant binary (%v)\n",
			request.Target.GOOS, request.Target.GOARCH, interval)
	} else {
		con.PrintInfof("Generating new %s/%s implant binary\n", request.Target.GOOS, request.Target.GOARCH)
	}
	start := time.Now()
	generated, err := requestSelectedCoreBuild(con, request, retainWorkspace)
	if err != nil {
		return err
	}
	saveTo, err := saveSelectedCoreArtifact(con, request, generated, save)
	if err != nil {
		return err
	}
	con.PrintInfof("Core %s build completed in %s; artifact saved to %s\n",
		request.Core.Name, time.Since(start).Round(time.Second), saveTo)
	if retainWorkspace {
		con.PrintInfof("Build workspace retained on server at %q\n", generated.WorkspacePath)
	}
	return nil
}

func selectedCoreSaveDirectory(cmd *cobra.Command) (string, error) {
	save, _ := cmd.Flags().GetString("save")
	if save != "" {
		return save, nil
	}
	save, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("find output directory: %w", err)
	}
	return save, nil
}

func requestSelectedCoreBuild(con *console.SliverClient, request *clientpb.BuildRequest, retainWorkspace bool) (*clientpb.Generate, error) {
	ctrl := make(chan bool)
	con.SpinUntil("Compiling, please wait ...", ctrl)
	generated, err := con.Rpc.Generate(context.Background(), &clientpb.GenerateReq{
		BuildRequest: request, RetainWorkspace: retainWorkspace,
	})
	ctrl <- true
	<-ctrl
	if err != nil {
		return nil, fmt.Errorf("build core %s: %w", request.Core.Name, err)
	}
	if err := validateSelectedCoreArtifact(generated, retainWorkspace); err != nil {
		return nil, err
	}
	record, err := con.Rpc.GetBuildRecord(context.Background(), &clientpb.BuildRecordRef{ID: generated.ImplantBuildID})
	if err != nil {
		return nil, fmt.Errorf("verify selected core build: %w", err)
	}
	if err := verifySelectedCoreRecord(record, generated, request); err != nil {
		return nil, err
	}
	return generated, nil
}

func validateSelectedCoreArtifact(generated *clientpb.Generate, retainWorkspace bool) error {
	if generated == nil || generated.File == nil || len(generated.File.Data) == 0 ||
		!util.ValidPortableFileName(generated.File.Name) || generated.ImplantBuildID == "" {
		return errors.New("selected core returned an empty or invalid artifact")
	}
	if retainWorkspace && strings.TrimSpace(generated.WorkspacePath) == "" {
		return errors.New("--cleanup false was requested, but the server did not return a retained workspace path")
	}
	return nil
}

func saveSelectedCoreArtifact(con *console.SliverClient, request *clientpb.BuildRequest, generated *clientpb.Generate, save string) (string, error) {
	selection, err := selectOutputFormat(request.Format)
	if err != nil {
		return "", err
	}
	config := &clientpb.ImplantConfig{
		GOOS: request.Target.GOOS, GOARCH: request.Target.GOARCH, Format: selection.format,
	}
	saveTo, err := outputSavePath(save, generated.File.Name, config, con)
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(saveTo, generated.File.Data, 0o700); err != nil {
		return "", fmt.Errorf("save selected core artifact: %w", err)
	}
	return saveTo, nil
}

func selectedCoreFlagCompatibility(cmd *cobra.Command, request *clientpb.BuildRequest) error {
	compat := &clientpb.ImplantConfig{HTTPC2ConfigName: "default"}
	for _, endpoint := range request.C2 {
		if endpoint.Protocol == "wireguard" {
			compat.C2 = append(compat.C2, &clientpb.ImplantC2{URL: endpoint.Address})
		}
	}
	for _, protocol := range request.IncludeProtocols {
		if protocol == "wireguard" {
			compat.IncludeWG = true
		}
	}
	if err := remoteStepCompatibility(cmd, compat); err != nil {
		return fmt.Errorf("selected core cannot preserve this configuration: %w", err)
	}
	return nil
}

func verifySelectedCoreRecord(record *clientpb.BuildRecord, generated *clientpb.Generate,
	request *clientpb.BuildRequest) error {
	if err := verifyGenerateRecord(record, generated, false, clientpb.ShellcodeEncoder_NONE); err != nil {
		return err
	}
	if request == nil || request.Core == nil || record.Plan == nil || record.Plan.Request == nil ||
		record.Plan.Request.Core == nil || record.Plan.Request.Core.Name != request.Core.Name ||
		len(record.Plan.Steps) == 0 || record.Plan.Steps[0].Kind != "core" ||
		record.Plan.Steps[0].GetSpec().GetName() != request.Core.Name ||
		record.Plan.Request.GetTarget().GetGOOS() != request.GetTarget().GetGOOS() ||
		record.Plan.Request.GetTarget().GetGOARCH() != request.GetTarget().GetGOARCH() ||
		record.Plan.Request.Mode != request.Mode || record.Plan.Request.Format != request.Format {
		return errors.New("server build record does not match the selected core request")
	}
	return nil
}
