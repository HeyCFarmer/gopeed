package model

import "testing"

func TestStartConfigValidateWebAPIToken(t *testing.T) {
	tests := []struct {
		name    string
		config  *StartConfig
		wantErr bool
	}{
		{
			name:    "web API token without web auth",
			config:  &StartConfig{WebEnable: true, ApiToken: "token"},
			wantErr: true,
		},
		{
			name: "web API token with web auth",
			config: &StartConfig{
				WebEnable: true,
				ApiToken:  "token",
				WebAuth: &WebAuth{
					Username: "admin",
					Password: "secret",
				},
			},
		},
		{
			name:   "web without authentication",
			config: &StartConfig{WebEnable: true},
		},
		{
			name:   "native REST API token",
			config: &StartConfig{NativeMode: true, ApiToken: "token"},
		},
		{
			name:    "non-loopback without authentication",
			config:  &StartConfig{WebEnable: true, Address: "0.0.0.0:9999"},
			wantErr: true,
		},
		{
			name: "non-loopback with web authentication",
			config: &StartConfig{
				WebEnable: true,
				Address:   "0.0.0.0:9999",
				WebAuth: &WebAuth{
					Username: "admin",
					Password: "secret",
				},
			},
		},
		{
			name: "non-loopback with an API token",
			config: &StartConfig{
				WebEnable: true,
				Address:   "0.0.0.0:9999",
				ApiToken:  "token",
				WebAuth: &WebAuth{
					Username: "admin",
					Password: "secret",
				},
			},
		},
		{
			name: "non-loopback with an explicit anonymous opt-in",
			config: &StartConfig{
				WebEnable:      true,
				Address:        "0.0.0.0:9999",
				AllowAnonymous: true,
			},
		},
		{
			name:   "loopback without authentication",
			config: &StartConfig{WebEnable: true, Address: "127.0.0.1:9999"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.config.Validate()
			if (err != nil) != tt.wantErr {
				t.Fatalf("Validate() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}
