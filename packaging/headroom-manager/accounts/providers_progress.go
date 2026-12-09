package accounts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/AaronFeledy/claude-usage-widget/packaging/headroom-manager/internal/providertool"
	"github.com/AaronFeledy/claude-usage-widget/server/providercli"
)

const progressSchema = 1

type progressLine struct {
	Schema  int    `json:"schema"`
	Event   string `json:"event"`
	Phase   string `json:"phase"`
	Version string `json:"version,omitempty"`
}

type downloadLine struct {
	progressLine
	BytesDone  int64  `json:"bytes_done"`
	BytesTotal *int64 `json:"bytes_total"`
}

type doneLine struct {
	Schema  int    `json:"schema"`
	Event   string `json:"event"`
	Outcome string `json:"outcome"`
	Version string `json:"version"`
	Durable bool   `json:"durable"`
}

type failedLine struct {
	Schema int    `json:"schema"`
	Event  string `json:"event"`
	Code   string `json:"code"`
}

// jsonLines writes the helper protocol: one JSON object per line.
type jsonLines struct{ w io.Writer }

func (j jsonLines) write(value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	_, err = j.w.Write(append(data, '\n'))
	return err
}

// progress reports an install event. A failed write is not an install
// failure; the caller learns the outcome from the terminal line or its absence.
func (j jsonLines) progress(event providertool.Event) {
	line := progressLine{Schema: progressSchema, Event: "progress", Phase: event.Phase, Version: event.Version}
	if event.Phase != providertool.PhaseDownloading {
		j.write(line)
		return
	}
	download := downloadLine{progressLine: line, BytesDone: event.Done}
	if event.Total >= 0 {
		download.BytesTotal = &event.Total
	}
	j.write(download)
}

var errOtherLocation = errors.New("the expected folder is not where this computer keeps Headroom's copy")

// installWithProgressJSON is the desktop's helper protocol: JSON lines on
// stdout ending in exactly one done or failed line, cancelled when stdin ends.
func (o Options) installWithProgressJSON(ctx context.Context, c providerCommand, tool providercli.Tool) error {
	out := jsonLines{w: o.Stdout}
	status := o.Tools.Status(tool.ID)
	if !status.Installable {
		if err := out.write(failedLine{Schema: progressSchema, Event: "failed", Code: "unsupported_platform"}); err != nil {
			return err
		}
		return unsupportedPlatform(tool)
	}
	if c.expectDir != "" && (status.Dir == "" || !sameDirectory(c.expectDir, status.Dir)) {
		if err := out.write(failedLine{Schema: progressSchema, Event: "failed", Code: "other_location"}); err != nil {
			return err
		}
		return errOtherLocation
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		// Any end of stdin, EOF or an error, means the caller has gone.
		io.Copy(io.Discard, o.Stdin)
		cancel()
	}()
	result, err := o.Tools.Install(ctx, tool.ID, out.progress)
	if err != nil {
		if writeErr := out.write(failedLine{Schema: progressSchema, Event: "failed", Code: providertool.Code(err)}); writeErr != nil {
			return writeErr
		}
		return err
	}
	return out.write(doneLine{Schema: progressSchema, Event: "done", Outcome: result.Outcome, Version: result.Version, Durable: result.Durable})
}

// terminalProgress keeps one status line on a terminal, rewritten with \r.
type terminalProgress struct {
	w     io.Writer
	tool  providercli.Tool
	width int
}

func (p *terminalProgress) report(event providertool.Event) {
	var text string
	switch event.Phase {
	case providertool.PhaseChecking:
		text = fmt.Sprintf("Checking %s's release...", p.tool.Publisher)
	case providertool.PhaseDownloading:
		text = fmt.Sprintf("Downloading %s %s... %d MB", p.tool.Command, event.Version, event.Done>>20)
		if event.Total >= 0 {
			text = fmt.Sprintf("Downloading %s %s... %d of %d MB", p.tool.Command, event.Version, event.Done>>20, event.Total>>20)
		}
	case providertool.PhaseUnpacking:
		text = fmt.Sprintf("Unpacking %s %s...", p.tool.Command, event.Version)
	case providertool.PhaseFinishing:
		text = "Finishing..."
	default:
		return
	}
	padding := max(p.width-len(text), 0)
	fmt.Fprintf(p.w, "\r%s%s", text, strings.Repeat(" ", padding))
	p.width = len(text)
}

func (p *terminalProgress) finish() {
	if p.width > 0 {
		fmt.Fprintln(p.w)
	}
}
