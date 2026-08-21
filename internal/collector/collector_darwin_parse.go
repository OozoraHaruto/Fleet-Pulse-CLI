package collector

import (
	"regexp"
	"strconv"
)

var darwinCPUTemperaturePattern = regexp.MustCompile(`(?i)CPU\s+(?:die\s+)?temperature:\s*([0-9.]+)\s*C`)

func darwinCPUTemperatureCommand() (string, []string) {
	return "/usr/bin/powermetrics", []string{"--samplers", "smc", "-n", "1", "-i", "1000"}
}

func darwinCPUTemperatureFromPowermetrics(out []byte) (float64, bool) {
	matches := darwinCPUTemperaturePattern.FindStringSubmatch(string(out))
	if len(matches) != 2 {
		return 0, false
	}
	value, err := strconv.ParseFloat(matches[1], 64)
	if err != nil || value < -100 || value > 200 {
		return 0, false
	}
	return value, true
}
