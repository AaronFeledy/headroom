package api_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/AaronFeledy/claude-usage-widget/server/internal/api"
)

type signaledAdmissionContext struct {
	context.Context
	entered func()
}

func (ctx signaledAdmissionContext) Err() error {
	ctx.entered()
	return ctx.Context.Err()
}

func Test_ProviderAdmission_queued_writer_blocks_new_readers_until_canceled(t *testing.T) {
	var gate api.ProviderAdmission
	releaseReader, err := gate.Acquire(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	defer releaseReader()
	writerCtx, cancelWriter := context.WithCancel(t.Context())
	defer cancelWriter()
	entered := make(chan struct{})
	writer := make(chan error, 1)
	go func() {
		release, err := gate.Acquire(signaledAdmissionContext{writerCtx, sync.OnceFunc(func() { close(entered) })}, true)
		if release != nil {
			release()
		}
		writer <- err
	}()
	<-entered
	expectAdmissionTimeout(t, &gate, false)
	nextCtx, cancelNext := context.WithTimeout(t.Context(), time.Second)
	defer cancelNext()
	waiting := make(chan struct{})
	next := make(chan error, 1)
	go func() {
		release, err := gate.Acquire(signaledAdmissionContext{nextCtx, sync.OnceFunc(func() { close(waiting) })}, false)
		if release != nil {
			release()
		}
		next <- err
	}()
	<-waiting
	cancelWriter()
	if err := <-writer; !errors.Is(err, context.Canceled) {
		t.Fatalf("writer cancellation = %v", err)
	}
	if err := <-next; err != nil {
		t.Fatalf("waiting reader did not wake after writer canceled: %v", err)
	}
}

func Test_ProviderAdmission_double_release_cannot_release_another_holder(t *testing.T) {
	var gate api.ProviderAdmission
	firstReader, err := gate.Acquire(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	secondReader, err := gate.Acquire(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	firstReader()
	firstReader()
	expectAdmissionTimeout(t, &gate, true)
	secondReader()

	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	firstWriter, err := gate.Acquire(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	firstWriter()
	secondWriter, err := gate.Acquire(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	defer secondWriter()
	firstWriter()
	expectAdmissionTimeout(t, &gate, false)
}

func expectAdmissionTimeout(t *testing.T, gate *api.ProviderAdmission, exclusive bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Millisecond)
	defer cancel()
	release, err := gate.Acquire(ctx, exclusive)
	if release != nil {
		release()
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("conflicting acquisition (exclusive=%t) = %v", exclusive, err)
	}
}

func Test_ProviderAdmission_excludes_competing_callbacks_and_honors_deadline(t *testing.T) {
	for _, exclusive := range []bool{false, true} {
		var gate api.ProviderAdmission
		release, err := gate.Acquire(t.Context(), exclusive)
		if err != nil {
			t.Fatal(err)
		}
		if !exclusive {
			shared, err := gate.Acquire(t.Context(), false)
			if err != nil {
				t.Fatal(err)
			}
			shared()
		}
		ctx, cancel := context.WithTimeout(t.Context(), 25*time.Millisecond)
		other, err := gate.Acquire(ctx, !exclusive)
		cancel()
		if other != nil {
			other()
		}
		release()
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("overlapping shared/exclusive acquisitions: %v", err)
		}
		other, err = gate.Acquire(t.Context(), !exclusive)
		if err != nil {
			t.Fatal(err)
		}
		other()
	}
}

func Test_ProviderAdmission_handoffs_preserve_state_seen_by_callbacks(t *testing.T) {
	for _, disablingFirst := range []bool{false, true} {
		var gate api.ProviderAdmission
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		releaseFirst, err := gate.Acquire(ctx, disablingFirst)
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		enabled, pending := true, false
		ready, result := make(chan struct{}), make(chan bool, 1)
		go func() {
			close(ready)
			release, err := gate.Acquire(ctx, !disablingFirst)
			if err != nil {
				result <- false
				return
			}
			defer release()
			if disablingFirst {
				result <- !enabled
			} else {
				result <- pending
			}
		}()
		<-ready
		if disablingFirst {
			enabled = false
		} else {
			pending = true
		}
		releaseFirst()
		observed := <-result
		cancel()
		if !observed {
			t.Fatalf("second callback missed preceding transition (disable first: %v)", disablingFirst)
		}
	}
}
