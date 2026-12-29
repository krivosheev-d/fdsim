package mathlayer

import (
	"encoding/json"
	"fmt"
	"time"
)

// BaseBlock — базовый математический блок. Принимает сигнал, преобразует его с учетом dt и отдает дальше.
type BaseBlock interface {
	Process(input float64, dt time.Duration) float64
}

type BlockContext struct {
	ScanCycle time.Duration
}

type BlockFactory func(rawCfg json.RawMessage, bctx BlockContext) (BaseBlock, error)

var blockRegistry = map[string]BlockFactory{}

func RegisterBlock(blockType string, factory BlockFactory) {
	blockRegistry[blockType] = factory
}

func CreateBlock(blockType string, rawCfg json.RawMessage, bctx BlockContext) (BaseBlock, error) {
	factory, ok := blockRegistry[blockType]
	if !ok {
		return nil, fmt.Errorf("unknown block type: %s", blockType)
	}
	return factory(rawCfg, bctx)
}
