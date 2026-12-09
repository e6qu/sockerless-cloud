package main

import (
	"bytes"
	"context"
	"fmt"

	"github.com/e6qu/sockerless-cloud/sim/placement"
	"github.com/e6qu/sockerless-cloud/sim/procimage"
)

// webProcModule is one loaded module: the file, and the address the lowest of
// its mappings begins at.
type webProcModule struct {
	Path        string
	BaseAddress uint64
	Size        uint64
}

func webProcessModules(ctx context.Context, instance placement.Handle, proc placement.Process) ([]webProcModule, error) {
	maps, err := instance.ReadProcess(ctx, proc, placement.ProcessMappings)
	if err != nil {
		return nil, err
	}
	mappings, err := procimage.ParseMappings(bytes.NewReader(maps))
	if err != nil {
		return nil, err
	}
	var modules []webProcModule
	for _, m := range procimage.Modules(mappings) {
		modules = append(modules, webProcModule{Path: m.Path, BaseAddress: m.BaseAddress, Size: m.Size})
	}
	return modules, nil
}

func webProcModuleAddress(base uint64) string {
	return fmt.Sprintf("0x%x", base)
}
