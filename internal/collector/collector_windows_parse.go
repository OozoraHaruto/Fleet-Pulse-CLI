package collector

import (
	"context"
	"math"
	"strconv"
	"strings"
	"time"
)

const windowsCPUTemperatureTimeout = 2 * time.Second

func windowsCPUTemperature(ctx context.Context, run func(context.Context) ([]byte, error)) (float64, bool) {
	temperatureCtx, cancel := context.WithTimeout(ctx, windowsCPUTemperatureTimeout)
	defer cancel()
	out, err := run(temperatureCtx)
	if err != nil {
		return 0, false
	}
	return windowsCPUTemperatureFromCIM(out)
}

func windowsCPUTemperatureFromCIM(out []byte) (float64, bool) {
	var hottest float64
	found := false
	for _, line := range strings.Fields(string(out)) {
		value, err := strconv.ParseFloat(line, 64)
		if err != nil || value <= 0 {
			continue
		}
		celsius := math.Round((value/10-273.15)*100) / 100
		if celsius < -100 || celsius > 200 {
			continue
		}
		if !found || celsius > hottest {
			hottest = celsius
			found = true
		}
	}
	return hottest, found
}
