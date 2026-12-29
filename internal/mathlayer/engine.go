package mathlayer

import (
	"context"
	"log/slog"
	"time"

	"github.com/krivosheev-d/fdsim/internal/processimage"
)

type Engine struct {
	channels  []Channel
	inBuffer  []float64
	outBuffer []float64
	pi        *processimage.ProcessImage
	scanRate  time.Duration
}

func NewEngine(channels []Channel, pi *processimage.ProcessImage, scanRate time.Duration) *Engine {
	return &Engine{
		channels:  channels,
		inBuffer:  make([]float64, len(channels)),
		outBuffer: make([]float64, len(channels)),
		pi:        pi,
		scanRate:  scanRate,
	}
}

func (e *Engine) Run(ctx context.Context) {
	ticker := time.NewTicker(e.scanRate)
	defer ticker.Stop()

	lastScan := time.Now()
	slog.Info("scan cycle started", "rate", e.scanRate, "channels", len(e.channels))

	for {
		select {
		case <-ctx.Done():
			slog.Info("scan cycle stopped")
			return

		case now := <-ticker.C:
			dt := now.Sub(lastScan)
			lastScan = now

			// 1. Снимаем актуальные входы (уставки/смещения) из Process Image
			e.pi.ReadInputsSnapshot(e.inBuffer)

			// 2. Прогоняем каждый канал без удержания блокировок
			for i, ch := range e.channels {
				e.outBuffer[i] = ch.Execute(e.inBuffer[i], dt)
			}

			// 3. Публикуем выходы в Process Image за один Lock
			e.pi.WriteOutputsSnapshot(e.outBuffer)
		}
	}
}
