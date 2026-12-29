package mathlayer_test

import (
	"encoding/json"
	"math"
	"testing"
	"time"

	"github.com/krivosheev-d/fdsim/internal/mathlayer"
)

func almostEqual(a, b, tol float64) bool {
	return math.Abs(a-b) <= tol
}

func TestBlocks_Sine(t *testing.T) {
	b, err := mathlayer.CreateBlock("sine", json.RawMessage(`{
		"amplitude": 10.0,
		"period_sec": 4.0,
		"phase_deg": 90
	}`), mathlayer.BlockContext{})
	if err != nil {
		t.Fatalf("create sine: %v", err)
	}

	// При dt = 0 и начальной фазе 90°: sin(90°) = 1 -> input(5) + 10*1 = 15
	if got := b.Process(5.0, 0); !almostEqual(got, 15.0, 1e-6) {
		t.Errorf("t=0: expected 15.0, got %v", got)
	}

	// Прошла 1 секунда (четверть периода 4с -> +90°, итого 180°): sin(180°) = 0 -> 5 + 0 = 5
	if got := b.Process(5.0, 1*time.Second); !almostEqual(got, 5.0, 1e-6) {
		t.Errorf("t=1s: expected 5.0, got %v", got)
	}
}

func TestBlocks_Noise(t *testing.T) {
	b, err := mathlayer.CreateBlock("noise", json.RawMessage(`{"max_deviation": 0.5}`), mathlayer.BlockContext{})
	if err != nil {
		t.Fatalf("create noise: %v", err)
	}

	uniqueValues := make(map[float64]struct{}, 100)
	for range 100 {
		got := b.Process(10.0, 100*time.Millisecond)
		if got < 9.5 || got > 10.5 {
			t.Fatalf("noise out of bounds [9.5..10.5]: %v", got)
		}
		uniqueValues[got] = struct{}{}
	}

	// Проверяем, что генератор действительно меняет сигнал, а не возвращает константу
	if len(uniqueValues) < 90 {
		t.Errorf("expected varied noise values, got only %d unique values out of 100", len(uniqueValues))
	}
}

func TestBlocks_ClampAndLinearScale(t *testing.T) {
	scale, err := mathlayer.CreateBlock("linear_scale", json.RawMessage(`{"factor": 2.0, "offset": 10.0}`), mathlayer.BlockContext{})
	if err != nil {
		t.Fatalf("create linear_scale: %v", err)
	}
	clamp, err := mathlayer.CreateBlock("clamp", json.RawMessage(`{"min": 0.0, "max": 25.0}`), mathlayer.BlockContext{})
	if err != nil {
		t.Fatalf("create clamp: %v", err)
	}

	// input = 10 -> scale = 10*2 + 10 = 30 -> clamp = 25
	v := scale.Process(10.0, time.Second)
	v = clamp.Process(v, time.Second)
	if !almostEqual(v, 25.0, 1e-6) {
		t.Errorf("expected 25.0, got %v", v)
	}

	// input = -20 -> scale = -30 -> clamp = 0
	v = scale.Process(-20.0, time.Second)
	v = clamp.Process(v, time.Second)
	if !almostEqual(v, 0.0, 1e-6) {
		t.Errorf("expected 0.0, got %v", v)
	}
}

func TestBlocks_Inertia(t *testing.T) {
	// T = 10 сек, стартуем с 0, подаем на вход ступеньку 100
	b, err := mathlayer.CreateBlock("inertia", json.RawMessage(`{
		"time_constant_sec": 10.0,
		"initial_value": 0.0
	}`), mathlayer.BlockContext{})
	if err != nil {
		t.Fatalf("create inertia: %v", err)
	}

	// По теории автоматического управления за время t = T (10 сек) выход должен достичь 1 - e^-1 ≈ 63.212%
	got := b.Process(100.0, 10*time.Second)
	expected := 100.0 * (1.0 - math.Exp(-1.0))
	if !almostEqual(got, expected, 1e-4) {
		t.Errorf("at t=T expected %.4f, got %.4f", expected, got)
	}
}

func TestBlocks_ValidationErrors(t *testing.T) {
	invalidConfigs := []struct {
		blockType string
		cfg       string
	}{
		{"unknown_block", `{}`},
		{"sine", `{"amplitude": 1, "period_sec": 0}`},
		{"sine", `{"amplitude": 1, "period_sec": 1, "unknown_field": 123}`},
		{"noise", `{"max_deviation": -1}`},
		{"clamp", `{"min": 10, "max": 5}`},
		{"inertia", `{"time_constant_sec": -5}`},
	}

	for _, tc := range invalidConfigs {
		if _, err := mathlayer.CreateBlock(tc.blockType, json.RawMessage(tc.cfg), mathlayer.BlockContext{}); err == nil {
			t.Errorf("expected error for block %q with config %s", tc.blockType, tc.cfg)
		}
	}
}
