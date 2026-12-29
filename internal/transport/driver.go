package transport

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/krivosheev-d/fdsim/internal/processimage"
)

type Driver interface {
	Run(ctx context.Context) error
}

type DriverFactory func(rawCfg json.RawMessage, pi *processimage.ProcessImage) (Driver, error)

var registry = map[string]DriverFactory{}

func RegisterDriver(driverType string, factory DriverFactory) {
	registry[driverType] = factory
}

func CreateDriver(driverType string, rawCfg json.RawMessage, pi *processimage.ProcessImage) (Driver, error) {
	factory, ok := registry[driverType]
	if !ok {
		return nil, fmt.Errorf("unknown transport driver: %s", driverType)
	}
	return factory(rawCfg, pi)
}
