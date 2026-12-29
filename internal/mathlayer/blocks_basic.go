package mathlayer

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"time"
)

func init() {
	RegisterBlock("sine", newSineBlock)
	RegisterBlock("noise", newNoiseBlock)
	RegisterBlock("clamp", newClampBlock)
	RegisterBlock("linear_scale", newLinearScaleBlock)
	RegisterBlock("inertia", newInertiaBlock)
}

func decodeStrict(raw json.RawMessage, dst any) error {
	if len(raw) == 0 {
		return fmt.Errorf("block config is empty")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	return dec.Decode(dst)
}

// --- 1. sine ---

type sineConfig struct {
	Amplitude float64 `json:"amplitude"`
	PeriodSec float64 `json:"period_sec"`
	PhaseDeg  float64 `json:"phase_deg"`
}

type sineBlock struct {
	cfg             sineConfig // Неизменяемый конфиг
	currentPhaseRad float64    // Текущее состояние фазы в радианах
}

func newSineBlock(raw json.RawMessage, _ BlockContext) (BaseBlock, error) {
	var cfg sineConfig
	if err := decodeStrict(raw, &cfg); err != nil {
		return nil, fmt.Errorf("sine config: %w", err)
	}
	if cfg.PeriodSec <= 0 {
		return nil, fmt.Errorf("sine: period_sec must be > 0")
	}

	initialPhaseRad := cfg.PhaseDeg * math.Pi / 180.0
	return &sineBlock{
		cfg:             cfg,
		currentPhaseRad: initialPhaseRad,
	}, nil
}

func (b *sineBlock) Process(input float64, dt time.Duration) float64 {
	angularFreq := 2 * math.Pi / b.cfg.PeriodSec
	b.currentPhaseRad += angularFreq * dt.Seconds()
	if b.currentPhaseRad > 2*math.Pi {
		b.currentPhaseRad = math.Mod(b.currentPhaseRad, 2*math.Pi)
	}
	return input + b.cfg.Amplitude*math.Sin(b.currentPhaseRad)
}

// --- 2. noise ---

type noiseConfig struct {
	MaxDeviation float64 `json:"max_deviation"`
}

type noiseBlock struct {
	cfg noiseConfig
}

func newNoiseBlock(raw json.RawMessage, _ BlockContext) (BaseBlock, error) {
	var cfg noiseConfig
	if err := decodeStrict(raw, &cfg); err != nil {
		return nil, fmt.Errorf("noise config: %w", err)
	}
	if cfg.MaxDeviation < 0 {
		return nil, fmt.Errorf("noise: max_deviation must be >= 0")
	}
	return &noiseBlock{cfg: cfg}, nil
}

func (b *noiseBlock) Process(input float64, _ time.Duration) float64 {
	if b.cfg.MaxDeviation == 0 {
		return input
	}
	return input + (rand.Float64()*2-1)*b.cfg.MaxDeviation
}

// --- 3. clamp ---

type clampConfig struct {
	Min float64 `json:"min"`
	Max float64 `json:"max"`
}

type clampBlock struct {
	cfg clampConfig
}

func newClampBlock(raw json.RawMessage, _ BlockContext) (BaseBlock, error) {
	var cfg clampConfig
	if err := decodeStrict(raw, &cfg); err != nil {
		return nil, fmt.Errorf("clamp config: %w", err)
	}
	if cfg.Min > cfg.Max {
		return nil, fmt.Errorf("clamp: min (%v) cannot be greater than max (%v)", cfg.Min, cfg.Max)
	}
	return &clampBlock{cfg: cfg}, nil
}

func (b *clampBlock) Process(input float64, _ time.Duration) float64 {
	if input < b.cfg.Min {
		return b.cfg.Min
	}
	if input > b.cfg.Max {
		return b.cfg.Max
	}
	return input
}

// --- 4. linear_scale ---

type linearScaleConfig struct {
	Factor float64 `json:"factor"`
	Offset float64 `json:"offset"`
}

type linearScaleBlock struct {
	cfg linearScaleConfig
}

func newLinearScaleBlock(raw json.RawMessage, _ BlockContext) (BaseBlock, error) {
	var cfg linearScaleConfig
	if err := decodeStrict(raw, &cfg); err != nil {
		return nil, fmt.Errorf("linear_scale config: %w", err)
	}
	return &linearScaleBlock{cfg: cfg}, nil
}

func (b *linearScaleBlock) Process(input float64, _ time.Duration) float64 {
	return input*b.cfg.Factor + b.cfg.Offset
}

// --- 5. inertia (Инерционное звено 1-го порядка: плавно приближает выход к входу за время T) ---

type inertiaConfig struct {
	TimeConstantSec float64 `json:"time_constant_sec"` // Постоянная времени T в секундах
	InitialValue    float64 `json:"initial_value"`     // Стартовое значение на выходе при запуске (по умолчанию 0)
}

type inertiaBlock struct {
	cfg          inertiaConfig
	currentValue float64
}

func newInertiaBlock(raw json.RawMessage, _ BlockContext) (BaseBlock, error) {
	var cfg inertiaConfig
	if err := decodeStrict(raw, &cfg); err != nil {
		return nil, fmt.Errorf("inertia config: %w", err)
	}
	if cfg.TimeConstantSec <= 0 {
		return nil, fmt.Errorf("inertia: time_constant_sec must be > 0")
	}

	return &inertiaBlock{
		cfg:          cfg,
		currentValue: cfg.InitialValue,
	}, nil
}

func (b *inertiaBlock) Process(input float64, dt time.Duration) float64 {
	alpha := 1.0 - math.Exp(-dt.Seconds()/b.cfg.TimeConstantSec)
	b.currentValue += alpha * (input - b.currentValue)
	return b.currentValue
}
