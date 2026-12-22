# Pico on four DGX Spark nodes

The linux/arm64 image uses the [Pico spark-max engine and HTTP frontend](https://github.com/bonellisystems/DeepSeek-V4.1-Flash-Pico-4x-DGX-Spark/tree/c870ce46cddd0f98be0d553e07df4ce47fab4815)
from `gpuworks/pico-dgx-ds4:spark-max-c870ce4-r1`. The Dockerfile pins its arm64
manifest and replaces the GPUWorks launcher at `/opt/pico/picolaunch`.
The launcher configures the four ranks and supervises their engine processes.
Rank 0 also owns the HTTP frontend, its listen addresses and its model identity.

Use the same picolaunch source directory as the spark-max-c870ce4-r1 image build.
Its Go module is named `picolaunch`. The recipe verifies its source hashes,
applies the native launcher patch, and runs both the option and integration
tests. Set `PICOLAUNCH_SRC` to this directory. From the GPUWorks root:

```sh
docker buildx build --platform linux/arm64 --build-context "pico-src=$PICOLAUNCH_SRC" --load \
  -t gpuworks/pico-dgx-ds4:spark-max-c870ce4-r2 build/pico-runner
```

The **Custom arguments** field accepts these frontend flags directly
on rank 0, including `--thinking`, `--no-thinking`, `--no-loop-guard`,
`--hold-s 30` and `--effort 3`. Each engine receives `--slots 16` and
`--max-ctx 32768` when requested. The scoped syntax below also works for
other child options.

```text
--stop-timeout 15s --dsfront-option hold-s=30 --engine-option max-ctx=32768
```

`picolaunch` handles the stop timeout, passes `--hold-s 30` to rank 0's
frontend and passes `--max-ctx 32768` to every rank engine. Use one
`--dsfront-option` per setting. A flag without a value, such as
`--dsfront-option thinking`, becomes a single argument. To disable thinking,
use `--dsfront-option no-thinking`. The launcher rejects values on these
switches and requires a nonempty value for scalar settings such as `hold-s`.
Quoted values retain their spaces and embedded equals signs. The installed frontend
determines the supported options. Its scalar options take the first value,
so the launcher resolves repeated frontend keys before starting the child.
For launcher-owned settings use the launcher options, e.g. `--served-name`.
Engine options retain their order, including repeatable settings.

A bare `--` still passes everything after it verbatim to the engine. In a
custom template, use `--engine-option` for template defaults when the
deployment will append launcher or frontend options.

Run the launcher regression tests with:

```sh
go test ./build/pico-runner/childargs -run '^TestPico'
```
