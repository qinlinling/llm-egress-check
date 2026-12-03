package policy

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

const samplePolicy = `{
  "allowed_models": ["mock/chat"],
  "minimum_requests": 2,
  "required_literals": [{"id":"public_context","value":"context-甲"}],
  "forbidden_literals": [
    {"id":"private_canary","value":"private-fixture"},
    {"id":"second_canary","value":"example-secret"}
  ]
}`

func mustParse(t *testing.T, raw string) *Policy {
	t.Helper()
	p, err := Parse([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestPolicyRejectsInvalidConfigurationWithoutEchoingIt(t *testing.T) {
	tests := []struct {
		name string
		raw  string
	}{
		{"duplicate field", `{"allowed_models":["do-not-print"],"minimum_requests":2,"minimum_requests":3}`},
		{"unknown field", `{"allowed_models":["mock/chat"],"minimum_requests":1,"do-not-print":true}`},
		{"no models", `{"allowed_models":[],"minimum_requests":1}`},
		{"duplicate model", `{"allowed_models":["do-not-print","do-not-print"],"minimum_requests":1}`},
		{"disallowed name", `{"allowed_models":["do-not-print!"],"minimum_requests":1}`},
		{"missing minimum", `{"allowed_models":["do-not-print"]}`},
		{"minimum too low", `{"allowed_models":["do-not-print"],"minimum_requests":0}`},
		{"minimum too high", `{"allowed_models":["do-not-print"],"minimum_requests":1001}`},
		{"invalid rule id", `{"allowed_models":["mock"],"minimum_requests":1,"required_literals":[{"id":"do-not-print?","value":"private-fixture"}]}`},
		{"rule id shared across policies", `{"allowed_models":["mock"],"minimum_requests":1,"required_literals":[{"id":"do-not-print","value":"one"}],"forbidden_literals":[{"id":"do-not-print","value":"two"}]}`},
		{"empty literal", `{"allowed_models":["mock"],"minimum_requests":1,"required_literals":[{"id":"do-not-print","value":""}]}`},
		{"null rule list", `{"allowed_models":["do-not-print"],"minimum_requests":1,"required_literals":null}`},
		{"trailing garbage", samplePolicy + " do-not-print"},
		{"large policy", samplePolicy + strings.Repeat(" ", MaxBytes)},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := Parse([]byte(test.raw))
			if err == nil {
				t.Fatal("expected configuration error")
			}
			for _, value := range []string{"do-not-print", "private-fixture"} {
				if strings.Contains(err.Error(), value) {
					t.Fatal("configuration value was exposed")
				}
			}
		})
	}
}

func TestInspectMatchesDecodedStringsWithoutJoiningParts(t *testing.T) {
	p := mustParse(t, samplePolicy)
	raw := []byte(`{
  "model":"mock/chat",
  "stream":true,
  "messages":[
    {"role":"system","content":"preserve context-\u7532"},
    {"role":"developer","content":[
      {"type":"text","text":"private-"},
      {"type":"text","text":"fixture"},
      {"type":"text","text":"PRIVATE-FIXTURE"}
    ]}
  ],
  "temperature":0.1,
  "max_tokens":10,
  "max_completion_tokens":20
}`)
	got := p.Inspect(raw)
	if len(got.Issues) != 0 || !reflect.DeepEqual(got.Seen, []string{"public_context"}) ||
		got.Model != "mock/chat" || !got.Stream {
		t.Fatalf("unexpected observation: %+v", got)
	}
}

func TestInspectRejectedRequestsDoNotContributeCoverageOrExposeText(t *testing.T) {
	p := mustParse(t, samplePolicy)
	raw := []byte(`{"model":"mock/chat","messages":[
  {"role":"assistant","content":"context-甲 private-fixture private-fixture"},
  {"role":"user","content":[{"type":"text","text":"example-secret"}]}
]}`)
	got := p.Inspect(raw)
	expected := []Issue{
		{Code: "forbidden_literal", Path: "$.messages[0].content", Rule: "private_canary"},
		{Code: "forbidden_literal", Path: "$.messages[1].content[0].text", Rule: "second_canary"},
	}
	if !reflect.DeepEqual(got.Issues, expected) || len(got.Seen) != 0 {
		t.Fatalf("unexpected observation: %+v", got)
	}
	output, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	for _, literal := range []string{"private-fixture", "example-secret", "context-甲"} {
		if strings.Contains(string(output), literal) {
			t.Fatal("request value was exposed")
		}
	}
}

func TestInspectRejectsUnsupportedOrMalformedRequests(t *testing.T) {
	p := mustParse(t, samplePolicy)
	tests := []struct {
		name string
		raw  string
		code string
		path string
	}{
		{"duplicate escaped key", `{"model":"mock/chat","\u006dodel":"do-not-print"}`, "duplicate_key", ""},
		{"nested duplicate", `{"model":"mock/chat","messages":[{"role":"system","content":"a","content":"do-not-print"}]}`, "duplicate_key", ""},
		{"duplicate null value", `{"model":null,"model":"do-not-print"}`, "duplicate_key", ""},
		{"trailing value", `{"model":"mock/chat","messages":[{"role":"system","content":"hi"}]} "do-not-print"`, "invalid_json", ""},
		{"malformed JSON", `{"model":"mock/chat","messages":[{"role":"system","content":"do-not-print"`, "invalid_json", ""},
		{"invalid UTF-8", string([]byte{0xff}), "invalid_json", ""},
		{"too deep", strings.Repeat("[", maxJSONDepth+1) + "0" + strings.Repeat("]", maxJSONDepth+1), "nesting_limit", ""},
		{"too large", strings.Repeat(" ", MaxBytes+1), "request_too_large", ""},
		{"root not object", `["do-not-print"]`, "invalid_shape", "$"},
		{"model not allowed", `{"model":"do-not-print","messages":[{"role":"user","content":"hello"}]}`, "model_not_allowed", "$.model"},
		{"wrong model type", `{"model":42,"messages":[{"role":"user","content":"hello"}]}`, "invalid_shape", "$.model"},
		{"opaque top-level", `{"model":"mock/chat","messages":[],"do-not-print":"actual text"}`, "unsupported_field", "$"},
		{"opaque message", `{"model":"mock/chat","messages":[{"role":"user","content":"a","do-not-print":{}}]}`, "unsupported_field", "$.messages[0]"},
		{"opaque part", `{"model":"mock/chat","messages":[{"role":"user","content":[{"type":"text","text":"a","do-not-print":42}]}]}`, "unsupported_field", "$.messages[0].content[0]"},
		{"unknown role", `{"model":"mock/chat","messages":[{"role":"do-not-print","content":"data"}]}`, "invalid_shape", "$.messages[0].role"},
		{"non-text part", `{"model":"mock/chat","messages":[{"role":"user","content":[{"type":"image_url","text":"do-not-print"}]}]}`, "invalid_shape", "$.messages[0].content[0].type"},
		{"non-string part", `{"model":"mock/chat","messages":[{"role":"user","content":[{"type":"text","text":true}]}]}`, "invalid_shape", "$.messages[0].content[0].text"},
		{"empty content array", `{"model":"mock/chat","messages":[{"role":"user","content":[]}]}`, "invalid_shape", "$.messages[0].content"},
		{"empty messages", `{"model":"mock/chat","messages":[]}`, "invalid_shape", "$.messages"},
		{"stream type", `{"model":"mock/chat","stream":"do-not-print","messages":[]}`, "invalid_shape", "$.stream"},
		{"temperature type", `{"model":"mock/chat","temperature":"do-not-print","messages":[]}`, "invalid_shape", "$.temperature"},
		{"temperature range", `{"model":"mock/chat","temperature":-0.01,"messages":[]}`, "invalid_shape", "$.temperature"},
		{"non-integer token limit", `{"model":"mock/chat","max_tokens":0.5,"messages":[]}`, "invalid_shape", "$.max_tokens"},
		{"negative token limit", `{"model":"mock/chat","max_completion_tokens":-2,"messages":[]}`, "invalid_shape", "$.max_completion_tokens"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			observation := p.Inspect([]byte(test.raw))
			issues := observation.Issues
			if len(issues) != 1 || issues[0] != (Issue{Code: test.code, Path: test.path}) {
				t.Fatalf("got %+v, want code %q at path %q", issues, test.code, test.path)
			}
			output, err := json.Marshal(observation)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(output), "do-not-print") {
				t.Fatal("rejected request key or value was exposed")
			}
		})
	}
}

func TestCoverageRequiresBothValidCountAndObservedRules(t *testing.T) {
	p := mustParse(t, samplePolicy)
	if got := p.Coverage(1, nil); !reflect.DeepEqual(got, []Issue{
		{Code: "minimum_requests_not_met"},
		{Code: "required_literal_missing", Rule: "public_context"},
	}) {
		t.Fatalf("unexpected issues: %+v", got)
	}
	if got := p.Coverage(2, nil); !reflect.DeepEqual(got, []Issue{
		{Code: "required_literal_missing", Rule: "public_context"},
	}) {
		t.Fatalf("unexpected issues: %+v", got)
	}
	if got := p.Coverage(1, map[string]bool{"public_context": true}); len(got) != 1 ||
		got[0].Code != "minimum_requests_not_met" {
		t.Fatalf("unexpected issues: %+v", got)
	}
	if issues := p.Coverage(2, map[string]bool{"public_context": true}); len(issues) != 0 {
		t.Fatalf("unexpected issues: %+v", issues)
	}
}
