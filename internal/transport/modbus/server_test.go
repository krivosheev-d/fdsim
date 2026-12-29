package modbus_test

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net"
	"testing"
	"time"

	"github.com/krivosheev-d/fdsim/internal/mathlayer"
	"github.com/krivosheev-d/fdsim/internal/processimage"
	"github.com/krivosheev-d/fdsim/internal/transport"
	"github.com/simonvetter/modbus"

	_ "github.com/krivosheev-d/fdsim/internal/transport/modbus"
)

func getFreeAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen free port: %v", err)
	}
	addr := l.Addr().String()
	_ = l.Close()
	return addr
}

func TestModbus_ConfigValidation(t *testing.T) {
	pi, _ := processimage.New([]string{"ch1"}, []float64{0})

	badConfigs := []struct {
		name string
		cfg  string
	}{
		{
			name: "unknown channel",
			cfg:  `{"address": "127.0.0.1:5020", "bindings": [{"channel_id": "missing", "address": 0, "data_type": "uint16", "access": "ro"}]}`,
		},
		{
			name: "unsupported byte order",
			cfg:  `{"address": "127.0.0.1:5020", "byte_order": "XXXX", "bindings": []}`,
		},
		{
			name: "writable target output forbidden",
			cfg:  `{"address": "127.0.0.1:5020", "bindings": [{"channel_id": "ch1", "target": "output", "address": 0, "data_type": "uint16", "access": "rw"}]}`,
		},
		{
			name: "float32 address overlap",
			cfg: `{
				"address": "127.0.0.1:5020",
				"bindings": [
					{"channel_id": "ch1", "target": "output", "address": 0, "data_type": "float32", "access": "ro"},
					{"channel_id": "ch1", "target": "output", "address": 1, "data_type": "uint16", "access": "ro"}
				]
			}`,
		},
		{
			name: "input register cannot be writable",
			cfg: `{
				"address": "127.0.0.1:5020",
				"bindings": [
					{"channel_id": "ch1", "target": "input", "register_type": "input", "address": 0, "data_type": "uint16", "access": "rw"}
				]
			}`,
		},
	}

	for _, tc := range badConfigs {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := transport.CreateDriver("modbus", json.RawMessage(tc.cfg), pi); err == nil {
				t.Errorf("expected error for %q, got nil", tc.name)
			}
		})
	}
}

func TestModbus_AllByteOrdersFloat32(t *testing.T) {
	orders := []struct {
		name       string
		endianness modbus.Endianness
		wordOrder  modbus.WordOrder
	}{
		{"ABCD", modbus.BIG_ENDIAN, modbus.HIGH_WORD_FIRST},
		{"CDAB", modbus.BIG_ENDIAN, modbus.LOW_WORD_FIRST},
		{"DCBA", modbus.LITTLE_ENDIAN, modbus.LOW_WORD_FIRST},
		{"BADC", modbus.LITTLE_ENDIAN, modbus.HIGH_WORD_FIRST},
	}

	for _, ord := range orders {
		t.Run(ord.name, func(t *testing.T) {
			addr := getFreeAddr(t)
			pi, _ := processimage.New([]string{"ch_val"}, []float64{123.456})

			cfg := fmt.Sprintf(`{
				"address": %q,
				"unit_id": 1,
				"byte_order": %q,
				"bindings": [
					{ "channel_id": "ch_val", "target": "input", "address": 0, "data_type": "float32", "access": "rw" }
				]
			}`, addr, ord.name)

			drv, err := transport.CreateDriver("modbus", json.RawMessage(cfg), pi)
			if err != nil {
				t.Fatalf("create driver: %v", err)
			}

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			go func() { _ = drv.Run(ctx) }()
			time.Sleep(30 * time.Millisecond)

			client, err := modbus.NewClient(&modbus.ClientConfiguration{URL: "tcp://" + addr, Timeout: time.Second})
			if err != nil {
				t.Fatalf("new client: %v", err)
			}
			if err := client.SetEncoding(ord.endianness, ord.wordOrder); err != nil {
				t.Fatalf("set encoding: %v", err)
			}
			if err := client.Open(); err != nil {
				t.Fatalf("open client: %v", err)
			}
			defer func(client *modbus.ModbusClient) {
				err := client.Close()
				if err != nil {
					t.Fatalf("close client: %v", err)
				}
			}(client)

			// 1. Читаем начальное значение 123.456
			got, err := client.ReadFloat32(0, modbus.HOLDING_REGISTER)
			if err != nil {
				t.Fatalf("read float32: %v", err)
			}
			if math.Abs(float64(got)-123.456) > 1e-3 {
				t.Errorf("expected 123.456, got %v", got)
			}

			// 2. Пишем отрицательное дробное число -42.75 и читаем обратно
			if err := client.WriteFloat32(0, -42.75); err != nil {
				t.Fatalf("write float32: %v", err)
			}
			gotAfter, err := client.ReadFloat32(0, modbus.HOLDING_REGISTER)
			if err != nil {
				t.Fatalf("read float32 after write: %v", err)
			}
			if math.Abs(float64(gotAfter)-(-42.75)) > 1e-3 {
				t.Errorf("expected -42.75, got %v", gotAfter)
			}
		})
	}
}

func TestModbus_EndToEndTypesAndAccess(t *testing.T) {
	addr := getFreeAddr(t)

	// Канал с линейным масштабированием x2
	ch, err := mathlayer.CreateChannel(mathlayer.ChannelConfig{
		ID:           "ch_main",
		Type:         "pipeline",
		InitialValue: 10.0,
		Blocks: []mathlayer.BlockSpec{
			{Type: "linear_scale", Config: json.RawMessage(`{"factor": 2.0, "offset": 0.0}`)},
		},
	})
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}

	pi, _ := processimage.New([]string{"ch_main", "ch_signed"}, []float64{10.0, -50.0})

	// Адрес 0 (Holding, WO): запись уставки uint16 в ch_main
	// Адрес 0 (Holding, RO): чтение выхода uint16 из ch_main (пересечение разрешено, т.к. разные права!)
	// Адрес 1 (Holding, RW): чтение/запись отрицательного int16 в ch_signed
	// Адрес 0 (Input Register, RO): чтение выхода uint16 из ch_main через функцию 0x04
	cfg := fmt.Sprintf(`{
		"address": %q,
		"unit_id": 1,
		"bindings": [
			{ "channel_id": "ch_main",   "target": "input",  "register_type": "holding", "address": 0, "data_type": "uint16", "access": "wo" },
			{ "channel_id": "ch_main",   "target": "output", "register_type": "holding", "address": 0, "data_type": "uint16", "access": "ro" },
			{ "channel_id": "ch_signed", "target": "input",  "register_type": "holding", "address": 1, "data_type": "int16",  "access": "rw" },
			{ "channel_id": "ch_main",   "target": "output", "register_type": "input",   "address": 0, "data_type": "uint16", "access": "ro" }
		]
	}`, addr)

	drv, err := transport.CreateDriver("modbus", json.RawMessage(cfg), pi)
	if err != nil {
		t.Fatalf("create driver: %v", err)
	}

	// Второму каналу дадим пустой конвейер (проходной)
	ch2, _ := mathlayer.CreateChannel(mathlayer.ChannelConfig{ID: "ch_signed", Type: "pipeline", InitialValue: -50.0})
	eng := mathlayer.NewEngine([]mathlayer.Channel{ch, ch2}, pi, 15*time.Millisecond)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go eng.Run(ctx)
	go func() { _ = drv.Run(ctx) }()
	time.Sleep(40 * time.Millisecond)

	client, err := modbus.NewClient(&modbus.ClientConfiguration{URL: "tcp://" + addr, Timeout: time.Second})
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	if err := client.Open(); err != nil {
		t.Fatalf("open client: %v", err)
	}
	defer func(client *modbus.ModbusClient) {
		err := client.Close()
		if err != nil {
			t.Fatalf("close client: %v", err)
		}
	}(client)

	// 1. Проверяем чтение Input Register (0x04): 10 * 2 = 20
	inReg, err := client.ReadRegister(0, modbus.INPUT_REGISTER)
	if err != nil {
		t.Fatalf("read input register: %v", err)
	}
	if inReg != 20 {
		t.Errorf("expected input register 20, got %d", inReg)
	}

	// 2. Пишем 35 в Holding Register 0 (WO) -> через тик выход должен стать 35 * 2 = 70
	if err := client.WriteRegister(0, 35); err != nil {
		t.Fatalf("write holding 0: %v", err)
	}
	time.Sleep(40 * time.Millisecond)

	outReg, err := client.ReadRegister(0, modbus.HOLDING_REGISTER)
	if err != nil {
		t.Fatalf("read holding 0: %v", err)
	}
	if outReg != 70 {
		t.Errorf("expected holding register 70 after write, got %d", outReg)
	}

	// 3. Пишем отрицательное число -123 в int16 (Holding Register 1)
	signedVal := int16(-123)
	if err := client.WriteRegister(1, uint16(signedVal)); err != nil {
		t.Fatalf("write int16: %v", err)
	}
	rawSigned, err := client.ReadRegister(1, modbus.HOLDING_REGISTER)
	if err != nil {
		t.Fatalf("read int16: %v", err)
	}
	if int16(rawSigned) != -123 {
		t.Errorf("expected -123, got %d", int16(rawSigned))
	}

	// 4. Попытка чтения несуществующего адреса должна вернуть ошибку
	if _, err := client.ReadRegister(99, modbus.HOLDING_REGISTER); err == nil {
		t.Errorf("expected error reading unmapped address 99")
	}
}
