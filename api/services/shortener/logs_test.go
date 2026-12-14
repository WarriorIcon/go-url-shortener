//go:build !windows

package main

import (
	"context"
	"io"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

func losses(t *testing.T, r *prometheus.Registry, reason string) float64 {
	t.Helper()
	families, err := r.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, family := range families {
		if family.GetName() != "url_shortener_log_failures_total" {
			continue
		}
		for _, m := range family.GetMetric() {
			if len(m.Label) != 1 || m.Label[0].GetName() != "reason" {
				t.Fatal("expected a single reason label on the failure counter")
			}
			if m.Label[0].GetValue() == reason {
				return m.Counter.GetValue()
			}
		}
	}
	t.Fatal("missing failure counter")
	return 0
}

type logWriterStub struct {
	n     int
	err   error
	calls int
}

func (w *logWriterStub) Write([]byte) (int, error) {
	w.calls++
	return w.n, w.err
}

func TestLogWriteOutcomes(t *testing.T) {
	const line = "example\n"
	for _, tt := range []struct {
		name   string
		n      int
		err    error
		reason string
	}{
		{"success", len(line), nil, ""},
		{"zero with error", 0, io.ErrClosedPipe, "write_error"},
		{"zero without error", 0, nil, "write_error"},
		{"partial with error", 1, io.ErrClosedPipe, "partial_write"},
		{"partial without error", len(line) - 1, nil, "partial_write"},
		{"full with error", len(line), io.ErrClosedPipe, "uncertain_write"},
		{"negative count", -1, io.ErrClosedPipe, "uncertain_write"},
		{"oversized count", len(line) + 1, nil, "uncertain_write"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			reg := prometheus.NewRegistry()
			writer := &logWriterStub{n: tt.n, err: tt.err}
			output := newLogOutput(writer, reg)
			_, _ = output.Write([]byte(line))
			output.drain(time.Second)
			select {
			case <-output.done:
			default:
				t.Fatal("log worker did not finish")
			}
			if writer.calls != 1 {
				t.Fatalf("got %d writes, want one", writer.calls)
			}
			for _, reason := range []string{"queue_full", "write_error", "partial_write", "uncertain_write"} {
				var want float64
				if reason == tt.reason {
					want = 1
				}
				if got := losses(t, reg, reason); got != want {
					t.Errorf("%s = %v, want %v", reason, got, want)
				}
			}
		})
	}
}

func TestLostStdout(t *testing.T) {
	// Only the child process sees the broken stdout file descriptor.
	if os.Getenv("SHORTENER_PIPE_CHILD") == "1" {
		reg := prometheus.NewRegistry()
		s := stdoutLogs(reg)
		_, _ = s.Write([]byte("example\n"))
		s.drain(time.Second)
		if losses(t, reg, "write_error") != 1 {
			os.Exit(2)
		}
		os.Exit(0)
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	reader.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestLostStdout$")
	cmd.Stdout = writer
	cmd.Env = append(os.Environ(), "SHORTENER_PIPE_CHILD=1")
	if err := cmd.Run(); err != nil {
		t.Fatalf("lost stdout killed service or went uncounted: %v", err)
	}
}

func TestStalledReader(t *testing.T) {
	reader, writer := io.Pipe()
	defer writer.Close()
	defer reader.Close()
	reg := prometheus.NewRegistry()
	s := newLogOutput(writer, reg)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range cap(s.queue) + 2 {
			_, _ = s.Write([]byte("example\n"))
		}
		s.drain(20 * time.Millisecond)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("blocked reader stalled producer or shutdown")
	}
	if losses(t, reg, "queue_full") < 1 {
		t.Fatal("queue overflow was not counted")
	}
	reader.Close()
	s.drain(time.Second)
}
