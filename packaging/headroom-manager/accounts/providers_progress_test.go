package accounts

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AaronFeledy/claude-usage-widget/packaging/headroom-manager/internal/providertool"
)

// jsonHelper runs install in the desktop's helper mode with stdin held open
// until the returned writer is closed. Human text goes to a separate buffer.
type helperRun struct {
	out, stderr *bytes.Buffer
	err         error
	tools       *fakeTools
}

func jsonHelper(t *testing.T, install func(context.Context, func(providertool.Event), *io.PipeWriter) (providertool.Result, error), extra ...string) helperRun {
	t.Helper()
	o, out, _ := fixture(t)
	stderr := &bytes.Buffer{}
	o.Stderr = stderr
	tools, dir := missingAgy(t, &o)
	stdin, keepOpen := io.Pipe()
	t.Cleanup(func() { keepOpen.Close() })
	o.Stdin = stdin
	if install != nil {
		tools.install = func(ctx context.Context, progress func(providertool.Event)) (providertool.Result, error) {
			result, err := install(ctx, progress, keepOpen)
			result.Dir = dir
			return result, err
		}
	}
	o.Interactive = func() bool { return true }
	o.Args = append([]string{"install", "antigravity", "--yes", "--progress-json", "--expect-dir", dir}, extra...)
	err := RunProviders(t.Context(), o)
	return helperRun{out: out, stderr: stderr, err: err, tools: tools}
}

// protocolLines checks 5.5's framing and returns the lines.
func protocolLines(t *testing.T, stdout string) []string {
	t.Helper()
	if !strings.HasSuffix(stdout, "\n") {
		t.Fatalf("stdout does not end in a newline: %q", stdout)
	}
	lines := strings.Split(strings.TrimSuffix(stdout, "\n"), "\n")
	for _, line := range lines {
		var decoded struct {
			Schema *int `json:"schema"`
		}
		if len(line)+1 > 512 || json.Unmarshal([]byte(line), &decoded) != nil || decoded.Schema == nil || *decoded.Schema != 1 {
			t.Fatalf("not a schema-1 JSON line of at most 512 bytes: %q", line)
		}
	}
	return lines
}

func Test_Providers_progress_json_reports_each_phase_and_one_done_line(t *testing.T) {
	const longest = "99999.99999.99999"
	run := jsonHelper(t, func(_ context.Context, progress func(providertool.Event), _ *io.PipeWriter) (providertool.Result, error) {
		progress(providertool.Event{Phase: "checking", Total: -1})
		progress(providertool.Event{Phase: "downloading", Version: "1.5.26", Done: 52428800, Total: 133000000})
		progress(providertool.Event{Phase: "downloading", Version: longest, Done: 512 << 20, Total: 512 << 20})
		progress(providertool.Event{Phase: "downloading", Version: longest, Done: 512 << 20, Total: -1})
		progress(providertool.Event{Phase: "unpacking", Version: longest, Total: -1})
		progress(providertool.Event{Phase: "finishing", Version: longest, Total: -1})
		return providertool.Result{Outcome: "installed", Version: longest, Durable: true}, nil
	})
	if run.err != nil {
		t.Fatal(run.err)
	}
	want := []string{
		`{"schema":1,"event":"progress","phase":"checking"}`,
		`{"schema":1,"event":"progress","phase":"downloading","version":"1.5.26","bytes_done":52428800,"bytes_total":133000000}`,
		`{"schema":1,"event":"progress","phase":"downloading","version":"99999.99999.99999","bytes_done":536870912,"bytes_total":536870912}`,
		`{"schema":1,"event":"progress","phase":"downloading","version":"99999.99999.99999","bytes_done":536870912,"bytes_total":null}`,
		`{"schema":1,"event":"progress","phase":"unpacking","version":"99999.99999.99999"}`,
		`{"schema":1,"event":"progress","phase":"finishing","version":"99999.99999.99999"}`,
		`{"schema":1,"event":"done","outcome":"installed","version":"99999.99999.99999","durable":true}`,
	}
	if got := protocolLines(t, run.out.String()); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("stdout:\n%s", run.out)
	}
	if run.stderr.Len() != 0 {
		t.Fatalf("human text in helper mode: %q", run.stderr)
	}
}

func Test_Providers_progress_json_terminal_line_follows_the_install_result(t *testing.T) {
	for _, tc := range []struct {
		name    string
		result  providertool.Result
		err     error
		last    string
		wantErr bool
	}{
		{name: "not durable", result: providertool.Result{Outcome: "updated", Version: "1.5.26", Previous: "1.5.22"},
			last: `{"schema":1,"event":"done","outcome":"updated","version":"1.5.26","durable":false}`},
		{name: "current", result: providertool.Result{Outcome: "current", Version: "1.5.26", Durable: true},
			last: `{"schema":1,"event":"done","outcome":"current","version":"1.5.26","durable":true}`},
		{name: "checksum", err: providertool.ErrChecksum, last: `{"schema":1,"event":"failed","code":"checksum_mismatch"}`, wantErr: true},
		{name: "busy", err: providertool.ErrBusy, last: `{"schema":1,"event":"failed","code":"busy"}`, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := jsonHelper(t, func(context.Context, func(providertool.Event), *io.PipeWriter) (providertool.Result, error) {
				return tc.result, tc.err
			})
			if (run.err != nil) != tc.wantErr {
				t.Fatalf("err = %v", run.err)
			}
			if lines := protocolLines(t, run.out.String()); len(lines) != 1 || lines[0] != tc.last {
				t.Fatalf("stdout:\n%s", run.out)
			}
		})
	}
}

func Test_Providers_progress_json_stdin_end_cancels_the_install(t *testing.T) {
	for _, tc := range []struct {
		name          string
		succeedAnyway bool
		last          string
	}{
		{name: "cancelled", last: `{"schema":1,"event":"failed","code":"cancelled"}`},
		{name: "switched before the cancel landed", succeedAnyway: true,
			last: `{"schema":1,"event":"done","outcome":"installed","version":"1.5.26","durable":true}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := jsonHelper(t, func(ctx context.Context, _ func(providertool.Event), stdin *io.PipeWriter) (providertool.Result, error) {
				stdin.Close()
				select {
				case <-ctx.Done():
				case <-time.After(5 * time.Second):
					t.Error("closing stdin did not cancel the install")
				}
				if tc.succeedAnyway {
					return providertool.Result{Outcome: "installed", Version: "1.5.26", Durable: true}, nil
				}
				return providertool.Result{}, ctx.Err()
			})
			if (run.err != nil) == tc.succeedAnyway {
				t.Fatalf("err = %v", run.err)
			}
			if lines := protocolLines(t, run.out.String()); lines[len(lines)-1] != tc.last {
				t.Fatalf("stdout:\n%s", run.out)
			}
		})
	}
}

func Test_Providers_progress_json_other_folder_fails_before_install(t *testing.T) {
	run := jsonHelper(t, nil, "--expect-dir", filepath.Join(os.TempDir(), "elsewhere"))
	if run.err == nil || run.tools.installs != 0 || run.out.String() != `{"schema":1,"event":"failed","code":"other_location"}`+"\n" {
		t.Fatalf("got %v, installs=%d, stdout %q", run.err, run.tools.installs, run.out)
	}
}

func Test_Providers_progress_json_matching_folder_installs(t *testing.T) {
	run := jsonHelper(t, func(context.Context, func(providertool.Event), *io.PipeWriter) (providertool.Result, error) {
		return providertool.Result{Outcome: "installed", Version: "1.5.26", Durable: true}, nil
	})
	if run.err != nil || run.tools.installs != 1 || !strings.Contains(run.out.String(), `"event":"done"`) {
		t.Fatalf("got %v, installs=%d, stdout %q", run.err, run.tools.installs, run.out)
	}
}
