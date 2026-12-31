package web

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestWithLoggingLevel pins that the per-request access log is emitted at Debug,
// so at the default info level it does no synchronous stdout write on the hot
// path (a stalling log sink can't add request latency), and reappears when the
// level is lowered to debug.
func TestWithLoggingLevel(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	run := func(level slog.Level) string {
		var buf bytes.Buffer
		prev := slog.Default()
		slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: level})))
		defer slog.SetDefault(prev)
		rec := httptest.NewRecorder()
		withLogging(next).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/anything", nil))
		return buf.String()
	}

	if out := run(slog.LevelInfo); strings.Contains(out, `"msg":"request"`) {
		t.Errorf("access log written at info level (hot-path stall risk): %s", out)
	}
	if out := run(slog.LevelDebug); !strings.Contains(out, `"msg":"request"`) {
		t.Errorf("access log not written at debug level: %s", out)
	}
}

// A request that fails because its client hung up is not a server failure: it
// is logged at Debug. Everything else keeps its level — a failure the server
// caused (its own timeout, its own cancel) with the client still there, and a
// real error even when the client has left too.
func TestClientHangUpIsNotAServerError(t *testing.T) {
	disk := errors.New("disk I/O error")
	for _, c := range []struct {
		name  string
		gone  bool
		err   error
		code  int
		level string
	}{
		{"client left", true, fmt.Errorf("load: %w", context.Canceled), 500, "DEBUG"},
		{"client left, transaction rolled back", true, sql.ErrTxDone, 500, "DEBUG"},
		{"client left, gateway", true, context.Canceled, 502, "DEBUG"},
		{"client left, real failure", true, disk, 500, "ERROR"},
		{"client left, no error given", true, nil, 500, "ERROR"},
		{"client there, canceled by the server", false, context.Canceled, 500, "ERROR"},
		{"client there, timed out", false, context.DeadlineExceeded, 500, "ERROR"},
		{"client left, timed out", true, context.DeadlineExceeded, 500, "ERROR"},
		{"client there, bad request", false, disk, 400, "WARN"},
	} {
		for name, fail := range map[string]func(http.ResponseWriter, int, string, string, ...any){"httpError": httpError, "jsonErr": jsonErr} {
			var buf bytes.Buffer
			prev := slog.Default()
			slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
			ctx, cancel := context.WithCancel(context.Background())
			rec := httptest.NewRecorder()
			withLogging(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if c.gone {
					cancel()
				}
				attrs := []any{"handler", "x"}
				if c.err != nil {
					attrs = append(attrs, "err", c.err)
				}
				fail(w, c.code, "failed", "it failed", attrs...)
			})).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/x", nil).WithContext(ctx))
			cancel()
			slog.SetDefault(prev)
			line, _, _ := strings.Cut(buf.String(), "\n")
			if !strings.Contains(line, `"level":"`+c.level+`","msg":"it failed"`) {
				t.Errorf("%s, %s: want %s, logged %s", name, c.name, c.level, line)
			}
			if rec.Code != c.code {
				t.Errorf("%s, %s: answered %d, want %d", name, c.name, rec.Code, c.code)
			}
		}
	}
}
