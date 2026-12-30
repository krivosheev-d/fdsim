package main

import (
	"context"
	"flag"
	"log/slog"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/krivosheev-d/fdsim/internal/config"
	"github.com/krivosheev-d/fdsim/internal/mathlayer"
	"github.com/krivosheev-d/fdsim/internal/processimage"
	"github.com/krivosheev-d/fdsim/internal/transport"
	_ "github.com/krivosheev-d/fdsim/internal/transport/modbus"
	_ "github.com/krivosheev-d/fdsim/internal/transport/mqtt"
	_ "github.com/krivosheev-d/fdsim/internal/transport/opcua"
)

func main() {
	cfgPath := flag.String("config", "configs/device.json", "path to device config json")
	flag.Parse()

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		slog.Error("failed to load config", "error", err)
		os.Exit(1)
	}

	scanRate := time.Duration(cfg.Device.ScanCycleMs) * time.Millisecond

	channels := make([]mathlayer.Channel, 0, len(cfg.Channels))
	channelIDs := make([]string, 0, len(cfg.Channels))
	initialValues := make([]float64, 0, len(cfg.Channels))

	for _, chCfg := range cfg.Channels {
		ch, err := mathlayer.CreateChannel(mathlayer.ChannelConfig{
			ID:           chCfg.ID,
			Type:         chCfg.Type,
			InitialValue: chCfg.InitialValue,
			Blocks:       chCfg.Blocks,
			Extra:        chCfg.Config,
			ScanCycle:    scanRate,
		})
		if err != nil {
			slog.Error("failed to create channel", "channel_id", chCfg.ID, "error", err)
			os.Exit(1)
		}
		channels = append(channels, ch)
		channelIDs = append(channelIDs, chCfg.ID)
		initialValues = append(initialValues, chCfg.InitialValue)
	}

	pi, err := processimage.New(channelIDs, initialValues)
	if err != nil {
		slog.Error("failed to init process image", "error", err)
		os.Exit(1)
	}

	drivers := make([]transport.Driver, 0, len(cfg.Transports))
	for i, trCfg := range cfg.Transports {
		drv, err := transport.CreateDriver(trCfg.Type, trCfg.Config, pi)
		if err != nil {
			slog.Error("failed to create transport driver", "index", i, "type", trCfg.Type, "error", err)
			os.Exit(1)
		}
		drivers = append(drivers, drv)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var wg sync.WaitGroup

	engine := mathlayer.NewEngine(channels, pi, scanRate)

	wg.Go(func() {
		engine.Run(ctx)
	})

	for _, drv := range drivers {
		wg.Add(1)
		go func(d transport.Driver) {
			defer wg.Done()
			if err := d.Run(ctx); err != nil {
				slog.Error("transport driver stopped with error", "error", err)
				stop()
			}
		}(drv)
	}

	slog.Info("Field device simulator running", "device_id", cfg.Device.ID)
	wg.Wait()
	slog.Info("Field device simulator stopped cleanly")
}
