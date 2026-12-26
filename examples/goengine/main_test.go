//go:build wazero_goengine && linux && amd64 && cgo

package main

func Example() {
	main()
	// Output:
	// alice requested 70, used 70 of 100
	// alice requested 31, over limit
	// alice requested 30, used 100 of 100
	// bob requested 70, used 70 of 100
	// bob requested 31, over limit
	// bob requested 30, used 100 of 100
}
