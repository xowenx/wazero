//go:build wazero_goengine && linux && amd64 && cgo

package goengine

import (
	"encoding/hex"
	"testing"

	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/internal/testing/require"
	"github.com/tetratelabs/wazero/internal/wasm"
	"github.com/tetratelabs/wazero/internal/wasm/binary"
)

// Reduced from MoonBit core's wasm simd/simd.blackbox_test.wasm, body 626.
// The second type makes a decoder treating FD 81 02 as i16x8.neg followed
// by block type[1] report the same spurious v128/i32 mismatch. The Relaxed
// SIMD instruction is outside Core V2. Both controls use standard SIMD.
func TestGoEngineSIMDValidation(t *testing.T) {
	for _, tc := range []struct {
		name, opcode, validationError string
	}{
		{"i16x8.neg", "fd8101", ""},
		{"i32x4.trunc_sat_f32x4_s", "fdf801", ""},
		{"i32x4.relaxed_trunc_f32x4_s", "fd8102",
			"invalid function[0]: cannot use v128 in block block as param[0] type i32"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// (func (param v128) (result v128) local.get 0 <op> nop)
			raw, err := hex.DecodeString("0061736d01000000010a0260017b017b60017f00030201000a0a0108002000" + tc.opcode + "010b")
			require.NoError(t, err)
			m, err := binary.DecodeModule(raw, api.CoreFeaturesV2, wasm.MemoryLimitPages, false, true, false)
			require.NoError(t, err)
			err = m.Validate(api.CoreFeaturesV2)
			if tc.validationError != "" {
				require.EqualError(t, err, tc.validationError)
				return
			}
			require.NoError(t, err)
			_, err = lowerModule(m, false)
			require.EqualError(t, err, "goengine: type[0] parameter: unsupported value type v128")
		})
	}
}
