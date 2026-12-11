package model

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

var namePattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]*$`)
var fieldPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
var numericPattern = regexp.MustCompile(`^[+-]?(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:[eE][+-]?[0-9]+)?$`)
var uuidPattern = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// Model is a named, strictly typed data shape shared by inputs and SQL results.
type Model struct {
	Name   string  `json:"-"`
	Fields []Field `json:"fields"`
}

// Field describes a model value and its validation rules.
type Field struct {
	Name      string            `json:"name"`
	Type      string            `json:"type"`
	Required  bool              `json:"required,omitempty"`
	Nullable  bool              `json:"nullable,omitempty"`
	Default   json.RawMessage   `json:"default,omitempty"`
	Min       string            `json:"min,omitempty"`
	Max       string            `json:"max,omitempty"`
	MinLength int               `json:"min_length,omitempty"`
	MaxLength int               `json:"max_length,omitempty"`
	Pattern   string            `json:"pattern,omitempty"`
	Enum      []json.RawMessage `json:"enum,omitempty"`
}

func (m Model) Validate() error {
	if !namePattern.MatchString(m.Name) {
		return fmt.Errorf("invalid model name %q", m.Name)
	}
	if len(m.Fields) == 0 {
		return fmt.Errorf("model %q must define at least one field", m.Name)
	}
	seen := make(map[string]bool, len(m.Fields))
	for _, field := range m.Fields {
		if !fieldPattern.MatchString(field.Name) {
			return fmt.Errorf("model %q has invalid field name %q", m.Name, field.Name)
		}
		if seen[field.Name] {
			return fmt.Errorf("model %q has duplicate field %q", m.Name, field.Name)
		}
		seen[field.Name] = true
		if !validType(field.Type) {
			return fmt.Errorf("field %q has unsupported type %q", field.Name, field.Type)
		}
		if err := field.validateRules(); err != nil {
			return fmt.Errorf("field %q: %w", field.Name, err)
		}
		if len(field.Default) > 0 {
			value, err := decodeJSON(field.Default)
			if err != nil {
				return fmt.Errorf("field %q has an invalid JSON default", field.Name)
			}
			if _, err = field.convertAndValidate(value); err != nil {
				return fmt.Errorf("field %q has an invalid default: %w", field.Name, err)
			}
		}
		for i, raw := range field.Enum {
			value, err := decodeJSON(raw)
			if err != nil {
				return fmt.Errorf("field %q has an invalid enum value at index %d", field.Name, i)
			}
			if value == nil && field.Nullable {
				continue
			}
			if _, err = field.convertAndValidate(value); err != nil {
				return fmt.Errorf("field %q has an invalid enum value at index %d", field.Name, i)
			}
		}
	}
	return nil
}

func (f Field) validateRules() error {
	if f.Nullable && f.Required {
		// Required means present; nullable permits an explicit null value.
	}
	if f.MinLength < 0 || f.MaxLength < 0 || f.MinLength > 0 && f.MaxLength > 0 && f.MinLength > f.MaxLength {
		return errors.New("string length limits are invalid")
	}
	if f.MinLength > 0 || f.MaxLength > 0 || f.Pattern != "" {
		if f.Type != "text" {
			return errors.New("string rules require type text")
		}
	}
	if f.Min != "" || f.Max != "" {
		if f.Type != "int64" && f.Type != "numeric" {
			return errors.New("numeric bounds require type int64 or numeric")
		}
		if f.Min != "" && !numericPattern.MatchString(f.Min) || f.Max != "" && !numericPattern.MatchString(f.Max) {
			return errors.New("numeric bounds must be valid numbers")
		}
		if f.Type == "int64" {
			if f.Min != "" {
				if _, err := strconv.ParseInt(f.Min, 10, 64); err != nil {
					return errors.New("integer minimum must be an int64")
				}
			}
			if f.Max != "" {
				if _, err := strconv.ParseInt(f.Max, 10, 64); err != nil {
					return errors.New("integer maximum must be an int64")
				}
			}
		}
		if f.Min != "" && f.Max != "" {
			min, _ := parseNumber(f.Min)
			max, _ := parseNumber(f.Max)
			if min.Cmp(max) > 0 {
				return errors.New("minimum exceeds maximum")
			}
		}
	}
	if f.Pattern != "" {
		if _, err := regexp.Compile(f.Pattern); err != nil {
			return fmt.Errorf("invalid RE2 pattern: %w", err)
		}
	}
	seen := map[string]bool{}
	for _, raw := range f.Enum {
		if string(raw) == "" {
			return errors.New("enum values must be JSON values")
		}
		key := string(bytes.TrimSpace(raw))
		if seen[key] {
			return errors.New("enum contains duplicate values")
		}
		seen[key] = true
	}
	return nil
}

// Normalize validates and converts known model fields. Unknown keys fail so SQL
// result models cannot silently conceal a misspelled or unexpected column.
func (m Model) Normalize(values map[string]any) (map[string]any, error) {
	if err := m.Validate(); err != nil {
		return nil, err
	}
	fields := make(map[string]Field, len(m.Fields))
	for _, field := range m.Fields {
		fields[field.Name] = field
	}
	for name := range values {
		if _, ok := fields[name]; !ok {
			return nil, fmt.Errorf("unknown field %q in model %q", name, m.Name)
		}
	}
	out := make(map[string]any, len(m.Fields))
	for _, field := range m.Fields {
		value, exists := values[field.Name]
		if !exists {
			if len(field.Default) > 0 {
				var err error
				value, err = decodeJSON(field.Default)
				if err != nil {
					return nil, fmt.Errorf("invalid configured default for %q", field.Name)
				}
				exists = true
			} else if field.Required {
				return nil, fmt.Errorf("required field %q is missing", field.Name)
			} else {
				continue
			}
		}
		normalized, err := field.convertAndValidate(value)
		if err != nil {
			return nil, fmt.Errorf("invalid field %q: %w", field.Name, err)
		}
		out[field.Name] = normalized
	}
	return out, nil
}

// Convert applies one field's type and rules to a value.
func (f Field) Convert(value any) (any, error) { return f.convertAndValidate(value) }

func (f Field) convertAndValidate(value any) (any, error) {
	if value == nil {
		if f.Nullable {
			return nil, nil
		}
		return nil, errors.New("null is not allowed")
	}
	converted, err := convert(f.Type, value)
	if err != nil {
		return nil, err
	}
	switch f.Type {
	case "text":
		text := converted.(string)
		length := utf8.RuneCountInString(text)
		if f.MinLength > 0 && length < f.MinLength || f.MaxLength > 0 && length > f.MaxLength {
			return nil, errors.New("string length is outside configured bounds")
		}
		if f.Pattern != "" && !regexp.MustCompile(f.Pattern).MatchString(text) {
			return nil, errors.New("string does not match configured pattern")
		}
	case "int64", "numeric":
		number := fmt.Sprint(converted)
		if f.Type == "int64" {
			number = strconv.FormatInt(converted.(int64), 10)
		}
		value, _ := parseNumber(number)
		if f.Min != "" {
			min, _ := parseNumber(f.Min)
			if value.Cmp(min) < 0 {
				return nil, errors.New("number is below configured minimum")
			}
		}
		if f.Max != "" {
			max, _ := parseNumber(f.Max)
			if value.Cmp(max) > 0 {
				return nil, errors.New("number is above configured maximum")
			}
		}
	}
	if len(f.Enum) > 0 {
		got, _ := json.Marshal(converted)
		for _, raw := range f.Enum {
			enumValue, decodeErr := decodeJSON(raw)
			if decodeErr != nil {
				continue
			}
			typed, convertErr := convert(f.Type, enumValue)
			if convertErr != nil {
				continue
			}
			encoded, _ := json.Marshal(typed)
			if bytes.Equal(got, encoded) {
				return converted, nil
			}
		}
		return nil, errors.New("value is not in configured enum")
	}
	return converted, nil
}

func validType(typ string) bool {
	switch typ {
	case "text", "bool", "int64", "numeric", "uuid", "json", "timestamptz":
		return true
	default:
		return false
	}
}

func SupportedType(typ string) bool { return validType(typ) }

func convert(typ string, raw any) (any, error) {
	switch typ {
	case "text":
		if value, ok := raw.(string); ok {
			return value, nil
		}
		return nil, errors.New("expected text")
	case "bool":
		switch value := raw.(type) {
		case bool:
			return value, nil
		case string:
			return strconv.ParseBool(value)
		default:
			return nil, errors.New("expected boolean")
		}
	case "int64":
		text, ok := numericString(raw)
		if !ok || !regexp.MustCompile(`^[+-]?[0-9]+$`).MatchString(text) {
			return nil, errors.New("expected integer")
		}
		return strconv.ParseInt(text, 10, 64)
	case "numeric":
		text, ok := numericString(raw)
		if !ok || !numericPattern.MatchString(text) {
			return nil, errors.New("expected numeric value")
		}
		return text, nil
	case "uuid":
		text, ok := raw.(string)
		if !ok || !uuidPattern.MatchString(text) {
			return nil, errors.New("expected UUID")
		}
		return strings.ToLower(text), nil
	case "json":
		var data []byte
		if rawData, ok := raw.(json.RawMessage); ok {
			data = rawData
		} else if text, ok := raw.(string); ok {
			data = []byte(text)
		} else {
			var err error
			data, err = json.Marshal(raw)
			if err != nil {
				return nil, errors.New("expected JSON value")
			}
		}
		value, err := decodeJSON(data)
		if err != nil {
			return nil, errors.New("expected valid JSON")
		}
		if depth(value) > 32 {
			return nil, errors.New("JSON nesting exceeds 32 levels")
		}
		return json.RawMessage(data), nil
	case "timestamptz":
		switch value := raw.(type) {
		case time.Time:
			return value.UTC(), nil
		case string:
			parsed, err := time.Parse(time.RFC3339Nano, value)
			if err != nil {
				return nil, errors.New("expected RFC 3339 timestamp")
			}
			return parsed.UTC(), nil
		default:
			return nil, errors.New("expected timestamp")
		}
	default:
		return nil, fmt.Errorf("unsupported type %q", typ)
	}
}

func numericString(raw any) (string, bool) {
	switch value := raw.(type) {
	case string:
		return value, true
	case json.Number:
		return string(value), true
	case int:
		return strconv.Itoa(value), true
	case int32:
		return strconv.FormatInt(int64(value), 10), true
	case int64:
		return strconv.FormatInt(value, 10), true
	default:
		return "", false
	}
}

func parseNumber(text string) (*big.Rat, error) {
	value, ok := new(big.Rat).SetString(text)
	if !ok {
		return nil, errors.New("invalid numeric value")
	}
	return value, nil
}

func decodeJSON(data []byte) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return nil, errors.New("trailing JSON value")
	}
	return value, nil
}

func depth(value any) int {
	switch item := value.(type) {
	case []any:
		max := 0
		for _, child := range item {
			if childDepth := depth(child); childDepth > max {
				max = childDepth
			}
		}
		return max + 1
	case map[string]any:
		max := 0
		for _, child := range item {
			if childDepth := depth(child); childDepth > max {
				max = childDepth
			}
		}
		return max + 1
	default:
		return 0
	}
}
