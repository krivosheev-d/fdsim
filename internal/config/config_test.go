package config_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/krivosheev-d/fdsim/internal/config"
)

func writeTempConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "device.json")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write temp config: %v", err)
	}
	return path
}

func TestLoad_Success(t *testing.T) {
	path := writeTempConfig(t, `{
		"device": { "id": "plc_test", "scan_cycle_ms": 50 },
		"channels": [
			{ "id": "ch1", "type": "pipeline", "initial_value": 10.5, "blocks": [] }
		],
		"transports": [
			{ "type": "modbus", "config": { "address": "127.0.0.1:5020" } }
		]
	}`)

	cfg, err := config.Load(path)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}
	if cfg.Device.ID != "plc_test" || cfg.Device.ScanCycleMs != 50 {
		t.Errorf("unexpected device config: %+v", cfg.Device)
	}
	if len(cfg.Channels) != 1 || cfg.Channels[0].ID != "ch1" {
		t.Errorf("unexpected channels: %+v", cfg.Channels)
	}
}

func TestLoad_ValidationErrors(t *testing.T) {
	tests := []struct {
		name string
		json string
	}{
		{
			name: "invalid json syntax",
			json: `{ broken json`,
		},
		{
			name: "missing device id",
			json: `{
				"device": { "scan_cycle_ms": 100 },
				"channels": [{ "id": "ch1" }],
				"transports": [{ "type": "modbus" }]
			}`,
		},
		{
			name: "zero scan cycle",
			json: `{
				"device": { "id": "plc1", "scan_cycle_ms": 0 },
				"channels": [{ "id": "ch1" }],
				"transports": [{ "type": "modbus" }]
			}`,
		},
		{
			name: "empty channels",
			json: `{
				"device": { "id": "plc1", "scan_cycle_ms": 100 },
				"channels": [],
				"transports": [{ "type": "modbus" }]
			}`,
		},
		{
			name: "duplicate channel id",
			json: `{
				"device": { "id": "plc1", "scan_cycle_ms": 100 },
				"channels": [{ "id": "ch1" }, { "id": "ch1" }],
				"transports": [{ "type": "modbus" }]
			}`,
		},
		{
			name: "empty transports",
			json: `{
				"device": { "id": "plc1", "scan_cycle_ms": 100 },
				"channels": [{ "id": "ch1" }],
				"transports": []
			}`,
		},
		{
			name: "missing transport type",
			json: `{
				"device": { "id": "plc1", "scan_cycle_ms": 100 },
				"channels": [{ "id": "ch1" }],
				"transports": [{ "config": {} }]
			}`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			path := writeTempConfig(t, tc.json)
			if _, err := config.Load(path); err == nil {
				t.Errorf("expected validation error for case %q, got nil", tc.name)
			}
		})
	}
}
