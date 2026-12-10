package reactivesql

import (
	"testing"
	"time"

	"github.com/caddyserver/caddy/v2"
)

func TestAppValidateConnectionLimits(t *testing.T) {
	tests := []struct {
		name    string
		app     App
		wantErr bool
	}{
		{name: "missing DSN", app: App{}, wantErr: true},
		{name: "valid defaults", app: App{DSN: "postgres://user:pass@localhost/db?sslmode=disable"}},
		{name: "minimum exceeds maximum", app: App{DSN: "postgres://user:pass@localhost/db", MaxConnections: 2, MinConnections: int32Pointer(3)}, wantErr: true},
		{name: "nonpositive timeout", app: App{DSN: "postgres://user:pass@localhost/db", ConnectTimeout: caddy.Duration(-time.Second)}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.app.Validate()
			if (err != nil) != tt.wantErr {
				t.Fatalf("Validate() error=%v wantErr=%v", err, tt.wantErr)
			}
		})
	}
}

func int32Pointer(value int32) *int32 { return &value }
