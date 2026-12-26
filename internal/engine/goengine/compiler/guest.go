//go:build ignore

// Compiled as the plugin's main package with one declaration per Wasm body.
// Go inlines these helpers and uses math/bits intrinsics where available.
package main

import "math/bits"

func clz32(x uint64) uint64     { return uint64(bits.LeadingZeros32(uint32(x))) }
func ctz32(x uint64) uint64     { return uint64(bits.TrailingZeros32(uint32(x))) }
func popcnt32(x uint64) uint64  { return uint64(bits.OnesCount32(uint32(x))) }
func clz64(x uint64) uint64     { return uint64(bits.LeadingZeros64(x)) }
func ctz64(x uint64) uint64     { return uint64(bits.TrailingZeros64(x)) }
func popcnt64(x uint64) uint64  { return uint64(bits.OnesCount64(x)) }
func rotl32(x, y uint64) uint64 { return uint64(bits.RotateLeft32(uint32(x), int(y))) }
func rotr32(x, y uint64) uint64 { return uint64(bits.RotateLeft32(uint32(x), -int(y))) }
func rotl64(x, y uint64) uint64 { return bits.RotateLeft64(x, int(y)) }
func rotr64(x, y uint64) uint64 { return bits.RotateLeft64(x, -int(y)) }
