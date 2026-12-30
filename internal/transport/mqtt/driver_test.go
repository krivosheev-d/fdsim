package mqtt_test

import (
	"encoding/json"
	"math"
	"testing"
	"time"

	paho "github.com/eclipse/paho.mqtt.golang"
	"github.com/krivosheev-d/fdsim/internal/processimage"
	"github.com/krivosheev-d/fdsim/internal/transport"
	_ "github.com/krivosheev-d/fdsim/internal/transport/mqtt"
	mqttsrv "github.com/mochi-mqtt/server/v2"
	"github.com/mochi-mqtt/server/v2/hooks/auth"
	"github.com/mochi-mqtt/server/v2/listeners"
	spb "github.com/otfabric/go-sparkplugb/proto"
	"google.golang.org/protobuf/proto"
)

func startBroker(t *testing.T) string {
	t.Helper()
	srv := mqttsrv.New(&mqttsrv.Options{InlineClient: false})
	_ = srv.AddHook(new(auth.AllowHook), nil)

	tcp := listeners.NewTCP(listeners.Config{ID: "t1", Address: "127.0.0.1:0"})
	if err := srv.AddListener(tcp); err != nil {
		t.Fatalf("add listener: %v", err)
	}
	go func() { _ = srv.Serve() }()
	t.Cleanup(func() { _ = srv.Close() })

	return "tcp://" + tcp.Address()
}

func TestMQTT_SparkplugLifecycleAndCommands(t *testing.T) {
	brokerURL := startBroker(t)

	pi, err := processimage.New([]string{"temp_out", "setpoint_in"}, []float64{22.5, 50.0})
	if err != nil {
		t.Fatalf("new processimage: %v", err)
	}

	// Тестовый наблюдатель (SCADA)
	inbox := make(chan paho.Message, 32)
	scadaOpts := paho.NewClientOptions().AddBroker(brokerURL).SetClientID("test_scada")
	scada := paho.NewClient(scadaOpts)
	if tok := scada.Connect(); !tok.WaitTimeout(3*time.Second) || tok.Error() != nil {
		t.Fatalf("scada connect: %v", tok.Error())
	}
	t.Cleanup(func() { scada.Disconnect(100) })

	if tok := scada.Subscribe("spBv1.0/g1/#", 1, func(_ paho.Client, m paho.Message) {
		inbox <- m
	}); !tok.WaitTimeout(3*time.Second) || tok.Error() != nil {
		t.Fatalf("scada subscribe: %v", tok.Error())
	}

	cfg := `{
		"broker_url": "` + brokerURL + `",
		"group_id": "g1",
		"edge_node_id": "node1",
		"primary_host_id": "scada1",
		"publish_interval_ms": 50,
		"report_by_exception": true,
		"use_aliases": true,
		"bindings": [
			{"channel_id": "temp_out", "target": "output", "device_id": "dev1", "metric_name": "Temp", "data_type": "float32", "access": "ro"},
			{"channel_id": "setpoint_in", "target": "input", "device_id": "dev1", "metric_name": "SP", "data_type": "float32", "access": "rw"}
		]
	}`

	drv, err := transport.CreateDriver("mqtt", json.RawMessage(cfg), pi)
	if err != nil {
		t.Fatalf("create mqtt driver: %v", err)
	}

	ctx := t.Context()
	go func() {
		if runErr := drv.Run(ctx); runErr != nil {
			t.Logf("drv.Run: %v", runErr)
		}
	}()

	// Ждем подключения клиента и публикуем STATE = online: true
	time.Sleep(100 * time.Millisecond)
	scada.Publish("spBv1.0/STATE/scada1", 1, true, []byte(`{"online":true}`)).Wait()

	waitMsg := func(wantTopic string) *spb.Payload {
		t.Helper()
		deadline := time.After(3 * time.Second)
		for {
			select {
			case m := <-inbox:
				if m.Topic() == wantTopic {
					var p spb.Payload
					if err := proto.Unmarshal(m.Payload(), &p); err != nil {
						t.Fatalf("unmarshal %s: %v", wantTopic, err)
					}
					return &p
				}
			case <-deadline:
				t.Fatalf("timeout waiting for topic %s", wantTopic)
			}
		}
	}

	// 1. Проверяем NBIRTH (seq == 0) и DBIRTH (seq == 1)
	nbirth := waitMsg("spBv1.0/g1/NBIRTH/node1")
	if nbirth.GetSeq() != 0 {
		t.Errorf("expected NBIRTH seq=0, got %d", nbirth.GetSeq())
	}

	dbirth := waitMsg("spBv1.0/g1/DBIRTH/node1/dev1")
	if dbirth.GetSeq() != 1 || len(dbirth.Metrics) != 2 {
		t.Fatalf("unexpected DBIRTH: seq=%d, metrics=%d", dbirth.GetSeq(), len(dbirth.Metrics))
	}

	// 2. Обновляем выход канала и ждем DDATA по alias
	pi.WriteOutputsSnapshot([]float64{36.6, 50.0})
	ddata := waitMsg("spBv1.0/g1/DDATA/node1/dev1")
	if len(ddata.Metrics) != 1 || ddata.Metrics[0].GetAlias() != 1 {
		t.Fatalf("unexpected DDATA metrics: %+v", ddata.Metrics)
	}
	if got := ddata.Metrics[0].GetFloatValue(); math.Abs(float64(got)-36.6) > 1e-4 {
		t.Errorf("expected Temp=36.6 in DDATA, got %v", got)
	}

	// 3. Отправляем DCMD на изменение SP = 75.5
	spName := "SP"
	cmdPayload, _ := proto.Marshal(&spb.Payload{
		Metrics: []*spb.Payload_Metric{
			{Name: &spName, Value: &spb.Payload_Metric_FloatValue{FloatValue: 75.5}},
		},
	})
	scada.Publish("spBv1.0/g1/DCMD/node1/dev1", 1, false, cmdPayload).Wait()

	time.Sleep(80 * time.Millisecond)
	var snap [2]float64
	pi.ReadInputsSnapshot(snap[:])
	if math.Abs(snap[1]-75.5) > 1e-4 {
		t.Errorf("expected setpoint_in=75.5 after DCMD, got %v", snap[1])
	}

	// 4. Отправляем NCMD Node Control/Rebirth = true и ждем повторный NBIRTH
	rbName := "Node Control/Rebirth"
	rbPayload, _ := proto.Marshal(&spb.Payload{
		Metrics: []*spb.Payload_Metric{
			{Name: &rbName, Value: &spb.Payload_Metric_BooleanValue{BooleanValue: true}},
		},
	})
	scada.Publish("spBv1.0/g1/NCMD/node1", 1, false, rbPayload).Wait()

	rebirth := waitMsg("spBv1.0/g1/NBIRTH/node1")
	if rebirth.GetSeq() != 0 {
		t.Errorf("expected rebirth NBIRTH seq=0, got %d", rebirth.GetSeq())
	}
}

func TestMQTT_ConfigValidation(t *testing.T) {
	pi, _ := processimage.New([]string{"ch1"}, []float64{0})

	badConfigs := []struct {
		name string
		cfg  string
	}{
		{"invalid json", `{broken`},
		{"missing broker", `{"group_id":"g","edge_node_id":"n"}`},
		{"slash in group_id", `{"broker_url":"tcp://127.0.0.1:1883","group_id":"g/1","edge_node_id":"n"}`},
		{"wildcard in device_id", `{"broker_url":"tcp://127.0.0.1:1883","group_id":"g","edge_node_id":"n","bindings":[{"channel_id":"ch1","device_id":"d+1","metric_name":"m","data_type":"float32","access":"ro"}]}`},
		{"unknown channel", `{"broker_url":"tcp://127.0.0.1:1883","group_id":"g","edge_node_id":"n","bindings":[{"channel_id":"none","metric_name":"m","data_type":"float32","access":"ro"}]}`},
		{"writable output forbidden", `{"broker_url":"tcp://127.0.0.1:1883","group_id":"g","edge_node_id":"n","bindings":[{"channel_id":"ch1","target":"output","metric_name":"m","data_type":"float32","access":"rw"}]}`},
		{"duplicate metric", `{"broker_url":"tcp://127.0.0.1:1883","group_id":"g","edge_node_id":"n","bindings":[{"channel_id":"ch1","metric_name":"m","data_type":"float32","access":"ro"},{"channel_id":"ch1","metric_name":"m","data_type":"float32","access":"ro"}]}`},
	}

	for _, tc := range badConfigs {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := transport.CreateDriver("mqtt", json.RawMessage(tc.cfg), pi); err == nil {
				t.Errorf("expected error for %q, got nil", tc.name)
			}
		})
	}
}
