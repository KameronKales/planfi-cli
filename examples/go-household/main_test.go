package main

import "context"

func Example() {
	if err := example(context.Background()); err != nil {
		panic(err)
	}
	// Output:
	// Month 12 net worth: $36181.77
	// January closing cash: 125000 cents
	// Review on 2024-01-31: $5000.00 cash (scenario assumption)
}
