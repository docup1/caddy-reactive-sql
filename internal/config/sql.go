package config

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
)

func ValidateSQL(query string) error {
	tokens, semicolons, err := lexSQL(query)
	if err != nil {
		return err
	}
	if len(tokens) == 0 {
		return errors.New("query must contain one SQL statement")
	}
	if semicolons > 1 {
		return errors.New("multiple SQL statements are not allowed")
	}
	first := strings.ToLower(tokens[0])
	switch first {
	case "begin", "start", "commit", "end", "rollback", "savepoint", "release", "set", "reset", "discard", "prepare", "deallocate", "execute", "call", "listen", "unlisten", "notify":
		return fmt.Errorf("SQL command %q is not allowed in a managed transaction", first)
	}
	for i, token := range tokens {
		switch strings.ToLower(token) {
		case "set_config", "pg_advisory_lock", "pg_advisory_lock_shared", "pg_advisory_unlock", "pg_advisory_unlock_shared", "pg_advisory_unlock_all", "pg_try_advisory_lock", "pg_try_advisory_lock_shared":
			return errors.New("changing PostgreSQL session state is not allowed")
		case "temp", "temporary":
			if i > 0 && (strings.EqualFold(tokens[i-1], "create") || strings.EqualFold(tokens[i-1], "into")) {
				return errors.New("temporary tables are not allowed in pooled request transactions")
			}
		}
	}
	return nil
}

// ValidateReadOnlySQL restricts refresh statements to query forms that cannot
// mutate data. It intentionally rejects ambiguous constructs conservatively.
func ValidateReadOnlySQL(query string) error {
	if err := ValidateSQL(query); err != nil {
		return err
	}
	tokens, _, err := lexSQL(query)
	if err != nil {
		return err
	}
	if len(tokens) == 0 {
		return errors.New("read-only query is required")
	}
	first := strings.ToLower(tokens[0])
	if first != "select" && first != "values" && first != "with" && first != "explain" {
		return errors.New("SSE refresh query must be read-only")
	}
	for _, token := range tokens {
		switch strings.ToLower(token) {
		case "insert", "update", "delete", "merge", "replace", "create", "alter", "drop", "truncate", "grant", "revoke", "vacuum", "attach", "detach", "pragma":
			return errors.New("SSE refresh query must be read-only")
		}
	}
	return nil
}
func lexSQL(query string) ([]string, int, error) {
	var tokens []string
	semicolons := 0
	statementEnded := false
	blockDepth := 0
	state := byte(0)
	dollar := ""
	addWord := func(word string) {
		if word != "" {
			tokens = append(tokens, word)
		}
	}
	for i := 0; i < len(query); {
		c := query[i]
		if state == '\'' {
			if c == '\'' {
				if i+1 < len(query) && query[i+1] == '\'' {
					i += 2
					continue
				}
				state = 0
			}
			if c == '\\' && i+1 < len(query) {
				i += 2
			} else {
				i++
			}
			continue
		}
		if state == '"' {
			if c == '"' {
				if i+1 < len(query) && query[i+1] == '"' {
					i += 2
					continue
				}
				state = 0
			}
			i++
			continue
		}
		if state == '$' {
			if strings.HasPrefix(query[i:], dollar) {
				i += len(dollar)
				state = 0
				dollar = ""
			} else {
				i++
			}
			continue
		}
		if blockDepth > 0 {
			if i+1 < len(query) && query[i:i+2] == "/*" {
				blockDepth++
				i += 2
			} else if i+1 < len(query) && query[i:i+2] == "*/" {
				blockDepth--
				i += 2
			} else {
				i++
			}
			continue
		}
		if c == '-' && i+1 < len(query) && query[i+1] == '-' {
			for i < len(query) && query[i] != '\n' {
				i++
			}
			continue
		}
		if c == '/' && i+1 < len(query) && query[i+1] == '*' {
			blockDepth = 1
			i += 2
			continue
		}
		if c == '\'' {
			state = '\''
			i++
			continue
		}
		if c == '"' {
			state = '"'
			i++
			continue
		}
		if c == '$' {
			j := i + 1
			for j < len(query) && (unicode.IsLetter(rune(query[j])) || unicode.IsDigit(rune(query[j])) || query[j] == '_') {
				j++
			}
			if j < len(query) && query[j] == '$' {
				dollar = query[i : j+1]
				state = '$'
				i = j + 1
				continue
			}
		}
		if c == ';' {
			semicolons++
			if statementEnded {
				return nil, semicolons, errors.New("multiple SQL statements are not allowed")
			}
			statementEnded = true
			i++
			continue
		}
		if unicode.IsSpace(rune(c)) {
			i++
			continue
		}
		if statementEnded {
			return nil, semicolons, errors.New("multiple SQL statements are not allowed")
		}
		if unicode.IsLetter(rune(c)) || c == '_' {
			j := i + 1
			for j < len(query) && (unicode.IsLetter(rune(query[j])) || unicode.IsDigit(rune(query[j])) || query[j] == '_' || query[j] == '$') {
				j++
			}
			addWord(query[i:j])
			i = j
			continue
		}
		i++
	}
	if state == '\'' || state == '"' || state == '$' || blockDepth > 0 {
		return nil, semicolons, errors.New("unterminated SQL literal or comment")
	}
	return tokens, semicolons, nil
}
