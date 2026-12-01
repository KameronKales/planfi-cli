package main

import "context"

func Example() {
	if err := example(context.Background()); err != nil {
		panic(err)
	}
	// Output:
	// Month 12 net worth: $36187.26
	// January closing cash: $1250.00
	// Review on 2024-01-31: $5000.00 cash (scenario assumption)
	// Captured January Budget cash: $1250.00
	// After editing Budget: $1550.00 live, $1250.00 in the 13 replayed rows
}
