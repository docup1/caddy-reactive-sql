package reactivesql

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/docup1/caddy-reactive-sql/internal/database"
	"github.com/docup1/caddy-reactive-sql/internal/params"
)

// SQLIdentifier maps a SQL identifier marker to a request source and a closed
// administrator-defined set of permitted identifiers.
type SQLIdentifier struct {
	Name    string   `json:"name"`
	Source  string   `json:"source"`
	Allowed []string `json:"allowed"`
}

func validateSQLIdentifiers(query string, identifiers []SQLIdentifier) (string, error) {
	allowlist := make(map[string][]string, len(identifiers))
	values := make(map[string]string, len(identifiers))
	for _, identifier := range identifiers {
		if !validFieldName(identifier.Name) {
			return "", fmt.Errorf("invalid SQL identifier name %q", identifier.Name)
		}
		if _, exists := allowlist[identifier.Name]; exists {
			return "", fmt.Errorf("duplicate SQL identifier %q", identifier.Name)
		}
		if err := params.ValidateSource(identifier.Source); err != nil {
			return "", err
		}
		allowlist[identifier.Name] = append([]string(nil), identifier.Allowed...)
		if len(identifier.Allowed) > 0 {
			values[identifier.Name] = identifier.Allowed[0]
		}
	}
	return database.RewriteIdentifiers(query, allowlist, values)
}

func validateSQLIdentifierDefinitions(identifiers []SQLIdentifier) error {
	var query strings.Builder
	for _, identifier := range identifiers {
		fmt.Fprintf(&query, " {{identifier:%s}}", identifier.Name)
	}
	_, err := validateSQLIdentifiers(query.String(), identifiers)
	return err
}

func resolveSQLIdentifiers(query string, identifiers []SQLIdentifier, r *http.Request, state *sqlRequestState, placeholder params.Placeholder) (string, []any, error) {
	allowlist := make(map[string][]string, len(identifiers))
	values := make(map[string]string, len(identifiers))
	ordered := make([]any, 0, len(identifiers))
	for _, identifier := range identifiers {
		value, found, err := state.sources.ResolveValue(r, identifier.Source, placeholder)
		if err != nil || !found || value == nil {
			return "", nil, errors.New("required SQL identifier value is missing")
		}
		text := fmt.Sprint(value)
		allowlist[identifier.Name] = identifier.Allowed
		values[identifier.Name] = text
		ordered = append(ordered, text)
	}
	rewritten, err := database.RewriteIdentifiers(query, allowlist, values)
	if err != nil {
		return "", nil, err
	}
	return rewritten, ordered, nil
}
