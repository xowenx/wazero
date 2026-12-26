//go:build wazero_goengine && linux && amd64 && cgo

// Command goengine runs a trusted MoonBit account limit module with the
// experimental Go compiler backend. See testdata/README.md to rebuild it.
package main

import (
	"context"
	_ "embed"
	"fmt"
	"log"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
)

//go:embed testdata/limit.mvp.wasm
var limits []byte

func main() {
	ctx := context.Background()
	r := wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfigGoCompiler())
	defer r.Close(ctx)

	compiled, err := r.CompileModule(ctx, limits)
	if err != nil {
		log.Panic(err)
	}
	defer compiled.Close(ctx)
	for _, account := range []string{"alice", "bob"} {
		// Instances share code and have separate linear memories.
		m, err := r.InstantiateModule(ctx, compiled, wazero.NewModuleConfig().WithName(account))
		if err != nil {
			log.Panic(err)
		}
		reserve := m.ExportedFunction("reserve")
		for _, qty := range []uint64{70, 31, 30} {
			out, err := reserve.Call(ctx, 2, qty, 100)
			if err != nil {
				log.Panic(err)
			}
			if used := api.DecodeI32(out[0]); used == -1 {
				fmt.Printf("%s requested %d, over limit\n", account, qty)
			} else {
				fmt.Printf("%s requested %d, used %d of 100\n", account, qty, used)
			}
		}
	}
}
