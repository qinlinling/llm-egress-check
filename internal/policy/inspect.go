package policy

import (
	"encoding/json"
	"fmt"
	"strings"
)

const (
	maxMessages = 256
	maxParts    = 256
)

type textPart struct {
	path string
	text string
}

// Inspect checks the text-only chat request before evaluating exact literal matches.
func (p *Policy) Inspect(raw []byte) Observation {
	value, err := decodeJSON(raw)
	if err != nil {
		return rejected(err.Error(), "")
	}
	object, ok := value.(map[string]any)
	if !ok {
		return rejected("invalid_shape", "$")
	}
	for key := range object {
		switch key {
		case "model", "messages", "stream", "temperature", "max_tokens", "max_completion_tokens":
		default:
			return rejected("unsupported_field", "$")
		}
	}

	model, ok := object["model"].(string)
	if !ok || model == "" {
		return rejected("invalid_shape", "$.model")
	}
	if !p.allowedModels[model] {
		return rejected("model_not_allowed", "$.model")
	}

	observation := Observation{Model: model}
	if value, exists := object["stream"]; exists {
		stream, ok := value.(bool)
		if !ok {
			return rejected("invalid_shape", "$.stream")
		}
		observation.Stream = stream
	}
	if value, exists := object["temperature"]; exists {
		number, ok := value.(json.Number)
		if !ok {
			return rejected("invalid_shape", "$.temperature")
		}
		temperature, err := number.Float64()
		if err != nil || temperature < 0 || temperature > 2 {
			return rejected("invalid_shape", "$.temperature")
		}
	}
	for _, field := range []string{"max_tokens", "max_completion_tokens"} {
		if value, exists := object[field]; exists {
			number, ok := integer(value)
			if !ok || number < 1 {
				return rejected("invalid_shape", "$."+field)
			}
		}
	}

	parts, issue := readMessages(object["messages"])
	if issue.Code != "" {
		return Observation{Issues: []Issue{issue}}
	}
	for _, rule := range p.forbidden {
		if path := firstMatch(parts, rule.value); path != "" {
			observation.Issues = append(observation.Issues, Issue{
				Code: "forbidden_literal", Path: path, Rule: rule.id,
			})
		}
	}
	if len(observation.Issues) != 0 {
		return observation
	}
	for _, rule := range p.required {
		if firstMatch(parts, rule.value) != "" {
			observation.Seen = append(observation.Seen, rule.id)
		}
	}
	return observation
}

func readMessages(value any) ([]textPart, Issue) {
	messages, ok := value.([]any)
	if !ok || len(messages) == 0 || len(messages) > maxMessages {
		return nil, Issue{Code: "invalid_shape", Path: "$.messages"}
	}

	var parts []textPart
	for i, value := range messages {
		path := fmt.Sprintf("$.messages[%d]", i)
		message, ok := value.(map[string]any)
		if !ok {
			return nil, Issue{Code: "invalid_shape", Path: path}
		}
		for key := range message {
			if key != "role" && key != "content" {
				return nil, Issue{Code: "unsupported_field", Path: path}
			}
		}
		role, _ := message["role"].(string)
		switch role {
		case "user", "assistant", "system", "developer":
		default:
			return nil, Issue{Code: "invalid_shape", Path: path + ".role"}
		}
		content, issue := readContent(message["content"], path+".content")
		if issue.Code != "" {
			return nil, issue
		}
		parts = append(parts, content...)
	}
	return parts, Issue{}
}

func readContent(value any, path string) ([]textPart, Issue) {
	if text, ok := value.(string); ok {
		return []textPart{{path: path, text: text}}, Issue{}
	}
	items, ok := value.([]any)
	if !ok || len(items) == 0 || len(items) > maxParts {
		return nil, Issue{Code: "invalid_shape", Path: path}
	}
	parts := make([]textPart, 0, len(items))
	for i, value := range items {
		itemPath := fmt.Sprintf("%s[%d]", path, i)
		item, ok := value.(map[string]any)
		if !ok {
			return nil, Issue{Code: "invalid_shape", Path: itemPath}
		}
		for key := range item {
			if key != "type" && key != "text" {
				return nil, Issue{Code: "unsupported_field", Path: itemPath}
			}
		}
		kind, _ := item["type"].(string)
		if kind != "text" {
			return nil, Issue{Code: "invalid_shape", Path: itemPath + ".type"}
		}
		text, ok := item["text"].(string)
		if !ok {
			return nil, Issue{Code: "invalid_shape", Path: itemPath + ".text"}
		}
		parts = append(parts, textPart{path: itemPath + ".text", text: text})
	}
	return parts, Issue{}
}

func firstMatch(parts []textPart, literal string) string {
	for _, part := range parts {
		if strings.Contains(part.text, literal) {
			return part.path
		}
	}
	return ""
}

func rejected(code, path string) Observation {
	return Observation{Issues: []Issue{{Code: code, Path: path}}}
}
