package providertool_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"testing"

	"github.com/AaronFeledy/claude-usage-widget/packaging/headroom-manager/internal/providertool"
)

func TestCancelledDownloadLeavesTheEarlierCopy(t *testing.T) {
	e := newEnv(t, linuxAMD64)
	e.publish(e.release("1.5.26", []byte("old agy\n")))
	if _, err := e.installer(providertool.Hooks{}).Install(context.Background()); err != nil {
		t.Fatal(err)
	}
	before, _ := e.search.Locate()
	next := e.release("1.5.27", bytes.Repeat([]byte("n"), 4096))
	e.publish(next)
	e.transport.route(next.url, func(request *http.Request) (*http.Response, error) {
		response := respond(request, http.StatusOK, nil)
		response.ContentLength = int64(len(next.body))
		response.Body = io.NopCloser(&stallingBody{first: next.body[:100], done: request.Context().Done()})
		return response, nil
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	installer := e.installer(providertool.Hooks{})
	installer.Progress = func(event providertool.Event) {
		if event.Phase == "downloading" {
			cancel()
		}
	}
	_, err := installer.Install(ctx)
	if !errors.Is(err, context.Canceled) || providertool.Code(err) != "cancelled" {
		t.Fatalf("cancelled install = %v (%s)", err, providertool.Code(err))
	}
	dir := e.dir()
	if names := slots(t, dir); len(names) != 1 || names[0] != activeSlot(t, dir) {
		t.Fatalf("versions after cancel = %v", names)
	}
	if found, err := e.search.Locate(); err != nil || found != before {
		t.Fatalf("Locate after cancel = %+v %v, want %+v", found, err, before)
	}
}

func TestCancelAfterSwitchStillSucceeds(t *testing.T) {
	e := newEnv(t, linuxAMD64)
	e.publish(e.release("1.5.26", []byte("agy\n")))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result, err := e.installer(providertool.Hooks{AfterSwitch: cancel}).Install(ctx)
	if err != nil || result.Outcome != "installed" {
		t.Fatalf("install cancelled after switch = %+v %v", result, err)
	}
	if found, err := e.search.Locate(); err != nil || found.Path != result.Path {
		t.Fatalf("Locate = %+v %v", found, err)
	}
}

// stallingBody returns first, then blocks until done is closed.
type stallingBody struct {
	first []byte
	done  <-chan struct{}
}

func (s *stallingBody) Read(buffer []byte) (int, error) {
	if len(s.first) > 0 {
		n := copy(buffer, s.first)
		s.first = s.first[n:]
		return n, nil
	}
	<-s.done
	return 0, context.Canceled
}

func TestCancelBeforeSwitchLeavesTheEarlierCopy(t *testing.T) {
	e := newEnv(t, linuxAMD64)
	e.publish(e.release("1.5.26", []byte("old agy\n")))
	if _, err := e.installer(providertool.Hooks{}).Install(context.Background()); err != nil {
		t.Fatal(err)
	}
	before, _ := e.search.Locate()
	e.publish(e.release("1.5.27", []byte("new agy\n")))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, err := e.installer(providertool.Hooks{BeforeSwitch: func() error { cancel(); return nil }}).Install(ctx)
	if providertool.Code(err) != "cancelled" {
		t.Fatalf("Install cancelled before the switch = %v", err)
	}
	if found, err := e.search.Locate(); err != nil || found != before || len(slots(t, before.Dir)) != 1 {
		t.Fatalf("Locate = %+v %v, versions %v", found, err, slots(t, before.Dir))
	}
}
