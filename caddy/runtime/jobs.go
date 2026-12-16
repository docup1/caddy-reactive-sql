package runtime

import "github.com/caddyserver/caddy/v2"

// JobDefinition describes a periodic, operator-supplied SQL statement.
type JobDefinition struct {
	Database   string            `json:"database"`
	Interval   caddy.Duration    `json:"interval"`
	Timeout    caddy.Duration    `json:"timeout,omitempty"`
	Query      string            `json:"query"`
	Invalidate []JobInvalidation `json:"invalidate"`
}

// JobInvalidation maps resource key names to result column names.
type JobInvalidation struct {
	Resource string            `json:"resource"`
	Keys     map[string]string `json:"keys"`
}
