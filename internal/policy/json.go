package policy

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"unicode/utf8"
)

const maxJSONDepth = 32

var (
	errInvalidJSON = errors.New("invalid_json")
	errDuplicate   = errors.New("duplicate_key")
	errDepthLimit  = errors.New("nesting_limit")
	errTooLarge    = errors.New("request_too_large")
)

func decodeJSON(raw []byte) (any, error) {
	if len(raw) > MaxBytes {
		return nil, errTooLarge
	}
	if !utf8.Valid(raw) {
		return nil, errInvalidJSON
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	value, err := readJSON(decoder, 0)
	if err != nil {
		return nil, err
	}
	if _, err = decoder.Token(); err != io.EOF {
		return nil, errInvalidJSON
	}
	return value, nil
}

func readJSON(decoder *json.Decoder, depth int) (any, error) {
	token, err := decoder.Token()
	if err != nil {
		return nil, errInvalidJSON
	}
	delimiter, isDelimiter := token.(json.Delim)
	if !isDelimiter {
		return token, nil
	}
	if depth >= maxJSONDepth {
		return nil, errDepthLimit
	}
	switch delimiter {
	case '{':
		object := make(map[string]any)
		for decoder.More() {
			keyToken, err := decoder.Token()
			key, isString := keyToken.(string)
			if err != nil || !isString {
				return nil, errInvalidJSON
			}
			if _, exists := object[key]; exists {
				return nil, errDuplicate
			}
			value, err := readJSON(decoder, depth+1)
			if err != nil {
				return nil, err
			}
			object[key] = value
		}
		if err := readClose(decoder, '}'); err != nil {
			return nil, err
		}
		return object, nil
	case '[':
		var array []any
		for decoder.More() {
			value, err := readJSON(decoder, depth+1)
			if err != nil {
				return nil, err
			}
			array = append(array, value)
		}
		if err := readClose(decoder, ']'); err != nil {
			return nil, err
		}
		return array, nil
	default:
		return nil, errInvalidJSON
	}
}

func readClose(decoder *json.Decoder, expected json.Delim) error {
	token, err := decoder.Token()
	if err != nil || token != expected {
		return errInvalidJSON
	}
	return nil
}
