package main

import (
	"bytes"
	"io"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// Logs are best effort. A slow container log reader must not hold up HTTP.
type logOutput struct {
	mu      sync.Mutex
	closed  bool
	queue   chan []byte
	done    chan struct{}
	dropped prometheus.Counter
}

func stdoutLogs(registry *prometheus.Registry) *logOutput {
	// Convert a lost pipe on descriptor 1 to a counted write error.
	signal.Ignore(syscall.SIGPIPE)
	return newLogOutput(os.Stdout, registry)
}

func newLogOutput(dest io.Writer, registry *prometheus.Registry) *logOutput {
	failures := prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "url_shortener_log_failures_total",
		Help: "Log records dropped, failed, partially written or of uncertain write outcome.",
	}, []string{"reason"})
	registry.MustRegister(failures)
	s := &logOutput{
		queue:   make(chan []byte, 256),
		done:    make(chan struct{}),
		dropped: failures.WithLabelValues("queue_full"),
	}
	failed := failures.WithLabelValues("write_error")
	partial := failures.WithLabelValues("partial_write")
	uncertain := failures.WithLabelValues("uncertain_write")
	go func() {
		defer close(s.done)
		for line := range s.queue {
			// One attempt per record. A retry could duplicate already written bytes.
			n, err := dest.Write(line)
			switch {
			case n == len(line) && err == nil:
				continue
			case n == 0:
				// No progress, including a short write without an error.
				failed.Inc()
			case n > 0 && n < len(line):
				partial.Inc()
			default:
				// The writer reported an impossible count or a full write with an error.
				uncertain.Inc()
			}
		}
	}()
	return s
}

func (s *logOutput) Write(data []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return 0, io.ErrClosedPipe
	}
	select {
	case s.queue <- bytes.Clone(data):
	default:
		s.dropped.Inc()
	}
	return len(data), nil
}

func (s *logOutput) drain(limit time.Duration) {
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		close(s.queue)
	}
	s.mu.Unlock()
	select {
	case <-s.done:
	case <-time.After(limit):
	}
}
