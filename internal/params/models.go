package params

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"unicode"

	"github.com/docup1/caddy-reactive-sql/internal/model"
)

const MaxJSONBodyBytes = 1 << 20

var ErrBodyTooLarge = errors.New("request body too large")

type Placeholder func(string) (any, bool)

type Binding struct {
	Field  string `json:"field"`
	Source string `json:"source"`
}

// SourceContext holds typed values produced earlier in the current request
// chain and parses the JSON body once, restoring it for downstream handlers.
type SourceContext struct {
	mu         sync.RWMutex
	bodyLoaded bool
	body       map[string]any
	bodyErr    error
	inputs     map[string]map[string]any
	results    map[string]map[string]any
}

func NewSourceContext() *SourceContext {
	return &SourceContext{inputs: make(map[string]map[string]any), results: make(map[string]map[string]any)}
}

func (s *SourceContext) SetInput(name string, values map[string]any) error {
	if s == nil || !validReferenceName(name) {
		return errors.New("invalid input name")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.inputs[name] = cloneValues(values)
	return nil
}

func (s *SourceContext) Input(name string) (map[string]any, bool) {
	if s == nil {
		return nil, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	values, ok := s.inputs[name]
	return cloneValues(values), ok
}

func (s *SourceContext) SetResult(name string, values map[string]any) error {
	if s == nil || !validReferenceName(name) {
		return errors.New("invalid result name")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.results[name] = cloneValues(values)
	return nil
}

func (s *SourceContext) Result(name string) (map[string]any, bool) {
	if s == nil {
		return nil, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	values, ok := s.results[name]
	return cloneValues(values), ok
}

func (s *SourceContext) DeleteResult(name string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	delete(s.results, name)
	s.mu.Unlock()
}

func (s *SourceContext) ResolveModel(r *http.Request, schema model.Model, bindings []Binding, placeholder Placeholder) (map[string]any, error) {
	if s == nil {
		return nil, errors.New("request source context is missing")
	}
	provided := make(map[string]any, len(bindings))
	seen := make(map[string]bool, len(bindings))
	known := make(map[string]bool, len(schema.Fields))
	for _, field := range schema.Fields {
		known[field.Name] = true
	}
	for _, binding := range bindings {
		if !known[binding.Field] {
			return nil, fmt.Errorf("input binds unknown model field %q", binding.Field)
		}
		if seen[binding.Field] {
			return nil, fmt.Errorf("input field %q is bound more than once", binding.Field)
		}
		if err := ValidateSource(binding.Source); err != nil {
			return nil, err
		}
		seen[binding.Field] = true
		value, found, err := s.resolve(r, binding.Source, placeholder)
		if err != nil {
			return nil, fmt.Errorf("resolving input field %q: %w", binding.Field, err)
		}
		if found {
			provided[binding.Field] = value
		}
	}
	return schema.Normalize(provided)
}

func (s *SourceContext) ResolveValue(r *http.Request, source string, placeholder Placeholder) (any, bool, error) {
	if s == nil {
		return nil, false, errors.New("request source context is missing")
	}
	if err := ValidateSource(source); err != nil {
		return nil, false, err
	}
	return s.resolve(r, source, placeholder)
}

func ValidateSource(source string) error {
	switch {
	case strings.HasPrefix(source, "body."):
		path := strings.TrimPrefix(source, "body.")
		if !validObjectPath(path) {
			return fmt.Errorf("invalid body source %q", source)
		}
	case strings.HasPrefix(source, "query."), strings.HasPrefix(source, "header."), strings.HasPrefix(source, "cookie."):
		parts := strings.SplitN(source, ".", 2)
		if len(parts) != 2 || parts[1] == "" {
			return fmt.Errorf("invalid source %q", source)
		}
	case strings.HasPrefix(source, "literal."):
		return nil
	case strings.HasPrefix(source, "input.") || strings.HasPrefix(source, "result."):
		parts := strings.Split(source, ".")
		if len(parts) != 3 || !validReferenceName(parts[1]) || !validFieldName(parts[2]) {
			return fmt.Errorf("invalid source %q", source)
		}
	case strings.HasPrefix(source, "{") && strings.HasSuffix(source, "}"):
		name := strings.TrimSuffix(strings.TrimPrefix(source, "{"), "}")
		if name == "" || strings.ContainsAny(name, "{} \t\r\n") {
			return fmt.Errorf("invalid placeholder source %q", source)
		}
	default:
		return fmt.Errorf("invalid source %q", source)
	}
	return nil
}

func (s *SourceContext) resolve(r *http.Request, source string, placeholder Placeholder) (any, bool, error) {
	switch {
	case strings.HasPrefix(source, "body."):
		body, err := s.readBody(r)
		if err != nil {
			return nil, false, err
		}
		var current any = body
		for _, key := range strings.Split(strings.TrimPrefix(source, "body."), ".") {
			object, ok := current.(map[string]any)
			if !ok {
				return nil, false, nil
			}
			current, ok = object[key]
			if !ok {
				return nil, false, nil
			}
		}
		return current, true, nil
	case strings.HasPrefix(source, "query."):
		values := r.URL.Query()[strings.TrimPrefix(source, "query.")]
		if len(values) > 1 {
			return nil, false, errors.New("ambiguous query parameter")
		}
		if len(values) == 1 {
			return values[0], true, nil
		}
		return nil, false, nil
	case strings.HasPrefix(source, "header."):
		values := r.Header.Values(strings.TrimPrefix(source, "header."))
		if len(values) > 1 {
			return nil, false, errors.New("ambiguous header")
		}
		if len(values) == 1 {
			return values[0], true, nil
		}
		return nil, false, nil
	case strings.HasPrefix(source, "cookie."):
		name := strings.TrimPrefix(source, "cookie.")
		var found string
		count := 0
		for _, cookie := range r.Cookies() {
			if cookie.Name == name {
				found = cookie.Value
				count++
			}
		}
		if count > 1 {
			return nil, false, errors.New("ambiguous cookie")
		}
		return found, count == 1, nil
	case strings.HasPrefix(source, "literal."):
		return strings.TrimPrefix(source, "literal."), true, nil
	case strings.HasPrefix(source, "{"):
		if placeholder == nil {
			return nil, false, nil
		}
		name := strings.TrimSuffix(strings.TrimPrefix(source, "{"), "}")
		value, ok := placeholder(name)
		return value, ok, nil
	case strings.HasPrefix(source, "input.") || strings.HasPrefix(source, "result."):
		parts := strings.Split(source, ".")
		var values map[string]any
		var ok bool
		if parts[0] == "input" {
			values, ok = s.Input(parts[1])
		} else {
			values, ok = s.Result(parts[1])
		}
		if !ok {
			return nil, false, nil
		}
		value, found := values[parts[2]]
		return value, found, nil
	default:
		return nil, false, errors.New("unsupported source")
	}
}

func (s *SourceContext) readBody(r *http.Request) (map[string]any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.bodyLoaded {
		return cloneObject(s.body), s.bodyErr
	}
	s.bodyLoaded = true
	if r.Body == nil || r.Body == http.NoBody {
		s.body = map[string]any{}
		return cloneObject(s.body), nil
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, MaxJSONBodyBytes+1))
	r.Body = io.NopCloser(bytes.NewReader(data))
	if err != nil {
		s.bodyErr = errors.New("cannot read JSON request body")
		return nil, s.bodyErr
	}
	if len(data) > MaxJSONBodyBytes {
		s.bodyErr = ErrBodyTooLarge
		return nil, s.bodyErr
	}
	if len(data) == 0 {
		s.body = map[string]any{}
		return cloneObject(s.body), nil
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		s.bodyErr = errors.New("invalid JSON request body")
		return nil, s.bodyErr
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		s.bodyErr = errors.New("invalid JSON request body")
		return nil, s.bodyErr
	}
	object, ok := value.(map[string]any)
	if !ok {
		s.bodyErr = errors.New("JSON request body must be an object")
		return nil, s.bodyErr
	}
	if jsonDepth(object) > 32 {
		s.bodyErr = errors.New("JSON request body nesting exceeds 32 levels")
		return nil, s.bodyErr
	}
	s.body = object
	return cloneObject(s.body), nil
}

func cloneValues(values map[string]any) map[string]any {
	if values == nil {
		return nil
	}
	copy := make(map[string]any, len(values))
	for key, value := range values {
		copy[key] = value
	}
	return copy
}

func cloneObject(object map[string]any) map[string]any { return cloneValues(object) }
func validReferenceName(value string) bool {
	if value == "" || !isAlpha(value[0]) {
		return false
	}
	for i := 1; i < len(value); i++ {
		c := value[i]
		if !isAlpha(c) && !(c >= '0' && c <= '9') && c != '_' && c != '-' {
			return false
		}
	}
	return true
}
func validFieldName(value string) bool {
	if value == "" || !(value[0] == '_' || isAlpha(value[0])) {
		return false
	}
	for i := 1; i < len(value); i++ {
		if !(value[i] == '_' || isAlpha(value[i]) || value[i] >= '0' && value[i] <= '9') {
			return false
		}
	}
	return true
}
func validObjectPath(value string) bool {
	for _, segment := range strings.Split(value, ".") {
		if segment == "" {
			return false
		}
		for _, char := range segment {
			if !(unicode.IsLetter(char) || unicode.IsDigit(char) || char == '_' || char == '-') {
				return false
			}
		}
	}
	return true
}
func isAlpha(c byte) bool { return c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' }
func jsonDepth(value any) int {
	switch item := value.(type) {
	case []any:
		max := 0
		for _, child := range item {
			if d := jsonDepth(child); d > max {
				max = d
			}
		}
		return max + 1
	case map[string]any:
		max := 0
		for _, child := range item {
			if d := jsonDepth(child); d > max {
				max = d
			}
		}
		return max + 1
	default:
		return 0
	}
}
