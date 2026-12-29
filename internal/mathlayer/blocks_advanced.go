package mathlayer

import (
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"time"
)

func init() {
	RegisterBlock("sawtooth", newSawtoothBlock)
	RegisterBlock("square", newSquareBlock)
	RegisterBlock("random_steps", newRandomStepsBlock)
	RegisterBlock("delay", newDelayBlock)
	RegisterBlock("actuator", newActuatorBlock)
}

// --- 1. sawtooth (Униполярная пила [0..Amplitude]: нарастающая, спадающая или треугольник) ---

type sawtoothConfig struct {
	Amplitude float64  `json:"amplitude"`
	PeriodSec float64  `json:"period_sec"`
	PhaseDeg  float64  `json:"phase_deg"`
	Symmetry  *float64 `json:"symmetry,omitempty"` // [0.0..1.0]: 1.0 = нарастающая (default), 0.0 = спадающая, 0.5 = треугольник
}

type sawtoothBlock struct {
	cfg      sawtoothConfig
	symmetry float64
	phase    float64 // [0.0..1.0)
}

func newSawtoothBlock(raw json.RawMessage, _ BlockContext) (BaseBlock, error) {
	var cfg sawtoothConfig
	if err := decodeStrict(raw, &cfg); err != nil {
		return nil, fmt.Errorf("sawtooth config: %w", err)
	}
	if cfg.PeriodSec <= 0 {
		return nil, fmt.Errorf("sawtooth: period_sec must be > 0")
	}

	sym := 1.0
	if cfg.Symmetry != nil {
		sym = *cfg.Symmetry
	}
	if sym < 0.0 || sym > 1.0 {
		return nil, fmt.Errorf("sawtooth: symmetry must be between 0.0 and 1.0")
	}

	normPhase := math.Mod(cfg.PhaseDeg/360.0, 1.0)
	if normPhase < 0 {
		normPhase += 1.0
	}

	return &sawtoothBlock{
		cfg:      cfg,
		symmetry: sym,
		phase:    normPhase,
	}, nil
}

func (b *sawtoothBlock) Process(input float64, dt time.Duration) float64 {
	b.phase = math.Mod(b.phase+dt.Seconds()/b.cfg.PeriodSec, 1.0)

	var wave float64 // Диапазон [0.0..1.0]
	switch {
	case b.symmetry == 1.0:
		wave = b.phase
	case b.symmetry == 0.0:
		wave = 1.0 - b.phase
	case b.phase < b.symmetry:
		wave = b.phase / b.symmetry
	default:
		wave = (1.0 - b.phase) / (1.0 - b.symmetry)
	}

	return input + b.cfg.Amplitude*wave
}

// --- 2. square (Меандр или ШИМ-генератор, если duty_cycle не задан в конфиге) ---

type squareConfig struct {
	Amplitude float64  `json:"amplitude"`
	PeriodSec float64  `json:"period_sec"`
	PhaseDeg  float64  `json:"phase_deg"`
	DutyCycle *float64 `json:"duty_cycle,omitempty"` // Если задано (0..1) — фикс. скважность; если nil — режим ШИМ от input (0..100%)
}

type squareBlock struct {
	cfg   squareConfig
	phase float64 // [0.0..1.0)
}

func newSquareBlock(raw json.RawMessage, _ BlockContext) (BaseBlock, error) {
	var cfg squareConfig
	if err := decodeStrict(raw, &cfg); err != nil {
		return nil, fmt.Errorf("square config: %w", err)
	}
	if cfg.PeriodSec <= 0 {
		return nil, fmt.Errorf("square: period_sec must be > 0")
	}
	if cfg.DutyCycle != nil && (*cfg.DutyCycle < 0.0 || *cfg.DutyCycle > 1.0) {
		return nil, fmt.Errorf("square: duty_cycle must be between 0.0 and 1.0")
	}

	normPhase := math.Mod(cfg.PhaseDeg/360.0, 1.0)
	if normPhase < 0 {
		normPhase += 1.0
	}

	return &squareBlock{
		cfg:   cfg,
		phase: normPhase,
	}, nil
}

func (b *squareBlock) Process(input float64, dt time.Duration) float64 {
	b.phase = math.Mod(b.phase+dt.Seconds()/b.cfg.PeriodSec, 1.0)

	// Режим 1: Фиксированная скважность (классический генератор меандра со смещением input)
	if b.cfg.DutyCycle != nil {
		if b.phase < *b.cfg.DutyCycle {
			return input + b.cfg.Amplitude
		}
		return input
	}

	// Режим 2: ШИМ (input трактуется как заполнение в процентах 0..100%)
	duty := input / 100.0
	if duty <= 0.0 {
		return 0.0
	}
	if duty >= 1.0 || b.phase < duty {
		return b.cfg.Amplitude
	}
	return 0.0
}

// --- 3. random_steps (Случайные скачки со случайной длительностью паузы) ---

type randomStepsConfig struct {
	MinValue   float64 `json:"min_value"`
	MaxValue   float64 `json:"max_value"`
	MinHoldSec float64 `json:"min_hold_sec"`
	MaxHoldSec float64 `json:"max_hold_sec"`
}

type randomStepsBlock struct {
	cfg          randomStepsConfig
	currentLevel float64
	remainingSec float64
	initialized  bool
}

func newRandomStepsBlock(raw json.RawMessage, _ BlockContext) (BaseBlock, error) {
	var cfg randomStepsConfig
	if err := decodeStrict(raw, &cfg); err != nil {
		return nil, fmt.Errorf("random_steps config: %w", err)
	}
	if cfg.MinValue > cfg.MaxValue {
		return nil, fmt.Errorf("random_steps: min_value (%v) cannot be greater than max_value (%v)", cfg.MinValue, cfg.MaxValue)
	}
	if cfg.MinHoldSec <= 0 || cfg.MaxHoldSec < cfg.MinHoldSec {
		return nil, fmt.Errorf("random_steps: invalid hold interval [%v..%v]", cfg.MinHoldSec, cfg.MaxHoldSec)
	}

	return &randomStepsBlock{cfg: cfg}, nil
}

func (b *randomStepsBlock) rollNext() {
	b.currentLevel = b.cfg.MinValue + rand.Float64()*(b.cfg.MaxValue-b.cfg.MinValue)
	b.remainingSec = b.cfg.MinHoldSec + rand.Float64()*(b.cfg.MaxHoldSec-b.cfg.MinHoldSec)
	b.initialized = true
}

func (b *randomStepsBlock) Process(input float64, dt time.Duration) float64 {
	if !b.initialized {
		b.rollNext()
	}

	b.remainingSec -= dt.Seconds()
	if b.remainingSec <= 0 {
		b.rollNext()
	}

	return input + b.currentLevel
}

// --- 4. delay (Кольцевой буфер фиксированной длины на N тиков) ---

type delayConfig struct {
	DelaySec     float64 `json:"delay_sec"`
	InitialValue float64 `json:"initial_value"`
}

type delayBlock struct {
	buffer []float64
	cursor int // Указывает одновременно на самый старый элемент (чтение) и место для записи нового
}

func newDelayBlock(raw json.RawMessage, bctx BlockContext) (BaseBlock, error) {
	var cfg delayConfig
	if err := decodeStrict(raw, &cfg); err != nil {
		return nil, fmt.Errorf("delay config: %w", err)
	}
	if cfg.DelaySec < 0 {
		return nil, fmt.Errorf("delay: delay_sec must be >= 0")
	}
	if bctx.ScanCycle <= 0 {
		return nil, fmt.Errorf("delay: scan_cycle must be > 0")
	}

	// Вычисляем количество тактов задержки. Если delay_sec == 0, size = 0 (сквозной проход).
	size := int(math.Round(cfg.DelaySec / bctx.ScanCycle.Seconds()))
	buf := make([]float64, size)
	for i := range buf {
		buf[i] = cfg.InitialValue
	}

	return &delayBlock{
		buffer: buf,
		cursor: 0,
	}, nil
}

func (b *delayBlock) Process(input float64, _ time.Duration) float64 {
	if len(b.buffer) == 0 {
		return input
	}

	// В кольцевом буфере длиной N элемент по текущему индексу cursor — ровно тот,
	// который был записан N тактов назад! Читаем его, а на его место пишем новый input.
	delayed := b.buffer[b.cursor]
	b.buffer[b.cursor] = input

	b.cursor++
	if b.cursor >= len(b.buffer) {
		b.cursor = 0
	}

	return delayed
}

// --- 5. actuator (Гидроцилиндр / сервопривод с заданной скоростью и механическими упорами Min/Max) ---

type actuatorConfig struct {
	SpeedPerSec  float64  `json:"speed_per_sec"`
	InitialValue float64  `json:"initial_value"`
	Min          *float64 `json:"min,omitempty"` // Нижний механический упор (опционально)
	Max          *float64 `json:"max,omitempty"` // Верхний механический упор (опционально)
}

type actuatorBlock struct {
	cfg        actuatorConfig
	currentPos float64
}

func newActuatorBlock(raw json.RawMessage, _ BlockContext) (BaseBlock, error) {
	var cfg actuatorConfig
	if err := decodeStrict(raw, &cfg); err != nil {
		return nil, fmt.Errorf("actuator config: %w", err)
	}
	if cfg.SpeedPerSec <= 0 {
		return nil, fmt.Errorf("actuator: speed_per_sec must be > 0")
	}
	if cfg.Min != nil && cfg.Max != nil && *cfg.Min > *cfg.Max {
		return nil, fmt.Errorf("actuator: min (%v) cannot be greater than max (%v)", *cfg.Min, *cfg.Max)
	}

	startPos := clampOptional(cfg.InitialValue, cfg.Min, cfg.Max)

	return &actuatorBlock{
		cfg:        cfg,
		currentPos: startPos,
	}, nil
}

func clampOptional(v float64, minVal, maxVal *float64) float64 {
	if minVal != nil && v < *minVal {
		return *minVal
	}
	if maxVal != nil && v > *maxVal {
		return *maxVal
	}
	return v
}

func (b *actuatorBlock) Process(target float64, dt time.Duration) float64 {
	// Ограничиваем целевую уставку механическими упорами цилиндра
	clampedTarget := clampOptional(target, b.cfg.Min, b.cfg.Max)

	diff := clampedTarget - b.currentPos
	if diff == 0 {
		return b.currentPos
	}

	maxStep := b.cfg.SpeedPerSec * dt.Seconds()
	if math.Abs(diff) <= maxStep {
		b.currentPos = clampedTarget
	} else if diff > 0 {
		b.currentPos += maxStep
	} else {
		b.currentPos -= maxStep
	}

	return b.currentPos
}
