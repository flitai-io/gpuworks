# ADR 0003: Embed the Benchmark Engine in the Binaries Without External Tools or Containers

This replaces the original EvalScope container approach: the load generator is embedded in the server and agent binaries as a pure Go library (`pkg/bench`). Generating load requires no image pulls, containers, or Python. Lessons from the previous approach: result parsing relied on Python embedded in the container with hardcoded EvalScope field names, so upstream field changes could silently produce all-zero results; image pulls were slow and unavailable in offline environments; execution was all-or-nothing, with neither progress nor partial results. The cost is implementing load generation, metric accumulation, and fixed-length input synthesis ourselves (with two fallback levels: a precise mode using a pure Go tokenizer and a corpus estimation mode). In return, we fully control the result schema, and support staff can SSH into a node and run standalone benchmarks with `gpuworks-agent bench`.

The old container-based jobs pipeline (`store.Job`, the agent jobEngine, and the evalscope plugin) is removed in full. Retrieve it from Git history if container-based tasks are needed.

2026-12-01: the scope is amended by [ADR 0143](0143-apps-as-installed-compose-files.md): this decision binds only performance benchmarking, whose results the platform parses; capability evaluation and other third-party tools run in containers as apps, and the platform does not parse their results.

<!-- translation-source-sha256: b4660ae1eac293b60dfeed40fda96b1fc3570b4bda34bd90bf1fcf0ae1837c68 # ADR 0003: Embed the Benchmark Engine in the Binaries Without External Tools or Containers -->
