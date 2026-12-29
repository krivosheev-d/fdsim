package mathlayer_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/krivosheev-d/fdsim/internal/mathlayer"
)

func TestBlocks_SawtoothUnipolar(t *testing.T) {
	bctx := mathlayer.BlockContext{}

	// 1. Нарастающая пила [0..10], период 4с, смещение input = 5
	rampUp, err := mathlayer.CreateBlock("sawtooth", json.RawMessage(`{
		"amplitude": 10.0,
		"period_sec": 4.0
	}`), bctx)
	if err != nil {
		t.Fatalf("create rampUp: %v", err)
	}

	// 25% периода (1с): 5 + 10*0.25 = 7.5
	if got := rampUp.Process(5.0, 1*time.Second); !almostEqual(got, 7.5, 1e-6) {
		t.Errorf("rampUp 25%%: expected 7.5, got %v", got)
	}
	// 75% периода (+2с): 5 + 10*0.75 = 12.5
	if got := rampUp.Process(5.0, 2*time.Second); !almostEqual(got, 12.5, 1e-6) {
		t.Errorf("rampUp 75%%: expected 12.5, got %v", got)
	}

	// 2. Спадающая пила (symmetry = 0.0), амплитуда 10, период 4с
	rampDown, err := mathlayer.CreateBlock("sawtooth", json.RawMessage(`{
		"amplitude": 10.0,
		"period_sec": 4.0,
		"symmetry": 0.0
	}`), bctx)
	if err != nil {
		t.Fatalf("create rampDown: %v", err)
	}
	// 25% периода (1с): 0 + 10*(1 - 0.25) = 7.5
	if got := rampDown.Process(0.0, 1*time.Second); !almostEqual(got, 7.5, 1e-6) {
		t.Errorf("rampDown 25%%: expected 7.5, got %v", got)
	}

	// 3. Треугольник (symmetry = 0.5), амплитуда 10, период 4с
	triangle, err := mathlayer.CreateBlock("sawtooth", json.RawMessage(`{
		"amplitude": 10.0,
		"period_sec": 4.0,
		"symmetry": 0.5
	}`), bctx)
	if err != nil {
		t.Fatalf("create triangle: %v", err)
	}
	// Пик на 50% (2с) -> 10.0
	if got := triangle.Process(0.0, 2*time.Second); !almostEqual(got, 10.0, 1e-6) {
		t.Errorf("triangle 50%%: expected 10.0, got %v", got)
	}
	// Спуск на 75% (+1с) -> 5.0
	if got := triangle.Process(0.0, 1*time.Second); !almostEqual(got, 5.0, 1e-6) {
		t.Errorf("triangle 75%%: expected 5.0, got %v", got)
	}
}

func TestBlocks_SquareAndPWM(t *testing.T) {
	bctx := mathlayer.BlockContext{}

	// Режим 1: Фиксированная скважность 0.25 (25% времени input+10, 75% времени input)
	fixedSq, err := mathlayer.CreateBlock("square", json.RawMessage(`{
		"amplitude": 10.0,
		"period_sec": 4.0,
		"duty_cycle": 0.25
	}`), bctx)
	if err != nil {
		t.Fatalf("create fixed square: %v", err)
	}

	// t = 0.5с (< 1.0с) -> 5 + 10 = 15
	if got := fixedSq.Process(5.0, 500*time.Millisecond); !almostEqual(got, 15.0, 1e-6) {
		t.Errorf("fixed square high: expected 15.0, got %v", got)
	}
	// t = 1.5с (> 1.0с) -> 5 + 0 = 5
	if got := fixedSq.Process(5.0, 1*time.Second); !almostEqual(got, 5.0, 1e-6) {
		t.Errorf("fixed square low: expected 5.0, got %v", got)
	}

	// Режим 2: ШИМ (duty_cycle не задан -> input трактуется как заполнение 0..100%)
	pwm, err := mathlayer.CreateBlock("square", json.RawMessage(`{
		"amplitude": 24.0,
		"period_sec": 1.0
	}`), bctx)
	if err != nil {
		t.Fatalf("create pwm square: %v", err)
	}

	// Подаем скважность 30% (input = 30.0):
	// t = 0.2с (фаза 0.2 < 0.3) -> 24.0 В
	if got := pwm.Process(30.0, 200*time.Millisecond); !almostEqual(got, 24.0, 1e-6) {
		t.Errorf("PWM 30%% at t=0.2s: expected 24.0, got %v", got)
	}
	// t = 0.4с (фаза 0.4 > 0.3) -> 0.0 В
	if got := pwm.Process(30.0, 200*time.Millisecond); !almostEqual(got, 0.0, 1e-6) {
		t.Errorf("PWM 30%% at t=0.4s: expected 0.0, got %v", got)
	}
	// Подаем скважность 0% -> всегда 0
	if got := pwm.Process(0.0, 650*time.Millisecond); !almostEqual(got, 0.0, 1e-6) {
		t.Errorf("PWM 0%%: expected 0.0, got %v", got)
	}
	// Подаем скважность 100% -> всегда 24.0
	if got := pwm.Process(100.0, 500*time.Millisecond); !almostEqual(got, 24.0, 1e-6) {
		t.Errorf("PWM 100%%: expected 24.0, got %v", got)
	}
}

func TestBlocks_RandomSteps(t *testing.T) {
	rs, err := mathlayer.CreateBlock("random_steps", json.RawMessage(`{
		"min_value": 10.0,
		"max_value": 20.0,
		"min_hold_sec": 0.2,
		"max_hold_sec": 0.3
	}`), mathlayer.BlockContext{})
	if err != nil {
		t.Fatalf("create random_steps: %v", err)
	}

	v1 := rs.Process(5.0, 50*time.Millisecond)
	if v1 < 15.0 || v1 > 25.0 {
		t.Fatalf("value out of bounds [15..25]: %v", v1)
	}
	v2 := rs.Process(5.0, 50*time.Millisecond)
	if v1 != v2 {
		t.Errorf("expected value to hold steady during hold interval, got %v then %v", v1, v2)
	}

	unique := make(map[float64]struct{})
	for i := 0; i < 50; i++ {
		v := rs.Process(5.0, 100*time.Millisecond)
		if v < 15.0 || v > 25.0 {
			t.Fatalf("value out of bounds [15..25]: %v", v)
		}
		unique[v] = struct{}{}
	}
	if len(unique) < 10 {
		t.Errorf("expected at least 10 different steps over 5s, got %d", len(unique))
	}
}

func TestBlocks_DelayRingBuffer(t *testing.T) {
	// Цикл 100мс, задержка 300мс -> кольцевой буфер на 3 такта, заполнен -1.0
	bctx := mathlayer.BlockContext{ScanCycle: 100 * time.Millisecond}
	d, err := mathlayer.CreateBlock("delay", json.RawMessage(`{
		"delay_sec": 0.3,
		"initial_value": -1.0
	}`), bctx)
	if err != nil {
		t.Fatalf("create delay: %v", err)
	}

	dt := 100 * time.Millisecond

	// Такты 1, 2, 3: кладем 10, 20, 30 -> получаем начальные -1.0
	if got := d.Process(10.0, dt); !almostEqual(got, -1.0, 1e-6) {
		t.Errorf("tick 1: expected -1.0, got %v", got)
	}
	if got := d.Process(20.0, dt); !almostEqual(got, -1.0, 1e-6) {
		t.Errorf("tick 2: expected -1.0, got %v", got)
	}
	if got := d.Process(30.0, dt); !almostEqual(got, -1.0, 1e-6) {
		t.Errorf("tick 3: expected -1.0, got %v", got)
	}

	// Такт 4 (курсор вернулся на 0): кладем 40 -> должен выйти 10!
	if got := d.Process(40.0, dt); !almostEqual(got, 10.0, 1e-6) {
		t.Errorf("tick 4: expected 10.0, got %v", got)
	}
	// Такт 5: кладем 50 -> должен выйти 20!
	if got := d.Process(50.0, dt); !almostEqual(got, 20.0, 1e-6) {
		t.Errorf("tick 5: expected 20.0, got %v", got)
	}
	// Такт 6: кладем 60 -> должен выйти 30!
	if got := d.Process(60.0, dt); !almostEqual(got, 30.0, 1e-6) {
		t.Errorf("tick 6: expected 30.0, got %v", got)
	}
}

func TestBlocks_ActuatorWithLimits(t *testing.T) {
	// Цилиндр со скоростью 20 мм/с и механическими упорами [10..80] мм, старт с 20 мм
	act, err := mathlayer.CreateBlock("actuator", json.RawMessage(`{
		"speed_per_sec": 20.0,
		"initial_value": 20.0,
		"min": 10.0,
		"max": 80.0
	}`), mathlayer.BlockContext{})
	if err != nil {
		t.Fatalf("create actuator: %v", err)
	}

	// Задаем уставку 150 мм (выше max=80). За 1с продвинется на +20 -> 40 мм
	if got := act.Process(150.0, 1*time.Second); !almostEqual(got, 40.0, 1e-6) {
		t.Errorf("t=1s: expected 40.0, got %v", got)
	}

	// За следующие 10с должен упереться ровно в верхний упор max = 80.0 мм
	if got := act.Process(150.0, 10*time.Second); !almostEqual(got, 80.0, 1e-6) {
		t.Errorf("upper limit: expected 80.0, got %v", got)
	}

	// Задаем уставку -50 мм (ниже min=10). За 10с должен упереться ровно в нижний упор min = 10.0 мм
	if got := act.Process(-50.0, 10*time.Second); !almostEqual(got, 10.0, 1e-6) {
		t.Errorf("lower limit: expected 10.0, got %v", got)
	}
}

func TestBlocks_AdvancedValidationErrors(t *testing.T) {
	validCtx := mathlayer.BlockContext{ScanCycle: 100 * time.Millisecond}

	bad := []struct {
		blockType string
		cfg       string
		ctx       mathlayer.BlockContext
	}{
		{"sawtooth", `{"amplitude": 1, "period_sec": 0}`, validCtx},
		{"sawtooth", `{"amplitude": 1, "period_sec": 1, "symmetry": 1.5}`, validCtx},
		{"square", `{"amplitude": 1, "period_sec": -1}`, validCtx},
		{"square", `{"amplitude": 1, "period_sec": 1, "duty_cycle": 1.5}`, validCtx},
		{"random_steps", `{"min_value": 10, "max_value": 5, "min_hold_sec": 1, "max_hold_sec": 2}`, validCtx},
		{"random_steps", `{"min_value": 1, "max_value": 5, "min_hold_sec": 3, "max_hold_sec": 1}`, validCtx},
		{"delay", `{"delay_sec": -0.5}`, validCtx},
		{"delay", `{"delay_sec": 1.0}`, mathlayer.BlockContext{ScanCycle: 0}},
		{"actuator", `{"speed_per_sec": 0}`, validCtx},
		{"actuator", `{"speed_per_sec": 10, "min": 50, "max": 10}`, validCtx},
	}

	for _, tc := range bad {
		if _, err := mathlayer.CreateBlock(tc.blockType, json.RawMessage(tc.cfg), tc.ctx); err == nil {
			t.Errorf("expected error for %q with cfg %s", tc.blockType, tc.cfg)
		}
	}
}
