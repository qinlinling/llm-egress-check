package policy

import (
	"encoding/json"
	"errors"
	"regexp"
)

// MaxBytes bounds both policies and captured request bodies.
const MaxBytes = 256 * 1024

const (
	maxModels       = 64
	maxRules        = 64
	maxLiteralBytes = 1024
)

var (
	modelName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_./:-]{0,127}$`)
	ruleID    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)
)

// Issue contains only a stable code, a schema path, and an optional configured rule ID.
type Issue struct {
	Code string `json:"code"`
	Path string `json:"path,omitempty"`
	Rule string `json:"rule,omitempty"`
}

// Observation reports an inspected request. Seen is populated only when there are no issues.
type Observation struct {
	Model  string
	Stream bool
	Seen   []string
	Issues []Issue
}

type literal struct {
	id    string
	value string
}

// Policy holds the request contract and capture-wide coverage requirements.
type Policy struct {
	allowedModels   map[string]bool
	minimumRequests int
	required        []literal
	forbidden       []literal
}

// Parse loads a UTF-8 JSON policy. Its errors never include policy values or keys.
func Parse(raw []byte) (*Policy, error) {
	value, err := decodeJSON(raw)
	if err != nil {
		if err == errTooLarge {
			return nil, errors.New("policy exceeds 256 KiB")
		}
		return nil, errors.New("policy JSON must contain one UTF-8 value with unique keys and bounded nesting")
	}
	object, ok := value.(map[string]any)
	if !ok {
		return nil, errors.New("policy must be a JSON object")
	}
	for key := range object {
		switch key {
		case "allowed_models", "minimum_requests", "required_literals", "forbidden_literals":
		default:
			return nil, errors.New("policy contains an unsupported field")
		}
	}

	models, ok := object["allowed_models"].([]any)
	if !ok || len(models) == 0 || len(models) > maxModels {
		return nil, errors.New("allowed_models must contain 1 to 64 model names")
	}
	allowed := make(map[string]bool, len(models))
	for _, item := range models {
		model, ok := item.(string)
		if !ok || !modelName.MatchString(model) || allowed[model] {
			return nil, errors.New("allowed_models requires unique model names with 1 to 128 identifier characters")
		}
		allowed[model] = true
	}
	minimum, ok := integer(object["minimum_requests"])
	if !ok || minimum < 1 || minimum > 1000 {
		return nil, errors.New("minimum_requests must be an integer from 1 to 1000")
	}

	ids := make(map[string]bool)
	required, err := readLiterals(object, "required_literals", ids)
	if err != nil {
		return nil, err
	}
	forbidden, err := readLiterals(object, "forbidden_literals", ids)
	if err != nil {
		return nil, err
	}
	return &Policy{allowedModels: allowed, minimumRequests: int(minimum), required: required, forbidden: forbidden}, nil
}

func readLiterals(object map[string]any, field string, ids map[string]bool) ([]literal, error) {
	value, exists := object[field]
	if !exists {
		return nil, nil
	}
	array, ok := value.([]any)
	if !ok {
		return nil, errors.New("literal rules must be arrays")
	}
	if len(ids)+len(array) > maxRules {
		return nil, errors.New("policy allows up to 64 literal rules total")
	}
	rules := make([]literal, 0, len(array))
	for _, item := range array {
		rule, ok := item.(map[string]any)
		if !ok || len(rule) != 2 {
			return nil, errors.New("literal rule must contain only id and value")
		}
		id, hasID := rule["id"].(string)
		text, hasText := rule["value"].(string)
		if !hasID || !ruleID.MatchString(id) || ids[id] {
			return nil, errors.New("literal rule ids must be unique and contain 1 to 64 identifier characters")
		}
		if !hasText || text == "" || len(text) > maxLiteralBytes {
			return nil, errors.New("literal rule value must be a nonempty string of up to 1024 bytes")
		}
		ids[id] = true
		rules = append(rules, literal{id: id, value: text})
	}
	return rules, nil
}

func integer(value any) (int64, bool) {
	number, ok := value.(json.Number)
	if !ok {
		return 0, false
	}
	result, err := number.Int64()
	return result, err == nil
}

// Coverage checks counts and required literals across policy-allowed requests.
func (p *Policy) Coverage(validRequests int, seen map[string]bool) []Issue {
	var issues []Issue
	if validRequests < p.minimumRequests {
		issues = append(issues, Issue{Code: "minimum_requests_not_met"})
	}
	for _, rule := range p.required {
		if !seen[rule.id] {
			issues = append(issues, Issue{Code: "required_literal_missing", Rule: rule.id})
		}
	}
	return issues
}
