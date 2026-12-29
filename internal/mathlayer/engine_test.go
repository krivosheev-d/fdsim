package mathlayer_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/krivosheev-d/fdsim/internal/mathlayer"
	"github.com/krivosheev-d/fdsim/internal/processimage"
)

func TestEngine_RunAndFeedback(t *testing.T) {
	ch, err := mathlayer.CreateChannel(mathlayer.ChannelConfig{
		ID:           "ch1",
		Type:         "pipeline",
		InitialValue: 10.0,
		Blocks: []mathlayer.BlockSpec{
			{Type: "linear_scale", Config: json.RawMessage(`{"factor": 2.0, "offset": 0.0}`)},
		},
	})
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}

	pi, _ := processimage.New([]string{"ch1"}, []float64{10.0})
	eng := mathlayer.NewEngine([]mathlayer.Channel{ch}, pi, 15*time.Millisecond)

	ctx := t.Context()
	go eng.Run(ctx)

	// Ждем первый тик: 10 * 2 = 20
	time.Sleep(35 * time.Millisecond)
	dst := make([]float64, 1)
	pi.ReadBatch([]processimage.ChannelIndex{0}, []bool{false}, dst)
	if !almostEqual(dst[0], 20.0, 1e-6) {
		t.Fatalf("expected output 20.0, got %v", dst[0])
	}

	// Меняем вход на 50 -> на следующем тике выход должен стать 100
	pi.WriteInput(0, 50.0)
	time.Sleep(35 * time.Millisecond)
	pi.ReadBatch([]processimage.ChannelIndex{0}, []bool{false}, dst)
	if !almostEqual(dst[0], 100.0, 1e-6) {
		t.Fatalf("expected output 100.0 after input change, got %v", dst[0])
	}
}
