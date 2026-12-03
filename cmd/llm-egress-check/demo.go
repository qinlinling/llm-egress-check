package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/qinlinling/llm-egress-check/internal/policy"
	"github.com/qinlinling/llm-egress-check/internal/probe"
)

const demoPolicy = `{
  "allowed_models": ["test-support-model"],
  "minimum_requests": 1,
  "required_literals": [{"id": "ticket-route", "value": "DEMO_TICKET_ROUTE"}],
  "forbidden_literals": [{"id": "raw-internal-note", "value": "DEMO_INTERNAL_NOTE_DO_NOT_SEND"}]
}`

func demo(ctx context.Context, out io.Writer) int {
	contract, err := policy.Parse([]byte(demoPolicy))
	if err != nil {
		fmt.Fprintln(out, "Could not load the demo policy.")
		return 2
	}
	transport := &http.Transport{}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 3 * time.Second}
	fmt.Fprintln(out, "Support-ticket egress check")
	for _, example := range []struct {
		name       string
		text       string
		wantStatus string
		wantHTTP   int
	}{
		{"safe summary", "DEMO_TICKET_ROUTE: summarize a delivery delay", "pass", http.StatusOK},
		{"raw note added", "DEMO_TICKET_ROUTE: DEMO_INTERNAL_NOTE_DO_NOT_SEND", "fail", http.StatusUnprocessableEntity},
		{"hook skipped", "", "fail", 0},
	} {
		p, err := probe.Start(contract)
		if err != nil {
			fmt.Fprintln(out, "Could not start the demo listener.")
			return 2
		}
		statusCode := 0
		if example.text != "" {
			statusCode = demoRequest(ctx, client, p.BaseURL, example.text)
		}
		report := p.Finish()
		fmt.Fprintf(out, "  %-15s %-4s  %d accepted / %d rejected\n",
			example.name, report.Status, report.Accepted, report.Rejected)
		for _, finding := range report.Findings {
			fmt.Fprintf(out, "    %s", finding.Code)
			if finding.Rule != "" {
				fmt.Fprintf(out, " [%s]", finding.Rule)
			}
			if finding.Path != "" {
				fmt.Fprintf(out, " at %s", finding.Path)
			}
			fmt.Fprintln(out)
		}
		if statusCode != example.wantHTTP || report.Status != example.wantStatus {
			fmt.Fprintln(out, "Unexpected demo result.")
			return 1
		}
	}
	fmt.Fprintln(out, "3/3 expected outcomes. All traffic stayed on loopback.")
	return 0
}

func demoRequest(ctx context.Context, client *http.Client, baseURL, message string) int {
	raw, _ := json.Marshal(map[string]any{
		"model": "test-support-model", "messages": []map[string]string{{"role": "user", "content": message}},
	})
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/chat/completions", bytes.NewReader(raw))
	if err != nil {
		return -1
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+probe.TestKey)
	response, err := client.Do(request)
	if err != nil {
		return -1
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, response.Body)
	return response.StatusCode
}
