package processimage

import (
	"fmt"
	"sync"
)

type ChannelIndex int

type ProcessImage struct {
	mu      sync.RWMutex
	inputs  []float64 // Входы каналов (пишет сеть, читает математика)
	outputs []float64 // Выходы каналов (пишет математика, читает сеть)
	idToIdx map[string]ChannelIndex
}

func New(channelIDs []string, initialInputs []float64) (*ProcessImage, error) {
	if len(channelIDs) != len(initialInputs) {
		return nil, fmt.Errorf("channelIDs and initialInputs length mismatch")
	}

	inputs := make([]float64, len(channelIDs))
	copy(inputs, initialInputs)

	outputs := make([]float64, len(channelIDs))
	copy(outputs, initialInputs)

	idToIdx := make(map[string]ChannelIndex, len(channelIDs))
	for i, id := range channelIDs {
		if _, exists := idToIdx[id]; exists {
			return nil, fmt.Errorf("duplicate channel id: %s", id)
		}
		idToIdx[id] = ChannelIndex(i)
	}

	return &ProcessImage{
		inputs:  inputs,
		outputs: outputs,
		idToIdx: idToIdx,
	}, nil
}

func (pi *ProcessImage) Resolve(channelID string) (ChannelIndex, bool) {
	idx, ok := pi.idToIdx[channelID]
	return idx, ok
}

// WriteInput вызывается сетевым драйвером при записи уставки/команды извне.
func (pi *ProcessImage) WriteInput(idx ChannelIndex, val float64) {
	pi.mu.Lock()
	pi.inputs[idx] = val
	pi.mu.Unlock()
}

// ReadInputsSnapshot забирает все текущие входы в начале тика математики.
func (pi *ProcessImage) ReadInputsSnapshot(dst []float64) {
	pi.mu.RLock()
	copy(dst, pi.inputs)
	pi.mu.RUnlock()
}

// WriteOutputsSnapshot публикует все выходы в конце тика математики.
func (pi *ProcessImage) WriteOutputsSnapshot(src []float64) {
	pi.mu.Lock()
	copy(pi.outputs, src)
	pi.mu.Unlock()
}

// ReadBatch читает пачку значений (из outputs или inputs в зависимости от биндинга) за один RLock.
func (pi *ProcessImage) ReadBatch(indices []ChannelIndex, isInput []bool, dst []float64) {
	pi.mu.RLock()
	for i, idx := range indices {
		if isInput[i] {
			dst[i] = pi.inputs[idx]
		} else {
			dst[i] = pi.outputs[idx]
		}
	}
	pi.mu.RUnlock()
}
