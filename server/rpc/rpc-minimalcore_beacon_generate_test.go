//go:build sliver_generate

package rpc

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/bishopfox/sliver/protobuf/clientpb"
	"github.com/bishopfox/sliver/protobuf/commonpb"
	"github.com/bishopfox/sliver/protobuf/sliverpb"
	"google.golang.org/protobuf/proto"
)

// TestM7MinimalCoreLiveMTLSBeaconPing proves that the Rust beacon registers,
// polls for an operator task, and returns the actual Ping response.
func TestM7MinimalCoreLiveMTLSBeaconPing(t *testing.T) {
	if !supportsNativeZergTarget() {
		t.Skip("Zerg has no native beacon target for this host")
	}
	requireM7RustToolchain(t)
	setupGenerateSpoofTest(t)
	port := startM7MinimalCoreMTLS(t, "")
	name := fmt.Sprintf("m7-zerg-beacon-%d", time.Now().UnixNano())
	t.Cleanup(func() { _ = RemoveBuildByName(name) })
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Minute)
	defer cancel()
	server := &Server{}
	record, err := server.ExecuteBuild(ctx, &clientpb.BuildRequest{
		Name: name, Target: &clientpb.BuildTarget{GOOS: runtime.GOOS, GOARCH: runtime.GOARCH},
		Mode: "beacon", Format: "exe", Core: &clientpb.BuildSpecRef{Name: "builtin/zerg"},
		C2:             []*clientpb.BuildEndpoint{{Protocol: "mtls", Address: fmt.Sprintf("mtls://127.0.0.1:%d", port)}},
		BeaconSettings: &clientpb.BuildBeaconSettings{IntervalSeconds: 2},
		Provider:       &clientpb.BuildProviderPolicy{Mode: "pinned", Builder: "server"},
	})
	if err != nil || record.GetState() != clientpb.BuildRecordState_BUILD_RECORD_SUCCEEDED ||
		record.GetPlan().GetRequest().GetBeaconSettings().GetIntervalSeconds() != 2 {
		t.Fatalf("build Zerg beacon: record=%+v err=%v", record, err)
	}
	artifact, err := server.GetBuildArtifact(ctx, &clientpb.BuildRecordRef{ID: record.ID})
	if err != nil || artifact.GetFile() == nil || artifact.GetMetadata() == nil || len(artifact.File.Data) == 0 ||
		artifact.Metadata.SHA256 != record.GetFinalArtifact().GetSHA256() {
		t.Fatalf("get Zerg beacon artifact: artifact=%+v err=%v", artifact, err)
	}
	assertM7MinimalCoreLiveBeaconPing(t, server, name, artifact.File.Name, artifact.File.Data)
}

func assertM7MinimalCoreLiveBeaconPing(t *testing.T, server *Server, name, fileName string, data []byte) {
	t.Helper()
	if fileName == "" || filepath.Base(fileName) != fileName {
		t.Fatalf("unsafe Zerg beacon filename %q", fileName)
	}
	path := filepath.Join(t.TempDir(), fileName)
	if err := os.WriteFile(path, data, 0700); err != nil {
		t.Fatal(err)
	}
	processCtx, stopProcess := context.WithCancel(context.Background())
	command := exec.CommandContext(processCtx, path)
	command.Dir = t.TempDir()
	command.Env = zergTestProcessEnv(t)
	var stderr bytes.Buffer
	command.Stderr = &stderr
	if err := command.Start(); err != nil {
		stopProcess()
		t.Fatalf("start Zerg beacon: %v", err)
	}
	processDone := make(chan error, 1)
	go func() { processDone <- command.Wait() }()
	processExited := false
	beaconID := ""
	t.Cleanup(func() {
		stopProcess()
		if !processExited {
			select {
			case <-processDone:
			case <-time.After(5 * time.Second):
				t.Error("Zerg beacon process did not stop")
			}
		}
		if beaconID != "" {
			if _, err := server.RmBeacon(context.Background(), &clientpb.Beacon{ID: beaconID}); err != nil {
				t.Errorf("remove test Zerg beacon: %v", err)
			}
		}
	})
	waitForM7ZergBeaconRegistration(t, server, name, processDone, &stderr, &processExited, &beaconID)
	assertM7ZergBeaconPingTask(t, server, beaconID, processDone, &stderr, &processExited)
}

func waitForM7ZergBeaconRegistration(t *testing.T, server *Server, name string, processDone <-chan error,
	stderr *bytes.Buffer, processExited *bool, beaconID *string,
) {
	t.Helper()
	registrationDeadline := time.NewTimer(30 * time.Second)
	defer registrationDeadline.Stop()
	for *beaconID == "" {
		beacons, err := server.GetBeacons(t.Context(), &commonpb.Empty{})
		if err != nil {
			t.Fatalf("list Zerg beacons: %v", err)
		}
		for _, beacon := range beacons.Beacons {
			if beacon.Name == name {
				*beaconID = beacon.ID
				if beacon.Version == "" || beacon.OS != runtime.GOOS || beacon.Arch != runtime.GOARCH {
					t.Fatalf("Zerg beacon registration differs from target: %+v", beacon)
				}
				break
			}
		}
		if *beaconID != "" {
			break
		}
		select {
		case err := <-processDone:
			*processExited = true
			t.Fatalf("Zerg beacon exited before registration: %v, stderr=%s", err, stderr.String())
		case <-registrationDeadline.C:
			t.Fatalf("Zerg beacon did not register; stderr=%s", stderr.String())
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func assertM7ZergBeaconPingTask(t *testing.T, server *Server, beaconID string, processDone <-chan error,
	stderr *bytes.Buffer, processExited *bool,
) {
	t.Helper()
	const nonce = int32(0x5a17c0de)
	response, err := server.Ping(t.Context(), &sliverpb.Ping{
		Nonce:   nonce,
		Request: &commonpb.Request{Async: true, BeaconID: beaconID, Timeout: int64(10 * time.Second)},
	})
	if err != nil || response.GetResponse().GetTaskID() == "" ||
		response.GetResponse().GetBeaconID() != beaconID {
		t.Fatalf("queue Zerg beacon Ping: response=%+v err=%v", response, err)
	}
	taskID := response.Response.TaskID
	taskDeadline := time.NewTimer(45 * time.Second)
	defer taskDeadline.Stop()
	for {
		task, err := server.GetBeaconTaskContent(t.Context(), &clientpb.BeaconTask{ID: taskID})
		if err == nil && task.State == "completed" {
			ping := &sliverpb.Ping{}
			if err := proto.Unmarshal(task.Response, ping); err != nil {
				t.Fatalf("decode Zerg beacon Ping result: %v", err)
			}
			if task.BeaconID != beaconID || task.CompletedAt <= 0 || ping.Nonce != nonce ||
				ping.GetResponse().GetErr() != "" {
				t.Fatalf("unexpected Zerg beacon Ping result: task=%+v ping=%+v", task, ping)
			}
			t.Logf("Zerg beacon %s/%s completed Ping task %s", runtime.GOOS, runtime.GOARCH, taskID)
			return
		}
		select {
		case err := <-processDone:
			*processExited = true
			t.Fatalf("Zerg beacon exited before Ping completion: %v, task=%+v stderr=%s", err, task, stderr.String())
		case <-taskDeadline.C:
			t.Fatalf("Zerg beacon Ping task did not complete: task=%+v err=%v stderr=%s", task, err, stderr.String())
		case <-time.After(100 * time.Millisecond):
		}
	}
}
