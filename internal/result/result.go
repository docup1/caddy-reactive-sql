package result

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/google/uuid"
)

var ErrNotFound = errors.New("row not found")
var ErrLimit = errors.New("result limit exceeded")

type Column struct {
	Name string
	Type string
}

func Encode(columns []Column, rows [][]any, shape string) ([]byte, error) {
	if len(rows) > 10000 {
		return nil, ErrLimit
	}
	names := make(map[string]bool, len(columns))
	for _, c := range columns {
		if names[c.Name] {
			return nil, errors.New("duplicate column")
		}
		names[c.Name] = true
	}
	if shape == "row" && len(rows) == 0 {
		return nil, ErrNotFound
	}
	if (shape == "row" || shape == "scalar") && len(rows) != 1 {
		return nil, errors.New("expected one row")
	}
	if shape == "scalar" && len(columns) != 1 {
		return nil, errors.New("expected one column")
	}
	objects := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		if len(row) != len(columns) {
			return nil, errors.New("row width mismatch")
		}
		o := make(map[string]any, len(row))
		for i, v := range row {
			if v != nil {
				switch columns[i].Type {
				case "int8":
					switch x := v.(type) {
					case int64:
						v = strconv.FormatInt(x, 10)
					default:
						v = fmt.Sprint(v)
					}
				case "uuid":
					if x, ok := v.([16]byte); ok {
						v = uuid.UUID(x).String()
					}
				case "numeric":
					v = fmt.Sprint(v)
				case "timestamptz", "timestamp":
					if x, ok := v.(time.Time); ok {
						v = x.Format(time.RFC3339Nano)
					}
				}
			}
			o[columns[i].Name] = v
		}
		objects = append(objects, o)
	}
	var value any = objects
	switch shape {
	case "rows":
	case "row":
		value = objects[0]
	case "scalar":
		value = objects[0][columns[0].Name]
	case "none":
		return nil, nil
	default:
		return nil, errors.New("invalid result shape")
	}
	data, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	if len(data) > 4*1024*1024 {
		return nil, ErrLimit
	}
	return data, nil
}
