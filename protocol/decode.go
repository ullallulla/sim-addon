package protocol

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"strings"
	"unicode/utf8"
)

// ReadRequest reads exactly one bounded JSON document. Unlike encoding/json's
// defaults, v1 rejects duplicate keys, nulls, and case-insensitive field aliases.
func ReadRequest(reader io.Reader) (*Request, *Error) {
	data, object, readError := readObject(reader)
	if readError != nil {
		return nil, readError
	}
	// Check the envelope version before interpreting fields belonging to a future
	// contract. New version-specific fields must not hide a version mismatch.
	number, ok := object["protocol_version"].(json.Number)
	if !ok {
		return nil, &Error{Code: "invalid_request", Message: "protocol_version must be an integer."}
	}
	version, err := number.Int64()
	if err != nil {
		return nil, &Error{Code: "invalid_request", Message: "protocol_version must be an integer."}
	}
	if version != Version {
		return nil, &Error{Code: "unsupported_protocol_version", Message: "Only protocol version 1 is supported.",
			Issues: []Issue{{Path: "protocol_version", Message: "Expected 1."}}}
	}
	var request Request
	if err := decodeObject(data, object, &request); err != nil {
		return nil, err
	}
	if err := request.Validate(); err != nil {
		return nil, err
	}
	return &request, nil
}

// DecodeObject applies the export transport's size, ambiguity and field-name
// checks to another typed envelope. The caller validates its required fields.
// RawMessage properties are validated by their owning schema.
func DecodeObject(reader io.Reader, target any) *Error {
	data, object, err := readObject(reader)
	if err != nil {
		return err
	}
	return decodeObject(data, object, target)
}

func decodeObject(data []byte, object map[string]any, target any) *Error {
	if issue := unknownField(object, reflect.TypeOf(target), ""); issue != nil {
		return &Error{Code: "invalid_request", Message: "Request contains an unknown field.", Issues: []Issue{*issue}}
	}
	if err := json.Unmarshal(data, target); err != nil {
		return &Error{Code: "invalid_json", Message: err.Error()}
	}
	return nil
}

func readObject(reader io.Reader) ([]byte, map[string]any, *Error) {
	data, err := io.ReadAll(io.LimitReader(reader, MaxRequestBytes+1))
	if err != nil {
		return nil, nil, &Error{Code: "invalid_json", Message: "Could not read the request body."}
	}
	if len(data) > MaxRequestBytes {
		return nil, nil, &Error{Code: "request_too_large", Message: "Request exceeds the 256 KiB limit."}
	}
	if !utf8.Valid(data) {
		return nil, nil, &Error{Code: "invalid_json", Message: "Request must be valid UTF-8."}
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	value, err := readValue(decoder, 0)
	if err == nil {
		if _, tailErr := decoder.Token(); tailErr != io.EOF {
			err = fmt.Errorf("expected exactly one JSON document")
		}
	}
	if err != nil {
		return nil, nil, &Error{Code: "invalid_json", Message: err.Error()}
	}
	object, ok := value.(map[string]any)
	if !ok {
		return nil, nil, &Error{Code: "invalid_json", Message: "Request must be a JSON object."}
	}
	return data, object, nil
}

func readValue(decoder *json.Decoder, depth int) (any, error) {
	if depth > 32 {
		return nil, fmt.Errorf("JSON nesting exceeds the depth limit")
	}
	token, err := decoder.Token()
	if err != nil {
		return nil, err
	}
	if token == nil {
		return nil, fmt.Errorf("null is not allowed; omit optional fields and use [] for empty lists")
	}
	switch token {
	case json.Delim('{'):
		object := make(map[string]any)
		for decoder.More() {
			keyToken, err := decoder.Token()
			if err != nil {
				return nil, err
			}
			key, ok := keyToken.(string)
			if !ok {
				return nil, fmt.Errorf("object keys must be strings")
			}
			if _, exists := object[key]; exists {
				return nil, fmt.Errorf("duplicate JSON field %q", key)
			}
			value, err := readValue(decoder, depth+1)
			if err != nil {
				return nil, err
			}
			object[key] = value
		}
		_, err := decoder.Token()
		return object, err
	case json.Delim('['):
		array := make([]any, 0)
		for decoder.More() {
			value, err := readValue(decoder, depth+1)
			if err != nil {
				return nil, err
			}
			array = append(array, value)
		}
		_, err := decoder.Token()
		return array, err
	default:
		return token, nil
	}
}

func unknownField(value any, target reflect.Type, path string) *Issue {
	for target.Kind() == reflect.Pointer {
		target = target.Elem()
	}
	switch target.Kind() {
	case reflect.Struct:
		object, ok := value.(map[string]any)
		if !ok {
			return nil // The typed decoder reports shape/type mismatches.
		}
		fields := make(map[string]reflect.Type)
		for i := 0; i < target.NumField(); i++ {
			field := target.Field(i)
			fields[strings.Split(field.Tag.Get("json"), ",")[0]] = field.Type
		}
		for _, key := range sortedKeys(object) {
			fieldType, exists := fields[key]
			fieldPath := joinPath(path, key)
			if !exists {
				return &Issue{Path: fieldPath, Message: "Unknown field; names are case-sensitive."}
			}
			if issue := unknownField(object[key], fieldType, fieldPath); issue != nil {
				return issue
			}
		}
	case reflect.Map:
		if object, ok := value.(map[string]any); ok {
			for _, key := range sortedKeys(object) {
				if issue := unknownField(object[key], target.Elem(), joinPath(path, key)); issue != nil {
					return issue
				}
			}
		}
	case reflect.Slice:
		if array, ok := value.([]any); ok {
			for i, element := range array {
				if issue := unknownField(element, target.Elem(), fmt.Sprintf("%s[%d]", path, i)); issue != nil {
					return issue
				}
			}
		}
	}
	return nil
}
