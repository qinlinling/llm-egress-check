// Package probe evaluates the requests that reach a loopback-only model stub.
package probe

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/qinlinling/llm-egress-check/internal/policy"
)

const TestKey = "llm-egress-check-test-only"
const MaxFindings = 32

type Finding struct {
	Request int `json:"request,omitempty"`
	policy.Issue
}

type Report struct {
	Status          string    `json:"status"`
	Accepted        int       `json:"accepted"`
	Rejected        int       `json:"rejected"`
	Findings        []Finding `json:"findings"`
	OmittedFindings int       `json:"omitted_findings,omitempty"`
	CommandExit     *int      `json:"command_exit,omitempty"`
}

type Probe struct {
	BaseURL string
	server  *http.Server
	done    chan error
	capture *capture
}

type capture struct {
	policy *policy.Policy
	mu     sync.Mutex
	report Report
	seen   map[string]bool
	nextID int
	closed bool
}

// Start binds a new, random IPv4 loopback port. The server has no upstream.
func Start(contract *policy.Policy) (*Probe, error) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	capture := &capture{
		policy: contract,
		report: Report{Status: "pass", Findings: []Finding{}},
		seen:   make(map[string]bool),
	}
	server := &http.Server{
		Handler:           capture,
		ReadHeaderTimeout: 2 * time.Second,
		ReadTimeout:       5 * time.Second,
		WriteTimeout:      8 * time.Second,
		IdleTimeout:       3 * time.Second,
		MaxHeaderBytes:    8 << 10,
		ErrorLog:          log.New(io.Discard, "", 0),
	}
	probe := &Probe{
		BaseURL: "http://" + listener.Addr().String() + "/v1",
		server:  server,
		done:    make(chan error, 1),
		capture: capture,
	}
	go func() { probe.done <- server.Serve(listener) }()
	return probe, nil
}

// Finish drains handlers before evaluating coverage.
func (p *Probe) Finish() Report {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	shutdownErr := p.server.Shutdown(ctx)
	if shutdownErr != nil {
		_ = p.server.Close()
	}
	serveErr := <-p.done

	c := p.capture
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	if shutdownErr != nil || !errors.Is(serveErr, http.ErrServerClosed) {
		c.report.Fail("listener_failed")
	}
	for _, issue := range c.policy.Coverage(c.report.Accepted, c.seen) {
		c.report.add(Finding{Issue: issue})
	}
	return c.report
}

func (r *Report) Fail(code string) {
	r.add(Finding{Issue: policy.Issue{Code: code}})
}

func (r *Report) add(finding Finding) {
	r.Status = "fail"
	if len(r.Findings) >= MaxFindings {
		r.OmittedFindings++
		return
	}
	r.Findings = append(r.Findings, finding)
}

func (c *capture) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	observation, status := c.inspect(w, r)
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.nextID++
	if status == http.StatusOK {
		c.report.Accepted++
		for _, id := range observation.Seen {
			c.seen[id] = true
		}
	} else {
		c.report.Rejected++
		for _, issue := range observation.Issues {
			c.report.add(Finding{Request: c.nextID, Issue: issue})
		}
	}
	c.mu.Unlock()

	if status != http.StatusOK {
		writeJSON(w, status, map[string]any{"error": map[string]string{
			"message": "The test endpoint rejected this request.",
			"type":    "invalid_request_error",
			"code":    "egress_check_rejected",
		}})
		return
	}
	writeCompletion(w, observation.Model, observation.Stream)
}

func (c *capture) inspect(w http.ResponseWriter, r *http.Request) (policy.Observation, int) {
	switch {
	case r.URL.Path != "/v1/chat/completions" || r.URL.RawPath != "" || r.URL.RawQuery != "" || r.URL.ForceQuery:
		return rejected("unexpected_endpoint", http.StatusNotFound)
	case r.Method != http.MethodPost:
		return rejected("unexpected_method", http.StatusMethodNotAllowed)
	case len(r.Header.Values("Authorization")) != 1 || r.Header.Get("Authorization") != "Bearer "+TestKey:
		return rejected("unexpected_authorization", http.StatusUnauthorized)
	case r.Header.Get("Content-Encoding") != "":
		return rejected("unsupported_content_encoding", http.StatusUnsupportedMediaType)
	}
	if mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mediaType != "application/json" {
		return rejected("unsupported_content_type", http.StatusUnsupportedMediaType)
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, policy.MaxBytes))
	if err != nil {
		if _, oversized := err.(*http.MaxBytesError); oversized {
			return rejected("request_too_large", http.StatusRequestEntityTooLarge)
		}
		return rejected("request_read_failed", http.StatusBadRequest)
	}
	observation := c.policy.Inspect(raw)
	if len(observation.Issues) != 0 {
		return observation, http.StatusUnprocessableEntity
	}
	return observation, http.StatusOK
}

func rejected(code string, status int) (policy.Observation, int) {
	return policy.Observation{Issues: []policy.Issue{{Code: code}}}, status
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func writeCompletion(w http.ResponseWriter, model string, stream bool) {
	body := map[string]any{"id": "chatcmpl-egress-fixture", "created": 0, "model": model}
	if !stream {
		body["object"] = "chat.completion"
		body["choices"] = []any{map[string]any{
			"index": 0, "message": map[string]string{"role": "assistant", "content": "fixture response"},
			"finish_reason": "stop",
		}}
		writeJSON(w, http.StatusOK, body)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	body["object"] = "chat.completion.chunk"
	body["choices"] = []any{map[string]any{
		"index": 0, "delta": map[string]string{"role": "assistant", "content": "fixture response"},
		"finish_reason": nil,
	}}
	writeEvent(w, body)
	body["choices"] = []any{map[string]any{
		"index": 0, "delta": map[string]string{}, "finish_reason": "stop",
	}}
	writeEvent(w, body)
	_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	_ = http.NewResponseController(w).Flush()
}

func writeEvent(w http.ResponseWriter, body any) {
	// The event is a single JSON line. Escaping comes from encoding/json.
	raw, _ := json.Marshal(body)
	_, _ = fmt.Fprintf(w, "data: %s\n\n", raw)
	_ = http.NewResponseController(w).Flush()
}
