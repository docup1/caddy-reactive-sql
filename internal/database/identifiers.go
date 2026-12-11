package database

import (
	"errors"
	"strings"
)

const identifierMarkerPrefix = "{{identifier:"

// RewriteIdentifiers substitutes only configured {{identifier:name}} tokens
// found in SQL code. Values are matched against an administrator allowlist and
// every identifier segment is quoted for both supported drivers.
func RewriteIdentifiers(query string, allowlist map[string][]string, values map[string]string) (string, error) {
	for name, allowed := range allowlist {
		if !bindName.MatchString(name) || len(allowed) == 0 {
			return "", errors.New("invalid SQL identifier allowlist")
		}
		for _, candidate := range allowed {
			if !validQualifiedIdentifier(candidate) {
				return "", errors.New("SQL identifier allowlist contains an invalid identifier")
			}
		}
		if _, ok := values[name]; !ok {
			return "", errors.New("SQL identifier value is missing")
		}
	}
	if len(values) != len(allowlist) {
		return "", errors.New("SQL identifier values do not match the configured allowlist")
	}

	var output strings.Builder
	output.Grow(len(query))
	used := make(map[string]bool, len(allowlist))
	state := byte(0)
	lineComment := false
	blockDepth := 0
	dollarTag := ""
	for i := 0; i < len(query); {
		c := query[i]
		if lineComment {
			output.WriteByte(c)
			if c == '\n' {
				lineComment = false
			}
			i++
			continue
		}
		if blockDepth > 0 {
			if strings.HasPrefix(query[i:], "/*") {
				output.WriteString("/*")
				blockDepth++
				i += 2
			} else if strings.HasPrefix(query[i:], "*/") {
				output.WriteString("*/")
				blockDepth--
				i += 2
			} else {
				output.WriteByte(c)
				i++
			}
			continue
		}
		if state == '$' {
			if strings.HasPrefix(query[i:], dollarTag) {
				output.WriteString(dollarTag)
				i += len(dollarTag)
				state = 0
				dollarTag = ""
			} else {
				output.WriteByte(c)
				i++
			}
			continue
		}
		if state != 0 {
			output.WriteByte(c)
			if state == ']' {
				if c == ']' {
					if i+1 < len(query) && query[i+1] == ']' {
						output.WriteByte(query[i+1])
						i += 2
						continue
					}
					state = 0
				}
			} else if c == state {
				if i+1 < len(query) && query[i+1] == state {
					output.WriteByte(query[i+1])
					i += 2
					continue
				}
				state = 0
			} else if c == '\\' && state == '\'' && i+1 < len(query) {
				output.WriteByte(query[i+1])
				i += 2
				continue
			}
			i++
			continue
		}
		if strings.HasPrefix(query[i:], "--") {
			output.WriteString("--")
			lineComment = true
			i += 2
			continue
		}
		if strings.HasPrefix(query[i:], "/*") {
			output.WriteString("/*")
			blockDepth = 1
			i += 2
			continue
		}
		if strings.HasPrefix(query[i:], identifierMarkerPrefix) {
			end := strings.Index(query[i+len(identifierMarkerPrefix):], "}}")
			if end < 0 {
				return "", errors.New("unterminated SQL identifier marker")
			}
			markerEnd := i + len(identifierMarkerPrefix) + end
			name := query[i+len(identifierMarkerPrefix) : markerEnd]
			if !bindName.MatchString(name) {
				return "", errors.New("invalid SQL identifier marker")
			}
			allowed, ok := allowlist[name]
			if !ok {
				return "", errors.New("SQL identifier marker has no configured allowlist")
			}
			value := values[name]
			matched := false
			for _, candidate := range allowed {
				if candidate == value {
					matched = true
					break
				}
			}
			if !matched {
				return "", errors.New("SQL identifier is not in the configured allowlist")
			}
			output.WriteString(quoteQualifiedIdentifier(value))
			used[name] = true
			i = markerEnd + 2
			continue
		}
		if strings.HasPrefix(query[i:], "{{") {
			return "", errors.New("invalid SQL placeholder; only configured identifier markers are supported")
		}
		switch c {
		case '\'', '"', '`':
			state = c
			output.WriteByte(c)
			i++
			continue
		case '[':
			state = ']'
			output.WriteByte(c)
			i++
			continue
		case '$':
			if end := dollarQuoteEnd(query, i); end > i {
				dollarTag = query[i:end]
				state = '$'
				output.WriteString(dollarTag)
				i = end
				continue
			}
		}
		output.WriteByte(c)
		i++
	}
	if state != 0 || blockDepth > 0 {
		return "", errors.New("unterminated SQL literal or comment")
	}
	if len(used) != len(allowlist) {
		return "", errors.New("configured SQL identifier is unused")
	}
	return output.String(), nil
}

func validQualifiedIdentifier(value string) bool {
	parts := strings.Split(value, ".")
	if len(parts) == 0 || len(parts) > 2 {
		return false
	}
	for _, part := range parts {
		if part == "" || !(part[0] == '_' || part[0] >= 'A' && part[0] <= 'Z' || part[0] >= 'a' && part[0] <= 'z') {
			return false
		}
		for i := 1; i < len(part); i++ {
			c := part[i]
			if !(c == '_' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9') {
				return false
			}
		}
	}
	return true
}

func quoteQualifiedIdentifier(value string) string {
	parts := strings.Split(value, ".")
	for i, part := range parts {
		parts[i] = `"` + part + `"`
	}
	return strings.Join(parts, ".")
}
