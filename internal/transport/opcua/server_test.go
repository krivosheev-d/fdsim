package opcua_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"testing"
	"time"

	"github.com/gopcua/opcua"
	"github.com/gopcua/opcua/ua"
	"github.com/krivosheev-d/fdsim/internal/mathlayer"
	"github.com/krivosheev-d/fdsim/internal/processimage"
	"github.com/krivosheev-d/fdsim/internal/transport"
	_ "github.com/krivosheev-d/fdsim/internal/transport/opcua"
)

func getFreePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen free port: %v", err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	_ = l.Close()
	return port
}

func TestOPCUA_EndToEndTypesAndWrite(t *testing.T) {
	port := getFreePort(t)
	endpoint := fmt.Sprintf("opc.tcp://127.0.0.1:%d", port)

	chFloat, err := mathlayer.CreateChannel(mathlayer.ChannelConfig{
		ID:           "ch_float",
		Type:         "pipeline",
		InitialValue: 10.0,
		ScanCycle:    15 * time.Millisecond,
		Blocks: []mathlayer.BlockSpec{
			{Type: "linear_scale", Config: json.RawMessage(`{"factor": 2.0, "offset": 5.0}`)},
		},
	})
	if err != nil {
		t.Fatalf("create ch_float: %v", err)
	}

	pi, _ := processimage.New(
		[]string{"ch_float", "ch_i16", "ch_u16", "ch_bool"},
		[]float64{10.0, -42, 500, 1},
	)

	cfg := fmt.Sprintf(`{
		"host": "127.0.0.1",
		"port": %d,
		"namespace_uri": "urn:fdsim:test",
		"bindings": [
			{ "channel_id": "ch_float", "target": "input",  "node_id": "ns=1;s=Float.In",  "data_type": "float32", "access": "rw" },
			{ "channel_id": "ch_float", "target": "output", "node_id": "ns=1;s=Float.Out", "data_type": "float32", "access": "ro" },
			{ "channel_id": "ch_i16",   "target": "input",  "node_id": "ns=1;s=Int16.In",  "data_type": "int16",   "access": "rw" },
			{ "channel_id": "ch_u16",   "target": "input",  "node_id": "ns=1;s=UInt16.In", "data_type": "uint16",  "access": "rw" },
			{ "channel_id": "ch_bool",  "target": "input",  "node_id": "ns=1;s=Bool.In",   "data_type": "bool",    "access": "rw" }
		]
	}`, port)

	drv, err := transport.CreateDriver("opcua", json.RawMessage(cfg), pi)
	if err != nil {
		t.Fatalf("create opcua driver: %v", err)
	}

	ctx := t.Context()

	eng := mathlayer.NewEngine([]mathlayer.Channel{chFloat}, pi, 15*time.Millisecond)
	go eng.Run(ctx)
	go func() {
		if err := drv.Run(ctx); err != nil {
			t.Logf("drv.Run error: %v", err)
		}
	}()

	// Ждем, пока OPC UA сервер откроет TCP-порт (до 2 секунд)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		conn, dialErr := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 50*time.Millisecond)
		if dialErr == nil {
			_ = conn.Close()
			break
		}
		time.Sleep(25 * time.Millisecond)
	}

	client, err := opcua.NewClient(endpoint, opcua.SecurityMode(ua.MessageSecurityModeNone))
	if err != nil {
		t.Fatalf("new opcua client: %v", err)
	}
	if err := client.Connect(ctx); err != nil {
		t.Fatalf("connect opcua client: %v", err)
	}
	defer func(client *opcua.Client, ctx context.Context) {
		err := client.Close(ctx)
		if err != nil {
			t.Fatalf("close opcua client: %v", err)
		}
	}(client, ctx)

	// 1. Читаем все 4 типа данных
	resp, err := client.Read(ctx, &ua.ReadRequest{
		NodesToRead: []*ua.ReadValueID{
			{NodeID: ua.MustParseNodeID("ns=1;s=Float.Out")},
			{NodeID: ua.MustParseNodeID("ns=1;s=Int16.In")},
			{NodeID: ua.MustParseNodeID("ns=1;s=UInt16.In")},
			{NodeID: ua.MustParseNodeID("ns=1;s=Bool.In")},
		},
	})
	if err != nil {
		t.Fatalf("read nodes: %v", err)
	}

	if !errors.Is(resp.Results[0].Status, ua.StatusOK) {
		t.Fatalf("read Float.Out failed with status: %v", resp.Results[0].Status)
	}

	// Float.Out = 10 * 2 + 5 = 25.0
	if got := resp.Results[0].Value.Value().(float32); math.Abs(float64(got)-25.0) > 1e-4 {
		t.Errorf("Float.Out: expected 25.0, got %v", got)
	}
	if got := resp.Results[1].Value.Value().(int16); got != -42 {
		t.Errorf("Int16.In: expected -42, got %v", got)
	}
	if got := resp.Results[2].Value.Value().(uint16); got != 500 {
		t.Errorf("UInt16.In: expected 500, got %v", got)
	}
	if got := resp.Results[3].Value.Value().(bool); got != true {
		t.Errorf("Bool.In: expected true, got %v", got)
	}

	// 2. Пишем новые значения в Float.In (30.0) и Bool.In (false)
	wResp, err := client.Write(ctx, &ua.WriteRequest{
		NodesToWrite: []*ua.WriteValue{
			{
				NodeID:      ua.MustParseNodeID("ns=1;s=Float.In"),
				AttributeID: ua.AttributeIDValue,
				Value:       &ua.DataValue{EncodingMask: ua.DataValueValue, Value: ua.MustVariant(float32(30.0))},
			},
			{
				NodeID:      ua.MustParseNodeID("ns=1;s=Bool.In"),
				AttributeID: ua.AttributeIDValue,
				Value:       &ua.DataValue{EncodingMask: ua.DataValueValue, Value: ua.MustVariant(false)},
			},
		},
	})
	if err != nil {
		t.Fatalf("write nodes: %v", err)
	}
	for i, st := range wResp.Results {
		if !errors.Is(st, ua.StatusOK) {
			t.Fatalf("write[%d] failed with status: %v", i, st)
		}
	}

	// Ждем тик математики (30 * 2 + 5 = 65.0)
	time.Sleep(80 * time.Millisecond)

	checkResp, err := client.Read(ctx, &ua.ReadRequest{
		NodesToRead: []*ua.ReadValueID{
			{NodeID: ua.MustParseNodeID("ns=1;s=Float.Out")},
			{NodeID: ua.MustParseNodeID("ns=1;s=Bool.In")},
		},
	})
	if err != nil {
		t.Fatalf("read after write: %v", err)
	}
	if got := checkResp.Results[0].Value.Value().(float32); math.Abs(float64(got)-65.0) > 1e-4 {
		t.Errorf("Float.Out after write: expected 65.0, got %v", got)
	}
	if got := checkResp.Results[1].Value.Value().(bool); got != false {
		t.Errorf("Bool.In after write: expected false, got %v", got)
	}
}

func TestOPCUA_ConfigValidation(t *testing.T) {
	pi, _ := processimage.New([]string{"ch1"}, []float64{0})

	badConfigs := []struct {
		name string
		cfg  string
	}{
		{
			name: "invalid json syntax",
			cfg:  `{ broken`,
		},
		{
			name: "invalid port zero",
			cfg:  `{"host": "127.0.0.1", "port": 0, "bindings": []}`,
		},
		{
			name: "invalid port overflow",
			cfg:  `{"host": "127.0.0.1", "port": 70000, "bindings": []}`,
		},
		{
			name: "unknown channel",
			cfg:  `{"port": 4840, "bindings": [{"channel_id": "missing", "node_id": "ns=1;s=A", "data_type": "float32", "access": "ro"}]}`,
		},
		{
			name: "invalid target",
			cfg:  `{"port": 4840, "bindings": [{"channel_id": "ch1", "target": "side", "node_id": "ns=1;s=A", "data_type": "float32", "access": "ro"}]}`,
		},
		{
			name: "writable target output forbidden",
			cfg:  `{"port": 4840, "bindings": [{"channel_id": "ch1", "target": "output", "node_id": "ns=1;s=A", "data_type": "float32", "access": "rw"}]}`,
		},
		{
			name: "unsupported data type",
			cfg:  `{"port": 4840, "bindings": [{"channel_id": "ch1", "target": "output", "node_id": "ns=1;s=A", "data_type": "float64", "access": "ro"}]}`,
		},
		{
			name: "invalid node id syntax",
			cfg:  `{"port": 4840, "bindings": [{"channel_id": "ch1", "target": "output", "node_id": "ns=1;g=not-a-guid", "data_type": "float32", "access": "ro"}]}`,
		},
		{
			name: "duplicate node id",
			cfg: `{
				"port": 4840,
				"bindings": [
					{"channel_id": "ch1", "target": "output", "node_id": "ns=1;s=Dup", "data_type": "float32", "access": "ro"},
					{"channel_id": "ch1", "target": "output", "node_id": "ns=1;s=Dup", "data_type": "float32", "access": "ro"}
				]
			}`,
		},
	}

	for _, tc := range badConfigs {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := transport.CreateDriver("opcua", json.RawMessage(tc.cfg), pi); err == nil {
				t.Errorf("expected validation error for %q, got nil", tc.name)
			}
		})
	}
}
