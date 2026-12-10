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
			data, err := io.ReadAll(io.LimitReader(r.Body, 1048577))
			if err != nil {
				return nil, err
			}
			if len(data) > 1048576 {
				return nil, ErrBodyTooLarge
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
			raw, ok = body[strings.TrimPrefix(p.Source, "body.")]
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
	var s string
	switch v := raw.(type) {
	case string:
		s = v
	case json.Number:
		s = string(v)
	case bool:
		s = strconv.FormatBool(v)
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
