# Try integrating a synthetic household

Start with the README and a published release tag you can access. Record the tag before downloading the release ZIP or fetching the Go module. Use a new temporary directory and an invented household. Use Go or any language that can launch the CLI. The task usually fits in one short session. Work unaided and record any point where you would ask the maintainer for help.

Your household has $25,000 in investments and a separate $5,000 Invest cash assumption. Its Budget records $1,400 of opening cash for January 2024, with no January bills or income. Use zero growth, zero inflation and zero contributions. Pick a future retirement age. You can choose the storage adapter.

1. Install PlanFi, record the version, and run a twelve-month forecast with Invest alone.
2. Connect the scenario to January Budget cash. Capture a forecast your application can reproduce. Explain which cash amount and source it used.
3. Change one assumption affecting opening cash. Show the new result and reproduce the captured result after the change.
4. Identify the units and period represented by the opening and final rows. Record one output you initially misread, or explain what made it clear.

Return the language, OS, released version, install method, elapsed time, synthetic inputs, commands or Go code, and the three outputs. Record whether the machine, download directory and Go caches were fresh. Keep the complete 13 captured rows and their replay to verify equality after the edit. Mention the first place you had to reread instructions and any workaround. Keep credentials and real household records out of your response.

## Reading the trial results

The January selector uses Budget cash at January 31 after scheduled and posted flows. Invest row 0 uses that amount as its opening balance, and row 12 is the balance after twelve projected months. In a release ZIP, extract the whole archive to find the runnable scripts under `examples/`. The versioned protocol, simulation observations and peer results are in the [decision benchmark](../examples/benchmarks/README.md).
