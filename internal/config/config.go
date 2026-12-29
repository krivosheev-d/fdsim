package config

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/krivosheev-d/fdsim/internal/mathlayer"
)

type Config struct {
	Device     DeviceConfig      `json:"device"`
	Channels   []ChannelConfig   `json:"channels"`
	Transports []TransportConfig `json:"transports"`
}

type DeviceConfig struct {
	ID          string `json:"id"`
	ScanCycleMs int    `json:"scan_cycle_ms"`
}

type ChannelConfig struct {
	ID           string                `json:"id"`
	Type         string                `json:"type"`
	InitialValue float64               `json:"initial_value"`
	Blocks       []mathlayer.BlockSpec `json:"blocks"`
	Config       json.RawMessage       `json:"config,omitempty"`
}

type TransportConfig struct {
	Type   string          `json:"type"`
	Config json.RawMessage `json:"config"`
}

func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config file: %w", err)
	}

	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parse json: %w", err)
	}

	if err := cfg.validate(); err != nil {
		return nil, err
	}

	return &cfg, nil
}

func (c *Config) validate() error {
	if c.Device.ID == "" {
		return fmt.Errorf("device.id is required")
	}
	if c.Device.ScanCycleMs <= 0 {
		return fmt.Errorf("device.scan_cycle_ms must be > 0")
	}
	if len(c.Channels) == 0 {
		return fmt.Errorf("at least one channel is required")
	}
	if len(c.Transports) == 0 {
		return fmt.Errorf("at least one transport is required")
	}

	seen := make(map[string]struct{}, len(c.Channels))
	for _, ch := range c.Channels {
		if ch.ID == "" {
			return fmt.Errorf("channel id is required")
		}
		if _, dup := seen[ch.ID]; dup {
			return fmt.Errorf("duplicate channel id: %s", ch.ID)
		}
		seen[ch.ID] = struct{}{}
	}

	for i, tr := range c.Transports {
		if tr.Type == "" {
			return fmt.Errorf("transports[%d].type is required", i)
		}
	}

	return nil
}
