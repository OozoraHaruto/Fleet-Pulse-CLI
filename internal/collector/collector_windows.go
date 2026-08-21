//go:build windows

package collector

import (
	"context"
	"os/exec"
	"runtime"
	"time"

	"github.com/haruto/fleetpulse/internal/schema"
)

func collectCPU(ctx context.Context) schema.CPUSection {
	section := schema.CPUSection{
		SectionStatus: schema.SectionStatus{Status: schema.StatusAvailable, Scope: schema.ScopeHost},
		CoreCount:     runtime.NumCPU(),
	}
	if temperature, ok := windowsCPUTemperature(ctx, func(commandCtx context.Context) ([]byte, error) {
		return exec.CommandContext(commandCtx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", "Get-CimInstance -Namespace root/WMI -ClassName MSAcpi_ThermalZoneTemperature | Select-Object -ExpandProperty CurrentTemperature").Output()
	}); ok {
		section.TemperatureCelsius = &temperature
	}
	return section
}

func collectMemory(context.Context) schema.MemorySection {
	return schema.MemorySection{SectionStatus: unsupported("memory collection requires a platform-specific collector")}
}

func collectDisks(context.Context) schema.DisksSection {
	return schema.DisksSection{
		SectionStatus: unsupported("disk collection requires a platform-specific collector"),
		Volumes:       []schema.Volume{},
	}
}

func collectGPU(context.Context) schema.GPUSection {
	return schema.GPUSection{SectionStatus: unsupported("gpu collection requires a vendor-specific collector")}
}

func collectSystem(context.Context, time.Time) schema.SystemSection {
	return schema.SystemSection{SectionStatus: unsupported("system uptime and load require a platform-specific collector")}
}
