package mqtt

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	paho "github.com/eclipse/paho.mqtt.golang"
	"github.com/krivosheev-d/fdsim/internal/processimage"
	"github.com/krivosheev-d/fdsim/internal/transport"
	spb "github.com/otfabric/go-sparkplugb/proto"
	"google.golang.org/protobuf/proto"
)

func init() {
	transport.RegisterDriver("mqtt", NewDriver)
}

type Driver struct {
	cfg      DriverConfig
	pi       *processimage.ProcessImage
	bindings []compiledBinding
	devices  []string

	batchIndices []processimage.ChannelIndex
	batchIsInput []bool

	byAlias   map[uint64]compiledBinding
	byDevName map[string]compiledBinding

	hostOnline atomic.Bool
	rebirthCh  chan struct{}

	mu       sync.Mutex
	client   paho.Client
	seq      uint64
	bdSeq    uint64
	lastSent []float64
	hasSent  []bool
}

func NewDriver(rawCfg json.RawMessage, pi *processimage.ProcessImage) (transport.Driver, error) {
	cfg, compiled, err := parseAndCompileConfig(rawCfg, pi)
	if err != nil {
		return nil, err
	}

	indices := make([]processimage.ChannelIndex, len(compiled))
	isInput := make([]bool, len(compiled))
	byAlias := make(map[uint64]compiledBinding, len(compiled))
	byDevName := make(map[string]compiledBinding, len(compiled))

	seenDevices := make(map[string]struct{})
	var devices []string

	for i, b := range compiled {
		indices[i] = b.channelIdx
		isInput[i] = b.isInput
		byAlias[b.alias] = b
		byDevName[b.deviceID+"\x00"+b.metricName] = b

		if b.deviceID != "" {
			if _, ok := seenDevices[b.deviceID]; !ok {
				seenDevices[b.deviceID] = struct{}{}
				devices = append(devices, b.deviceID)
			}
		}
	}

	d := &Driver{
		cfg:          cfg,
		pi:           pi,
		bindings:     compiled,
		devices:      devices,
		batchIndices: indices,
		batchIsInput: isInput,
		byAlias:      byAlias,
		byDevName:    byDevName,
		lastSent:     make([]float64, len(compiled)),
		hasSent:      make([]bool, len(compiled)),
		rebirthCh:    make(chan struct{}, 1),
	}
	d.hostOnline.Store(cfg.PrimaryHostID == "")

	return d, nil
}

func (d *Driver) Run(ctx context.Context) error {
	ndeathPayload, err := buildNDeathPayload(d.bdSeq)
	if err != nil {
		return fmt.Errorf("build initial ndeath payload: %w", err)
	}

	opts := paho.NewClientOptions().
		AddBroker(d.cfg.BrokerURL).
		SetClientID(d.cfg.ClientID).
		SetCleanSession(true).
		SetAutoReconnect(true).
		SetConnectRetry(true).
		SetConnectRetryInterval(time.Duration(d.cfg.ConnectRetryIntervalMs)*time.Millisecond).
		SetOrderMatters(false).
		SetBinaryWill(d.topic("NDEATH", ""), ndeathPayload, 1, false).
		SetOnConnectHandler(func(c paho.Client) {
			slog.Info("mqtt connected", "broker", d.cfg.BrokerURL, "group_id", d.cfg.GroupID, "edge_node_id", d.cfg.EdgeNodeID)
			if err := d.subscribeCommands(c); err != nil {
				slog.Error("mqtt command subscription failed", "error", err)
				return
			}
			if d.hostOnline.Load() {
				d.triggerRebirth()
			}
		}).
		SetConnectionLostHandler(func(_ paho.Client, err error) {
			slog.Warn("mqtt connection lost", "error", err)
		}).
		SetReconnectingHandler(func(_ paho.Client, _ *paho.ClientOptions) {
			slog.Warn("mqtt broker unavailable, retrying...", "broker", d.cfg.BrokerURL)
		})

	if d.cfg.Username != "" {
		opts.SetUsername(d.cfg.Username)
		opts.SetPassword(d.cfg.Password)
	}

	client := paho.NewClient(opts)
	d.mu.Lock()
	d.client = client
	d.mu.Unlock()

	// При SetConnectRetry(true) Connect() работает асинхронно в фоне и не блокирует запуск
	client.Connect()

	ticker := time.NewTicker(time.Duration(d.cfg.PublishIntervalMs) * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			slog.Info("stopping mqtt sparkplug driver")
			d.shutdown()
			return nil
		case <-d.rebirthCh:
			if err := d.publishBirths(); err != nil {
				slog.Error("failed to publish sparkplug births", "error", err)
			}
		case <-ticker.C:
			if err := d.publishDataCycle(); err != nil {
				slog.Error("failed to publish sparkplug data", "error", err)
			}
		}
	}
}

func (d *Driver) topic(msgType, deviceID string) string {
	if deviceID == "" {
		return fmt.Sprintf("spBv1.0/%s/%s/%s", d.cfg.GroupID, msgType, d.cfg.EdgeNodeID)
	}
	return fmt.Sprintf("spBv1.0/%s/%s/%s/%s", d.cfg.GroupID, msgType, d.cfg.EdgeNodeID, deviceID)
}

func (d *Driver) triggerRebirth() {
	select {
	case d.rebirthCh <- struct{}{}:
	default:
	}
}

func (d *Driver) subscribeCommands(c paho.Client) error {
	ncmdTopic := d.topic("NCMD", "")
	if tok := c.Subscribe(ncmdTopic, 1, d.handleCommandMessage); !tok.WaitTimeout(5*time.Second) || tok.Error() != nil {
		return fmt.Errorf("subscribe %s: %w", ncmdTopic, tok.Error())
	}

	if len(d.devices) > 0 {
		dcmdTopic := d.topic("DCMD", "+")
		if tok := c.Subscribe(dcmdTopic, 1, d.handleCommandMessage); !tok.WaitTimeout(5*time.Second) || tok.Error() != nil {
			return fmt.Errorf("subscribe %s: %w", dcmdTopic, tok.Error())
		}
	}

	if d.cfg.PrimaryHostID != "" {
		stateTopic := fmt.Sprintf("spBv1.0/STATE/%s", d.cfg.PrimaryHostID)
		if tok := c.Subscribe(stateTopic, 1, d.handleStateMessage); !tok.WaitTimeout(5*time.Second) || tok.Error() != nil {
			return fmt.Errorf("subscribe %s: %w", stateTopic, tok.Error())
		}
	}

	return nil
}

func (d *Driver) handleStateMessage(_ paho.Client, msg paho.Message) {
	var state struct {
		Online bool `json:"online"`
	}
	if err := json.Unmarshal(msg.Payload(), &state); err != nil {
		slog.Warn("invalid sparkplug STATE payload", "topic", msg.Topic(), "error", err)
		return
	}

	wasOnline := d.hostOnline.Swap(state.Online)
	if state.Online && !wasOnline {
		slog.Info("primary host online, triggering sparkplug rebirth", "host_id", d.cfg.PrimaryHostID)
		d.triggerRebirth()
	} else if !state.Online && wasOnline {
		slog.Warn("primary host offline, pausing sparkplug data", "host_id", d.cfg.PrimaryHostID)
	}
}

func (d *Driver) publishBirths() error {
	if !d.hostOnline.Load() {
		return nil
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	if d.client == nil || !d.client.IsConnected() {
		return nil
	}

	d.seq = 0

	values := make([]float64, len(d.bindings))
	if len(d.bindings) > 0 {
		d.pi.ReadBatch(d.batchIndices, d.batchIsInput, values)
	}

	nbirthBytes, err := buildNBirthPayload(d.nextSeqLocked(), d.bdSeq, d.bindings, values, d.cfg.UseAliases)
	if err != nil {
		return fmt.Errorf("build nbirth: %w", err)
	}
	if err := d.publishLocked(d.topic("NBIRTH", ""), nbirthBytes); err != nil {
		return err
	}

	for _, devID := range d.devices {
		dbirthBytes, err := buildDBirthPayload(d.nextSeqLocked(), devID, d.bindings, values, d.cfg.UseAliases)
		if err != nil {
			return fmt.Errorf("build dbirth for %s: %w", devID, err)
		}
		if err := d.publishLocked(d.topic("DBIRTH", devID), dbirthBytes); err != nil {
			return err
		}
	}

	copy(d.lastSent, values)
	for i := range d.hasSent {
		d.hasSent[i] = true
	}

	slog.Info("published sparkplug birth certificates", "devices", len(d.devices))
	return nil
}

func (d *Driver) publishDataCycle() error {
	if !d.hostOnline.Load() {
		return nil
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	if d.client == nil || !d.client.IsConnected() || len(d.bindings) == 0 {
		return nil
	}

	values := make([]float64, len(d.bindings))
	d.pi.ReadBatch(d.batchIndices, d.batchIsInput, values)

	var eonSamples []metricSample
	devSamples := make(map[string][]metricSample, len(d.devices))

	for i, b := range d.bindings {
		if !b.canRead {
			continue
		}
		val := values[i]
		if d.cfg.ReportByException && d.hasSent[i] {
			if math.Abs(val-d.lastSent[i]) <= d.cfg.Deadband {
				continue
			}
		}

		d.lastSent[i] = val
		d.hasSent[i] = true

		sample := metricSample{binding: b, value: val}
		if b.deviceID == "" {
			eonSamples = append(eonSamples, sample)
		} else {
			devSamples[b.deviceID] = append(devSamples[b.deviceID], sample)
		}
	}

	if len(eonSamples) > 0 {
		dataBytes, err := buildDataPayload(d.nextSeqLocked(), eonSamples, d.cfg.UseAliases)
		if err != nil {
			return fmt.Errorf("build ndata: %w", err)
		}
		if err := d.publishLocked(d.topic("NDATA", ""), dataBytes); err != nil {
			return err
		}
	}

	for _, devID := range d.devices {
		samples := devSamples[devID]
		if len(samples) == 0 {
			continue
		}
		dataBytes, err := buildDataPayload(d.nextSeqLocked(), samples, d.cfg.UseAliases)
		if err != nil {
			return fmt.Errorf("build ddata for %s: %w", devID, err)
		}
		if err := d.publishLocked(d.topic("DDATA", devID), dataBytes); err != nil {
			return err
		}
	}

	return nil
}

func (d *Driver) handleCommandMessage(_ paho.Client, msg paho.Message) {
	parts := strings.Split(msg.Topic(), "/")
	if len(parts) < 4 {
		return
	}
	msgType := parts[2]
	var deviceID string
	if msgType == "DCMD" && len(parts) >= 5 {
		deviceID = parts[4]
	}

	var payload spb.Payload
	if err := proto.Unmarshal(msg.Payload(), &payload); err != nil {
		slog.Warn("failed to unmarshal sparkplug command", "topic", msg.Topic(), "error", err)
		return
	}

	for _, m := range payload.Metrics {
		if msgType == "NCMD" {
			isRebirthName := m.Name != nil && *m.Name == rebirthMetricName
			isRebirthAlias := m.Alias != nil && *m.Alias == rebirthMetricAlias
			if isRebirthName || isRebirthAlias {
				if bv, ok := m.Value.(*spb.Payload_Metric_BooleanValue); ok && bv.BooleanValue {
					slog.Info("received sparkplug rebirth command")
					d.triggerRebirth()
				}
				continue
			}
		}

		var (
			b     compiledBinding
			found bool
		)
		if m.Alias != nil {
			b, found = d.byAlias[*m.Alias]
			if found && b.deviceID != deviceID {
				found = false
			}
		}
		if !found && m.Name != nil {
			b, found = d.byDevName[deviceID+"\x00"+*m.Name]
		}
		if !found {
			slog.Warn("received command for unknown sparkplug metric", "topic", msg.Topic(), "name", m.GetName(), "alias", m.GetAlias())
			continue
		}
		if !b.canWrite {
			slog.Warn("write denied for read-only sparkplug metric", "metric", b.metricName, "device_id", b.deviceID)
			continue
		}

		val, err := extractMetricValue(m, b.dataType)
		if err != nil {
			slog.Warn("invalid metric value in sparkplug command", "metric", b.metricName, "error", err)
			continue
		}

		d.pi.WriteInput(b.channelIdx, val)
	}
}

func (d *Driver) shutdown() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.client == nil {
		return
	}
	if d.client.IsConnected() {
		for _, devID := range d.devices {
			if b, err := buildDDeathPayload(d.nextSeqLocked()); err == nil {
				_ = d.publishLocked(d.topic("DDEATH", devID), b)
			}
		}
		if b, err := buildNDeathPayload(d.bdSeq); err == nil {
			_ = d.publishLocked(d.topic("NDEATH", ""), b)
		}
	}
	d.client.Disconnect(250)
}
func (d *Driver) nextSeqLocked() uint64 {
	s := d.seq
	d.seq = (d.seq + 1) % 256
	return s
}
func (d *Driver) publishLocked(topic string, payload []byte) error {
	tok := d.client.Publish(topic, 0, false, payload)
	if !tok.WaitTimeout(3 * time.Second) {
		return fmt.Errorf("mqtt publish timeout on %s", topic)
	}
	return tok.Error()
}
