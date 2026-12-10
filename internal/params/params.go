package params

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var ErrBodyTooLarge = errors.New("request body too large")
var uuidPattern = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
var numericPattern = regexp.MustCompile(`^[+-]?(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:[eE][+-]?[0-9]+)?$`)

type Param struct {
	Source   string `json:"source"`
	Type     string `json:"type"`
	Optional bool   `json:"optional,omitempty"`
}
type Placeholder func(string) (any, bool)

func Resolve(r *http.Request, specs []Param, placeholder Placeholder) ([]any, error) {
	var body map[string]any
	for _, p := range specs {
		if strings.HasPrefix(p.Source, "body.") {
			if r.Body == nil || r.Body == http.NoBody {
				body = make(map[string]any)
				break
			}
			data, err := io.ReadAll(io.LimitReader(r.Body, 1048577))
			if err != nil {
				return nil, err
			}
			if len(data) > 1048576 {
				return nil, ErrBodyTooLarge
			}
			if len(data) == 0 && (r.Body == nil || r.Body == http.NoBody || r.ContentLength == 0) {
				body = make(map[string]any)
				break
			}
			dec := json.NewDecoder(strings.NewReader(string(data)))
			dec.UseNumber()
			if err = dec.Decode(&body); err != nil || body == nil {
				return nil, errors.New("invalid JSON body")
			}
			var extra any
			if dec.Decode(&extra) != io.EOF {
				return nil, errors.New("invalid JSON body")
			}
			break
		}
	}
	result := make([]any, 0, len(specs))
	for _, p := range specs {
		var raw any
		var ok bool
		switch {
		case strings.HasPrefix(p.Source, "body."):
			raw, ok = nestedBodyValue(body, strings.TrimPrefix(p.Source, "body."))
		case strings.HasPrefix(p.Source, "query."):
			vals := r.URL.Query()[strings.TrimPrefix(p.Source, "query.")]
			if len(vals) > 1 {
				return nil, errors.New("ambiguous query parameter")
			}
			if len(vals) == 1 {
				raw, ok = vals[0], true
			}
		case strings.HasPrefix(p.Source, "header."):
			vals := r.Header.Values(strings.TrimPrefix(p.Source, "header."))
			if len(vals) > 1 {
				return nil, errors.New("ambiguous header")
			}
			if len(vals) == 1 {
				raw, ok = vals[0], true
			}
		case strings.HasPrefix(p.Source, "cookie."):
			c, e := r.Cookie(strings.TrimPrefix(p.Source, "cookie."))
			if e == nil {
				raw, ok = c.Value, true
			}
		case strings.HasPrefix(p.Source, "literal."):
			raw, ok = strings.TrimPrefix(p.Source, "literal."), true
		case strings.HasPrefix(p.Source, "{") && strings.HasSuffix(p.Source, "}"):
			if placeholder != nil {
				raw, ok = placeholder(strings.TrimSuffix(strings.TrimPrefix(p.Source, "{"), "}"))
			}
		default:
			return nil, errors.New("invalid parameter source")
		}
		if !ok || raw == nil {
			if p.Optional {
				result = append(result, nil)
				continue
			}
			return nil, errors.New("missing parameter")
		}
		value, err := convert(raw, p.Type)
		if err != nil {
			return nil, fmt.Errorf("invalid parameter: %w", err)
		}
		result = append(result, value)
	}
	return result, nil
}

func nestedBodyValue(body map[string]any, path string) (any, bool) {
	var current any = body
	for _, key := range strings.Split(path, ".") {
		object, ok := current.(map[string]any)
		if !ok || key == "" {
			return nil, false
		}
		current, ok = object[key]
		if !ok {
			return nil, false
		}
	}
	return current, true
}

func convert(raw any, typ string) (any, error) {
	if typ == "jsonb" {
		if s, ok := raw.(string); ok {
			if !json.Valid([]byte(s)) {
				return nil, errors.New("invalid json")
			}
			return json.RawMessage(s), nil
		}
		data, e := json.Marshal(raw)
		return json.RawMessage(data), e
	}
	if typ == "timestamptz" {
		if value, ok := raw.(time.Time); ok {
			return value, nil
		}
	}
	var s string
	switch v := raw.(type) {
	case string:
		s = v
	case json.Number:
		s = string(v)
	case bool:
		s = strconv.FormatBool(v)
	case int:
		s = strconv.Itoa(v)
	case int8:
		s = strconv.FormatInt(int64(v), 10)
	case int16:
		s = strconv.FormatInt(int64(v), 10)
	case int32:
		s = strconv.FormatInt(int64(v), 10)
	case int64:
		s = strconv.FormatInt(v, 10)
	case uint:
		s = strconv.FormatUint(uint64(v), 10)
	case uint8:
		s = strconv.FormatUint(uint64(v), 10)
	case uint16:
		s = strconv.FormatUint(uint64(v), 10)
	case uint32:
		s = strconv.FormatUint(uint64(v), 10)
	case uint64:
		s = strconv.FormatUint(v, 10)
	case float32:
		s = strconv.FormatFloat(float64(v), 'g', -1, 32)
	case float64:
		s = strconv.FormatFloat(v, 'g', -1, 64)
	default:
		return nil, errors.New("invalid type")
	}
	switch typ {
	case "text":
		if _, ok := raw.(string); !ok {
			return nil, errors.New("expected text")
		}
		return s, nil
	case "bool":
		return strconv.ParseBool(s)
	case "int64":
		return strconv.ParseInt(s, 10, 64)
	case "numeric":
		if !numericPattern.MatchString(s) {
			return nil, errors.New("invalid numeric")
		}
		return s, nil
	case "uuid":
		if !uuidPattern.MatchString(s) {
			return nil, errors.New("invalid uuid")
		}
		return s, nil
	case "timestamptz":
		return time.Parse(time.RFC3339Nano, s)
	default:
		return nil, errors.New("unsupported type")
	}
}
