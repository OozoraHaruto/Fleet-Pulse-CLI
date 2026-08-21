package collector

import "testing"

func TestDarwinCPUTemperatureCommandUsesSMCSampler(t *testing.T) {
	name, args := darwinCPUTemperatureCommand()

	if name != "/usr/bin/powermetrics" {
		t.Fatalf("darwinCPUTemperatureCommand name = %q, want /usr/bin/powermetrics", name)
	}
	want := []string{"--samplers", "smc", "-n", "1", "-i", "1000"}
	if len(args) != len(want) {
		t.Fatalf("darwinCPUTemperatureCommand args = %q, want %q", args, want)
	}
	for i := range want {
		if args[i] != want[i] {
			t.Fatalf("darwinCPUTemperatureCommand args[%d] = %q, want %q", i, args[i], want[i])
		}
	}
}

func TestDarwinCPUTemperatureFromPowermetrics(t *testing.T) {
	out := []byte("CPU die temperature: 57.4 C\n")

	temperature, ok := darwinCPUTemperatureFromPowermetrics(out)

	if !ok {
		t.Fatal("darwinCPUTemperatureFromPowermetrics returned ok=false")
	}
	if temperature != 57.4 {
		t.Fatalf("darwinCPUTemperatureFromPowermetrics = %v, want 57.4", temperature)
	}
}
