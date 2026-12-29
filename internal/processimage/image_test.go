package processimage_test

import (
	"sync"
	"testing"

	"github.com/krivosheev-d/fdsim/internal/processimage"
)

func TestProcessImage_InitAndResolve(t *testing.T) {
	// Ошибка при несовпадении длин
	if _, err := processimage.New([]string{"a", "b"}, []float64{1.0}); err == nil {
		t.Fatal("expected length mismatch error")
	}

	// Ошибка при дубликате ID
	if _, err := processimage.New([]string{"a", "a"}, []float64{1.0, 2.0}); err == nil {
		t.Fatal("expected duplicate channel id error")
	}

	pi, err := processimage.New([]string{"temp", "press"}, []float64{20.0, 1.5})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	idx, ok := pi.Resolve("press")
	if !ok || idx != 1 {
		t.Fatalf("expected index 1 for 'press', got %v (ok=%v)", idx, ok)
	}

	if _, ok := pi.Resolve("unknown"); ok {
		t.Fatal("expected false for unknown channel")
	}
}

func TestProcessImage_ReadWriteBatch(t *testing.T) {
	pi, err := processimage.New([]string{"ch0", "ch1"}, []float64{10.0, 20.0})
	if err != nil {
		t.Fatalf("init error: %v", err)
	}

	// Обновляем вход ch0 и выходы обоих каналов
	pi.WriteInput(0, 99.0)
	pi.WriteOutputsSnapshot([]float64{11.5, 22.5})

	// Проверяем снимок входов
	inSnap := make([]float64, 2)
	pi.ReadInputsSnapshot(inSnap)
	if inSnap[0] != 99.0 || inSnap[1] != 20.0 {
		t.Errorf("unexpected inputs snapshot: %v", inSnap)
	}

	// Проверяем смешанное пакетное чтение (input ch0, output ch0, output ch1)
	dst := make([]float64, 3)
	pi.ReadBatch(
		[]processimage.ChannelIndex{0, 0, 1},
		[]bool{true, false, false},
		dst,
	)

	expected := []float64{99.0, 11.5, 22.5}
	for i := range expected {
		if dst[i] != expected[i] {
			t.Errorf("dst[%d]: expected %v, got %v", i, expected[i], dst[i])
		}
	}
}

func TestProcessImage_Concurrency(t *testing.T) {
	pi, _ := processimage.New([]string{"ch0", "ch1"}, []float64{0, 0})

	var wg sync.WaitGroup
	// Симулируем писателя математики
	wg.Go(func() {
		buf := make([]float64, 2)
		for range 1000 {
			pi.ReadInputsSnapshot(buf)
			buf[0] += 1
			buf[1] += 2
			pi.WriteOutputsSnapshot(buf)
		}
	})

	// Симулируем сетевых читателей и писателей
	for range 4 {
		wg.Go(func() {
			dst := make([]float64, 2)
			for i := range 1000 {
				pi.WriteInput(0, float64(i))
				pi.ReadBatch([]processimage.ChannelIndex{0, 1}, []bool{false, true}, dst)
			}
		})
	}

	wg.Wait()
}
