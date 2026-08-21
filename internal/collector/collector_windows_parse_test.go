package collector

import (
	"context"
	"testing"
	"time"
)

func TestWindowsCPUTemperatureBoundsCIMCollection(t *testing.T) {
	var deadline time.Time
	temperature, ok := windowsCPUTemperature(context.Background(), func(ctx context.Context) ([]byte, error) {
		var hasDeadline bool
		deadline, hasDeadline = ctx.Deadline()
		if !hasDeadline {
			t.Fatal("windowsCPUTemperature runner context has no deadline")
		}
		return []byte("3157\r\n"), nil
	})

	if !ok || temperature != 42.55 {
		t.Fatalf("windowsCPUTemperature = %v, %v, want 42.55, true", temperature, ok)
	}
	remaining := time.Until(deadline)
	if remaining <= 0 || remaining > windowsCPUTemperatureTimeout {
		t.Fatalf("windowsCPUTemperature deadline remaining = %s, want within %s", remaining, windowsCPUTemperatureTimeout)
	}
}

func TestWindowsCPUTemperatureFromCIMUsesHottestValidZone(t *testing.T) {
	temperature, ok := windowsCPUTemperatureFromCIM([]byte("2982\r\n3157\r\n"))

	if !ok {
		t.Fatal("windowsCPUTemperatureFromCIM returned ok=false")
	}
	if temperature != 42.55 {
		t.Fatalf("windowsCPUTemperatureFromCIM = %v, want 42.55", temperature)
	}
}

func TestWindowsCPUTemperatureFromCIMRejectsInvalidReadings(t *testing.T) {
	if temperature, ok := windowsCPUTemperatureFromCIM([]byte("0\r\nnot-a-number\r\n")); ok {
		t.Fatalf("windowsCPUTemperatureFromCIM = %v, true, want unavailable", temperature)
	}
}
