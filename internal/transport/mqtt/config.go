package mqtt

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/krivosheev-d/fdsim/internal/processimage"
)

type MetricBinding struct {
	ChannelID  string `json:"channel_id"`
	Target     string `json:"target"`      // "input" или "output" (по умолчанию "output")
	DeviceID   string `json:"device_id"`   // пусто = метрика уровня EoN Node; иначе = дочернее Device
	MetricName string `json:"metric_name"` // имя метрики в Sparkplug B
	DataType   string `json:"data_type"`   // "float32", "float64", "int16", "int32", "uint16", "uint32", "bool"
	Access     string `json:"access"`      // "ro", "rw", "wo"
}

type DriverConfig struct {
	BrokerURL              string          `json:"broker_url"`                // например, "tcp://127.0.0.1:1883"
	ClientID               string          `json:"client_id"`                 // опционально
	Username               string          `json:"username"`                  // опционально
	Password               string          `json:"password"`                  // опционально
	GroupID                string          `json:"group_id"`                  // Sparkplug Group ID
	EdgeNodeID             string          `json:"edge_node_id"`              // Sparkplug Edge Node ID
	PrimaryHostID          string          `json:"primary_host_id"`           // опционально: ID главной SCADA (топик spBv1.0/STATE/<id>)
	PublishIntervalMs      int             `json:"publish_interval_ms"`       // период публикации DATA (по умолчанию 1000 мс)
	ReportByException      bool            `json:"report_by_exception"`       // публиковать только изменившиеся значения
	Deadband               float64         `json:"deadband"`                  // порог изменения для ReportByException
	UseAliases             bool            `json:"use_aliases"`               // использовать числовые alias в NDATA/DDATA
	ConnectRetryIntervalMs int             `json:"connect_retry_interval_ms"` // интервал реконнекта к брокеру в мс (по умолчанию 3000)
	Bindings               []MetricBinding `json:"bindings"`
}

type compiledBinding struct {
	channelIdx processimage.ChannelIndex
	isInput    bool
	deviceID   string
	metricName string
	alias      uint64
	dataType   string
	canRead    bool
	canWrite   bool
}

func parseAndCompileConfig(rawCfg json.RawMessage, pi *processimage.ProcessImage) (DriverConfig, []compiledBinding, error) {
	var cfg DriverConfig
	dec := json.NewDecoder(bytes.NewReader(rawCfg))
	dec.DisallowUnknownFields()

	if err := dec.Decode(&cfg); err != nil {
		return cfg, nil, fmt.Errorf("invalid mqtt config: %w", err)
	}

	if cfg.BrokerURL == "" {
		return cfg, nil, fmt.Errorf("mqtt: broker_url is required")
	}
	if err := validateSparkplugID("group_id", cfg.GroupID); err != nil {
		return cfg, nil, err
	}
	if err := validateSparkplugID("edge_node_id", cfg.EdgeNodeID); err != nil {
		return cfg, nil, err
	}
	if cfg.PrimaryHostID != "" {
		if err := validateSparkplugID("primary_host_id", cfg.PrimaryHostID); err != nil {
			return cfg, nil, err
		}
	}
	if cfg.ClientID == "" {
		cfg.ClientID = fmt.Sprintf("fdsim_%s_%s", cfg.GroupID, cfg.EdgeNodeID)
	}
	if cfg.PublishIntervalMs <= 0 {
		cfg.PublishIntervalMs = 1000
	}
	if cfg.ConnectRetryIntervalMs < 0 {
		return cfg, nil, fmt.Errorf("mqtt: connect_retry_interval_ms must be >= 0")
	}
	if cfg.ConnectRetryIntervalMs == 0 {
		cfg.ConnectRetryIntervalMs = 3000
	}
	if cfg.Deadband < 0 {
		return cfg, nil, fmt.Errorf("mqtt: deadband must be >= 0")
	}

	seenMetrics := make(map[string]struct{}, len(cfg.Bindings))
	compiled := make([]compiledBinding, 0, len(cfg.Bindings))

	// Alias 0 зарезервируем под системную метрику "Node Control/Rebirth"
	var nextAlias uint64 = 1

	for _, b := range cfg.Bindings {
		idx, ok := pi.Resolve(b.ChannelID)
		if !ok {
			return cfg, nil, fmt.Errorf("mqtt binding references unknown channel: %s", b.ChannelID)
		}

		target := b.Target
		if target == "" {
			target = "output"
		}
		if target != "input" && target != "output" {
			return cfg, nil, fmt.Errorf("mqtt binding for %s: invalid target %q", b.ChannelID, b.Target)
		}

		if b.Access != "ro" && b.Access != "rw" && b.Access != "wo" {
			return cfg, nil, fmt.Errorf("mqtt binding for %s: invalid access %q", b.ChannelID, b.Access)
		}
		if (b.Access == "rw" || b.Access == "wo") && target != "input" {
			return cfg, nil, fmt.Errorf("mqtt binding for %s: writable metric must target 'input'", b.ChannelID)
		}

		if b.DeviceID != "" {
			if err := validateSparkplugID("device_id", b.DeviceID); err != nil {
				return cfg, nil, err
			}
		}
		if b.MetricName == "" {
			return cfg, nil, fmt.Errorf("mqtt binding for %s: metric_name is required", b.ChannelID)
		}
		if b.DeviceID == "" && b.MetricName == "Node Control/Rebirth" {
			return cfg, nil, fmt.Errorf("mqtt: metric_name 'Node Control/Rebirth' is reserved")
		}

		switch b.DataType {
		case "float32", "float64", "int16", "int32", "uint16", "uint32", "bool":
		default:
			return cfg, nil, fmt.Errorf("mqtt binding for %s: unsupported data_type %q", b.ChannelID, b.DataType)
		}

		uniqKey := b.DeviceID + "\x00" + b.MetricName
		if _, dup := seenMetrics[uniqKey]; dup {
			return cfg, nil, fmt.Errorf("mqtt duplicate metric %q for device %q", b.MetricName, b.DeviceID)
		}
		seenMetrics[uniqKey] = struct{}{}

		compiled = append(compiled, compiledBinding{
			channelIdx: idx,
			isInput:    target == "input",
			deviceID:   b.DeviceID,
			metricName: b.MetricName,
			alias:      nextAlias,
			dataType:   b.DataType,
			canRead:    b.Access == "ro" || b.Access == "rw",
			canWrite:   b.Access == "rw" || b.Access == "wo",
		})
		nextAlias++
	}

	return cfg, compiled, nil
}

// В Sparkplug B ID не должны содержать символы '/', '+', '#'
func validateSparkplugID(field, val string) error {
	if val == "" {
		return fmt.Errorf("mqtt: %s is required", field)
	}
	if strings.ContainsAny(val, "/+#") {
		return fmt.Errorf("mqtt: %s %q must not contain '/', '+' or '#'", field, val)
	}
	return nil
}
