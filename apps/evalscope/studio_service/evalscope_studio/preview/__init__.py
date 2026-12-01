"""Question preview and input-length statistics (api.md §14).

A *preview set* is the question set a StudioTaskSpec would evaluate: the spec is compiled exactly as
for a task, and every benchmark of the compiled TaskConfig becomes a *unit* (one dataset with its
``dataset_args``, ``limit`` and ``seed``). A unit is rendered once in a spawn child by EvalScope itself
(``get_benchmark(name, config).load_dataset()`` -> ``openai_chat_messages``), so what the preview shows
is what an evaluation sends; the rendered questions are cached under ``<library>/.cache/preview`` and
paged from there. Token counts are computed per unit and tokenizer in another child job.

| module | role |
|---|---|
| ``schemas`` | contract models (exported with the other contracts) |
| ``units`` | spec -> set document and unit keys; unit state (ready / needs download / offline) |
| ``cache`` | cache layout, paged reads, token-count files, pruning |
| ``render`` | child side: render units with EvalScope |
| ``tokenizers`` | child side: token counting sources (endpoint ``/tokenize``, local tokenizer, estimate) |
| ``jobs`` | background jobs: spawn child, progress file, cancel |
| ``stats`` | percentiles, histogram, groups |
| ``service`` | what the routes call |
"""
