package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
	_ "github.com/jackc/pgx/v5/stdlib"
	_ "modernc.org/sqlite"
)

var connectionName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]*$`)
var bindName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// Config describes one process-local database connection.
type Config struct {
	Name           string        `json:"-"`
	Driver         string        `json:"driver"`
	DSN            string        `json:"dsn"`
	MaxConnections int           `json:"max_connections,omitempty"`
	MinConnections *int          `json:"min_connections,omitempty"`
	ConnectTimeout time.Duration `json:"connect_timeout,omitempty"`
	BusyTimeout    time.Duration `json:"busy_timeout,omitempty"`
}

// ApplyDefaults applies the driver-specific SPEC defaults and validates the result.
func (c *Config) ApplyDefaults() error {
	if c == nil {
		return errors.New("database configuration is required")
	}
	if c.ConnectTimeout == 0 {
		c.ConnectTimeout = 5 * time.Second
	}
	switch c.Driver {
	case "postgres":
		if c.MaxConnections == 0 {
			c.MaxConnections = 30
		}
		if c.MinConnections == nil {
			min := 2
			c.MinConnections = &min
		}
	case "sqlite":
		if c.MaxConnections == 0 {
			c.MaxConnections = 1
		}
		if c.BusyTimeout == 0 {
			c.BusyTimeout = 5 * time.Second
		}
	default:
		return fmt.Errorf("unsupported database driver %q", c.Driver)
	}
	return c.Validate()
}

// Validate checks configuration without modifying defaults.
func (c Config) Validate() error {
	if !connectionName.MatchString(c.Name) {
		return fmt.Errorf("invalid database name %q", c.Name)
	}
	if strings.TrimSpace(c.DSN) == "" {
		return errors.New("database dsn is required")
	}
	if c.ConnectTimeout < 0 {
		return errors.New("connect_timeout cannot be negative")
	}
	min := 0
	if c.MinConnections != nil {
		min = *c.MinConnections
	} else if c.Driver == "postgres" {
		min = 2
	}
	if c.MaxConnections < 0 || min < 0 || min > c.MaxConnections {
		return errors.New("database connection limits are invalid")
	}
	switch c.Driver {
	case "postgres":
		if c.BusyTimeout != 0 {
			return errors.New("busy_timeout is supported only by sqlite")
		}
		if _, err := pgx.ParseConfig(c.DSN); err != nil {
			return errors.New("invalid postgres dsn")
		}
	case "sqlite":
		if c.MaxConnections > 1 || min > 0 {
			return errors.New("sqlite supports max_connections 1 and min_connections 0")
		}
		if c.BusyTimeout < 0 || c.BusyTimeout > time.Minute {
			return errors.New("sqlite busy_timeout must be between zero and one minute")
		}
		if strings.HasPrefix(c.DSN, "file://") {
			u, err := url.Parse(c.DSN)
			if err != nil || u.Host != "" {
				return errors.New("sqlite database must use a local file")
			}
		}
		if strings.Contains(c.DSN, "#") {
			return errors.New("sqlite dsn fragments are not supported")
		}
	default:
		return fmt.Errorf("unsupported database driver %q", c.Driver)
	}
	return nil
}

// Open creates and pings a connection pool. Errors intentionally omit DSNs.
func Open(ctx context.Context, config Config) (*sql.DB, error) {
	if err := config.ApplyDefaults(); err != nil {
		return nil, err
	}
	dsn := config.DSN
	driver := "pgx"
	if config.Driver == "sqlite" {
		driver = "sqlite"
		dsn = sqliteDSN(dsn, config.BusyTimeout)
	}
	db, err := sql.Open(driver, dsn)
	if err != nil {
		return nil, fmt.Errorf("opening configured %s database failed", config.Driver)
	}
	db.SetMaxOpenConns(config.MaxConnections)
	idle := 0
	if config.MinConnections != nil {
		idle = *config.MinConnections
	} else if config.Driver == "postgres" {
		idle = 2
	}
	if idle > config.MaxConnections {
		idle = config.MaxConnections
	}
	if config.Driver == "sqlite" {
		idle = 1
	}
	db.SetMaxIdleConns(idle)
	if config.Driver == "postgres" {
		db.SetConnMaxIdleTime(5 * time.Minute)
	}
	pingCtx, cancel := context.WithTimeout(ctx, config.ConnectTimeout)
	defer cancel()
	if err := db.PingContext(pingCtx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("connecting to configured %s database failed", config.Driver)
	}
	return db, nil
}

func sqliteDSN(dsn string, busy time.Duration) string {
	if dsn == ":memory:" {
		dsn = "file::memory:"
	} else if !strings.HasPrefix(dsn, "file:") {
		dsn = "file:" + dsn
	}
	pragma := fmt.Sprintf("busy_timeout(%d)", busy.Milliseconds())
	sep := "?"
	if strings.Contains(dsn, "?") {
		sep = "&"
	}
	return dsn + sep + "_pragma=" + url.QueryEscape(pragma) + "&_pragma=foreign_keys(1)"
}

// RewriteNamedParameters converts named :bind placeholders into driver placeholders.
// Bind values are returned in first-use order; repeated names reuse their index.
func RewriteNamedParameters(query, driver string, values map[string]any) (string, []any, error) {
	if driver != "postgres" && driver != "sqlite" {
		return "", nil, fmt.Errorf("unsupported database driver %q", driver)
	}
	for name := range values {
		if !bindName.MatchString(name) {
			return "", nil, fmt.Errorf("invalid bind name %q", name)
		}
	}

	var out strings.Builder
	used := make(map[string]int, len(values))
	args := make([]any, 0, len(values))
	state := byte(0)
	dollarTag := ""
	blockDepth := 0
	for i := 0; i < len(query); {
		c := query[i]
		if state == '\'' || state == '"' || state == '`' || state == ']' {
			out.WriteByte(c)
			if state == ']' {
				if c == ']' {
					if i+1 < len(query) && query[i+1] == ']' {
						out.WriteByte(query[i+1])
						i += 2
						continue
					}
					state = 0
				}
			} else if c == state {
				if i+1 < len(query) && query[i+1] == state {
					out.WriteByte(query[i+1])
					i += 2
					continue
				}
				state = 0
			} else if state == '\'' && c == '\\' && i+1 < len(query) {
				out.WriteByte(query[i+1])
				i += 2
				continue
			}
			i++
			continue
		}
		if state == '$' {
			if strings.HasPrefix(query[i:], dollarTag) {
				out.WriteString(dollarTag)
				i += len(dollarTag)
				state = 0
				dollarTag = ""
			} else {
				out.WriteByte(c)
				i++
			}
			continue
		}
		if state == '-' {
			out.WriteByte(c)
			if c == '\n' {
				state = 0
			}
			i++
			continue
		}
		if blockDepth > 0 {
			if strings.HasPrefix(query[i:], "/*") {
				out.WriteString("/*")
				blockDepth++
				i += 2
			} else if strings.HasPrefix(query[i:], "*/") {
				out.WriteString("*/")
				blockDepth--
				i += 2
			} else {
				out.WriteByte(c)
				i++
			}
			continue
		}
		if strings.HasPrefix(query[i:], "--") {
			out.WriteString("--")
			state = '-'
			i += 2
			continue
		}
		if strings.HasPrefix(query[i:], "/*") {
			out.WriteString("/*")
			blockDepth = 1
			i += 2
			continue
		}
		switch c {
		case '\'', '"', '`':
			state = c
			out.WriteByte(c)
			i++
			continue
		case '[':
			state = ']'
			out.WriteByte(c)
			i++
			continue
		case '$':
			if i+1 < len(query) && query[i+1] >= '0' && query[i+1] <= '9' {
				return "", nil, errors.New("native positional SQL parameters are not allowed")
			}
			if end := dollarQuoteEnd(query, i); end > i {
				dollarTag = query[i:end]
				state = '$'
				out.WriteString(dollarTag)
				i = end
				continue
			}
		case '?':
			return "", nil, errors.New("native positional SQL parameters are not allowed")
		case ':':
			if i > 0 && query[i-1] == ':' || i+1 < len(query) && (query[i+1] == ':' || query[i+1] == '=') {
				out.WriteByte(c)
				i++
				continue
			}
			if i+1 < len(query) && isBindStart(query[i+1]) {
				j := i + 2
				for j < len(query) && isBindContinue(query[j]) {
					j++
				}
				name := query[i+1 : j]
				index, exists := used[name]
				if !exists {
					value, ok := values[name]
					if !ok {
						return "", nil, fmt.Errorf("SQL bind %q has no configured value", name)
					}
					args = append(args, value)
					index = len(args)
					used[name] = index
				}
				if driver == "postgres" {
					fmt.Fprintf(&out, "$%d", index)
				} else {
					fmt.Fprintf(&out, "?%d", index)
				}
				i = j
				continue
			}
		}
		out.WriteByte(c)
		i++
	}
	if state == '\'' || state == '"' || state == '`' || state == ']' || state == '$' || blockDepth > 0 {
		return "", nil, errors.New("unterminated SQL literal or comment")
	}
	if len(used) != len(values) {
		for name := range values {
			if _, ok := used[name]; !ok {
				return "", nil, fmt.Errorf("configured SQL bind %q is unused", name)
			}
		}
	}
	return out.String(), args, nil
}

func dollarQuoteEnd(query string, start int) int {
	for i := start + 1; i < len(query); i++ {
		c := query[i]
		if c == '$' {
			return i + 1
		}
		if !(c == '_' || unicode.IsLetter(rune(c)) || i > start+1 && c >= '0' && c <= '9') {
			return 0
		}
	}
	return 0
}

func isBindStart(c byte) bool { return c == '_' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' }
func isBindContinue(c byte) bool {
	return isBindStart(c) || c >= '0' && c <= '9'
}
