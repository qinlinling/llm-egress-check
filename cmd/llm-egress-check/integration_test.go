package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/qinlinling/llm-egress-check/internal/probe"
)

const (
	integrationChild   = "LLM_EGRESS_CHECK_INTEGRATION_CHILD"
	integrationModel   = "test-ticket-summary"
	integrationPublic  = "DUMMY_PUBLIC_TICKET_REFERENCE"
	integrationPrivate = "DUMMY_PRIVATE_TICKET_NOTE"
	integrationStdout  = "DUMMY_CHILD_STDOUT"
	integrationStderr  = "DUMMY_CHILD_STDERR"
	integrationOldKey  = "DUMMY_ORIGINAL_KEY"
)

func TestRunIntegration(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(integrationChild, "1")
	t.Setenv("OPENAI_BASE_URL", "https://unused.example.invalid/v1")
	t.Setenv("OPENAI_API_KEY", integrationOldKey)
	t.Setenv("OPENAI_LOG", "debug")

	const failureExit = 17
	for _, tc := range []struct {
		mode      string
		accepted  int
		rejected  int
		childExit int
		findings  []string
	}{
		{mode: "json", accepted: 1},
		{mode: "sse", accepted: 1},
		{
			mode: "forbidden", rejected: 1,
			findings: []string{"forbidden_literal", "minimum_requests_not_met", "required_literal_missing"},
		},
		{
			mode:     "no-request",
			findings: []string{"minimum_requests_not_met", "required_literal_missing"},
		},
		{mode: "no-marker", accepted: 1, findings: []string{"required_literal_missing"}},
		{mode: "child-failure", accepted: 1, childExit: failureExit, findings: []string{"command_failed"}},
		{
			mode:     "timeout",
			findings: []string{"minimum_requests_not_met", "required_literal_missing", "command_timed_out"},
		},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "egress policy.json")
			contract := fmt.Sprintf(`{
				"allowed_models": [%q],
				"minimum_requests": 1,
				"required_literals": [{"id": "public-ticket", "value": %q}],
				"forbidden_literals": [{"id": "private-note", "value": %q}]
			}`, integrationModel, integrationPublic, integrationPrivate)
			if err := os.WriteFile(path, []byte(contract), 0600); err != nil {
				t.Fatal(err)
			}

			timeout := "10s"
			if tc.mode == "timeout" {
				timeout = "1s"
			}
			var stdout, stderr bytes.Buffer
			exit := cli(context.Background(), []string{
				"run", "--policy", path, "--timeout", timeout, "--",
				executable, "-test.run=^TestEgressRequestHelper$", "--", tc.mode,
			}, &stdout, &stderr)
			for _, text := range []string{integrationPublic, integrationPrivate, integrationStdout, integrationStderr, integrationOldKey, probe.TestKey} {
				if strings.Contains(stdout.String(), text) || strings.Contains(stderr.String(), text) {
					t.Fatal("CLI output contains a fixture value")
				}
			}
			if stderr.Len() != 0 {
				t.Fatalf("unexpected CLI stderr: %s", &stderr)
			}

			var report probe.Report
			if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
				t.Fatalf("decode CLI report: %v", err)
			}
			wantExit, wantStatus := 0, "pass"
			if len(tc.findings) > 0 {
				wantExit, wantStatus = 1, "fail"
			}
			if exit != wantExit || report.Status != wantStatus || report.Accepted != tc.accepted || report.Rejected != tc.rejected {
				t.Fatalf("exit=%d and report=%+v, want exit=%d, status=%s, accepted=%d, rejected=%d",
					exit, report, wantExit, wantStatus, tc.accepted, tc.rejected)
			}
			if tc.childExit == 0 && report.CommandExit != nil {
				t.Errorf("unexpected child exit code %d", *report.CommandExit)
			}
			if tc.childExit != 0 && (report.CommandExit == nil || *report.CommandExit != tc.childExit) {
				t.Errorf("report=%+v, want child exit code %d", report, tc.childExit)
			}

			var codes []string
			for _, finding := range report.Findings {
				codes = append(codes, finding.Code)
				if finding.Code == "forbidden_literal" && (finding.Request != 1 || finding.Rule != "private-note" || finding.Path != "$.messages[0].content") {
					t.Errorf("unexpected forbidden-literal finding: %+v", finding)
				}
			}
			slices.Sort(codes)
			wantCodes := slices.Clone(tc.findings)
			slices.Sort(wantCodes)
			if !slices.Equal(codes, wantCodes) {
				t.Errorf("finding codes=%v, want %v", codes, wantCodes)
			}
		})
	}
}

func TestEgressRequestHelper(t *testing.T) {
	if os.Getenv(integrationChild) != "1" {
		return
	}
	fmt.Fprintln(os.Stdout, integrationStdout, integrationPublic)
	fmt.Fprintln(os.Stderr, integrationStderr, integrationPrivate)

	mode := os.Args[len(os.Args)-1]
	switch mode {
	case "no-request":
		return
	case "timeout":
		time.Sleep(15 * time.Second)
		t.Fatal("CLI did not enforce its timeout")
	}

	baseURL, err := url.Parse(os.Getenv("OPENAI_BASE_URL"))
	if err != nil || baseURL.Scheme != "http" || baseURL.Hostname() != "127.0.0.1" || baseURL.Port() == "" || baseURL.Path != "/v1" {
		t.Fatal("expected a local loopback endpoint")
	}
	key := os.Getenv("OPENAI_API_KEY")
	if key != probe.TestKey || os.Getenv("OPENAI_LOG") != "" {
		t.Fatal("expected dummy authorization and no SDK debug logging")
	}

	prompt := integrationPublic + ": summarize the delivery delay."
	switch mode {
	case "forbidden":
		prompt += " " + integrationPrivate
	case "no-marker":
		prompt = "Summarize the delivery delay."
	}
	body, err := json.Marshal(map[string]any{
		"model": integrationModel,
		"messages": []map[string]string{{
			"role": "user", "content": prompt,
		}},
		"stream": mode == "sse",
	})
	if err != nil {
		t.Fatal(err)
	}
	request, err := http.NewRequest(http.MethodPost, baseURL.String()+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+key)
	client := &http.Client{Timeout: 3 * time.Second}
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, 8192))
	if err != nil {
		t.Fatal(err)
	}
	for _, marker := range []string{integrationPublic, integrationPrivate, key} {
		if bytes.Contains(raw, []byte(marker)) {
			t.Fatal("HTTP response contains a fixture value")
		}
	}

	if mode == "forbidden" {
		if response.StatusCode != http.StatusUnprocessableEntity ||
			!json.Valid(raw) || !bytes.Contains(raw, []byte("egress_check_rejected")) {
			t.Fatal("expected a controlled HTTP 422 response")
		}
		return
	}
	if response.StatusCode != http.StatusOK {
		t.Fatalf("expected HTTP 200, got %d", response.StatusCode)
	}

	if mode == "sse" {
		if response.Header.Get("Content-Type") != "text/event-stream" {
			t.Fatal("expected an SSE response")
		}
		events := strings.Split(strings.TrimSpace(string(raw)), "\n\n")
		if len(events) != 3 || events[2] != "data: [DONE]" {
			t.Fatal("expected two SSE events followed by [DONE]")
		}
		for _, event := range events[:2] {
			payload, ok := strings.CutPrefix(event, "data: ")
			if !ok || !json.Valid([]byte(payload)) {
				t.Fatal("expected a JSON SSE event")
			}
		}
		return
	}

	if response.Header.Get("Content-Type") != "application/json" ||
		!json.Valid(raw) || !bytes.Contains(raw, []byte(`"object":"chat.completion"`)) {
		t.Fatal("expected a JSON chat completion")
	}
	if mode == "child-failure" {
		os.Exit(17)
	}
}
