package mathlayer

import (
	"encoding/json"
	"fmt"
	"time"
)

type BlockSpec struct {
	Type   string          `json:"type"`
	Config json.RawMessage `json:"config"`
}

type ChannelConfig struct {
	ID           string          `json:"id"`
	Type         string          `json:"type"`
	InitialValue float64         `json:"initial_value"`
	Blocks       []BlockSpec     `json:"blocks"`
	Extra        json.RawMessage `json:"config,omitempty"`
	ScanCycle    time.Duration
}

type Channel interface {
	ID() string
	Execute(input float64, dt time.Duration) float64
}

type ChannelFactory func(cfg ChannelConfig) (Channel, error)

var channelRegistry = map[string]ChannelFactory{}

func RegisterChannel(chType string, factory ChannelFactory) {
	channelRegistry[chType] = factory
}

func CreateChannel(cfg ChannelConfig) (Channel, error) {
	chType := cfg.Type
	if chType == "" {
		chType = "pipeline"
	}
	factory, ok := channelRegistry[chType]
	if !ok {
		return nil, fmt.Errorf("unknown channel type: %s", chType)
	}
	return factory(cfg)
}

type PipelineChannel struct {
	id     string
	blocks []BaseBlock
}

func init() {
	RegisterChannel("pipeline", NewPipelineChannel)
}

func NewPipelineChannel(cfg ChannelConfig) (Channel, error) {
	blocks := make([]BaseBlock, 0, len(cfg.Blocks))
	for i, bSpec := range cfg.Blocks {
		b, err := CreateBlock(bSpec.Type, bSpec.Config, BlockContext{ScanCycle: cfg.ScanCycle})
		if err != nil {
			return nil, fmt.Errorf("channel %s, block #%d (%s): %w", cfg.ID, i, bSpec.Type, err)
		}
		blocks = append(blocks, b)
	}

	return &PipelineChannel{
		id:     cfg.ID,
		blocks: blocks,
	}, nil
}

func (c *PipelineChannel) ID() string { return c.id }

func (c *PipelineChannel) Execute(input float64, dt time.Duration) float64 {
	signal := input
	for _, block := range c.blocks {
		signal = block.Process(signal, dt)
	}
	return signal
}
