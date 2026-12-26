//go:build (darwin || linux) && (amd64 || arm64)

package handlers

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/sliverarmory/reflektor/bof"
)

func TestExecuteBOFNativeOutputIsolation(t *testing.T) {
	image := buildNativeBOFOutputFixture(t)
	const workers = 4
	const repetitions = 4
	type executionResult struct {
		args    []byte
		outputs []bof.Output
		err     error
	}
	results := make(chan executionResult, workers*repetitions)
	start := make(chan struct{})
	for worker := range workers {
		go func() {
			<-start
			for iteration := range repetitions {
				args := []byte{byte(worker + 1), byte(iteration + 1), 0, 0xff}
				outputs, err := executeBOF(image, "go", args)
				results <- executionResult{args: args, outputs: outputs, err: err}
			}
		}()
	}
	close(start)

	// Each call loads and closes its own image. Unique binary arguments expose
	// output attributed to another execution, and checks run after image closure.
	for range workers * repetitions {
		result := <-results
		if result.err != nil {
			t.Errorf("executeBOF(%x): %v", result.args, result.err)
			continue
		}
		want := []bof.Output{
			{Type: bof.OutputDefault, Data: result.args},
		}
		for sequence := range 16 {
			want = append(want, bof.Output{
				Type: bof.OutputOEM,
				Data: []byte{result.args[0], result.args[1], byte(sequence), 0, 0xff},
			})
		}
		want = append(want,
			bof.Output{Type: bof.OutputUTF8},
			bof.Output{Type: bof.OutputError, Data: result.args},
		)
		if len(result.outputs) != len(want) {
			t.Errorf("executeBOF(%x) returned %d records, want %d", result.args, len(result.outputs), len(want))
			continue
		}
		for index, output := range result.outputs {
			if output.Type != want[index].Type || !bytes.Equal(output.Data, want[index].Data) {
				t.Errorf("executeBOF(%x) output[%d] = %#v, want %#v", result.args, index, output, want[index])
			}
		}
	}
}

func buildNativeBOFOutputFixture(t *testing.T) []byte {
	t.Helper()
	compiler, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("native BOF regression requires a C compiler (cc)")
	}
	objectPath := filepath.Join(t.TempDir(), "bof_output.o")
	args := []string{
		"-c", "-O1", "-g0", "-fno-stack-protector",
		"-fno-asynchronous-unwind-tables", "-fno-unwind-tables",
		"-fno-exceptions", "-fno-ident",
	}
	if runtime.GOOS == "linux" {
		// Match Reflektor's ELF fixtures: mappings need not be below 4 GiB.
		args = append(args, "-fPIC")
	} else {
		arch := map[string]string{"amd64": "x86_64", "arm64": "arm64"}[runtime.GOARCH]
		args = append(args, "-arch", arch)
	}
	args = append(args, "-o", objectPath, filepath.Join("testdata", "bof_output.c"))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if output, err := exec.CommandContext(ctx, compiler, args...).CombinedOutput(); err != nil {
		t.Fatalf("compile native BOF output fixture: %v\n%s", err, output)
	}
	image, err := os.ReadFile(objectPath)
	if err != nil {
		t.Fatal(err)
	}
	return image
}
