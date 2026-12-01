import { render, screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { AppProviders, makeQueryClient } from "../src/App";
import type { SampleItem } from "../src/api/types";
import { SampleDetail } from "../src/pages/results/SampleDetail";

// The review row HumanEval writes, as measured on gpu3 (2026-10-22): the sandbox's verdict sits in
// score.metadata.execution_result, with the traceback in `error` and an empty `output`.
function sample(metadata: Record<string, unknown>): SampleItem {
  return {
    benchmark: "builtin:humaneval",
    subset: "openai_humaneval",
    index: 1,
    sample_id: "1",
    input_messages: [{ role: "user", content: "def separate_paren_groups(s): ..." }],
    output: "```python\ndef separate_paren_groups(s):\n    return []\n```",
    extracted: "def separate_paren_groups(s):\n    return []\n",
    reference: null,
    score: {
      main_name: "acc",
      main_value: 0,
      values: { acc: 0 },
      status: "success",
      explanation: null,
      judge: null,
      metadata,
    },
    source_row: null,
    perf: null,
  };
}

function renderDetail(s: SampleItem) {
  return render(
    <AppProviders client={makeQueryClient()}>
      <SampleDetail s={s} />
    </AppProviders>,
  );
}

describe("sample execution result", () => {
  it("shows a failed run with its traceback", () => {
    renderDetail(
      sample({
        task_id: "HumanEval/1",
        timeout: 4,
        execution_result: {
          status: "error",
          tool_name: "python_executor",
          output: "",
          metadata: {},
          error: 'Traceback (most recent call last):\n  File "/tmp/exec_script.py", line 57\nAssertionError\n',
        },
      }),
    );
    const section = screen.getByRole("region", { name: "代码执行（沙箱）" });
    expect(within(section).getByText("未通过（error）")).toBeInTheDocument();
    expect(within(section).getByText("单题时限 4 秒")).toBeInTheDocument();
    expect(within(section).getByText("错误")).toBeInTheDocument();
    expect(within(section).getByText(/AssertionError/)).toBeInTheDocument();
    expect(within(section).queryByText("标准输出")).not.toBeInTheDocument();
  });

  it("shows a passed run with its output, or says there was none", () => {
    const { unmount } = renderDetail(
      sample({ execution_result: { status: "success", output: "ok 3 tests\n", metadata: {} } }),
    );
    const section = screen.getByRole("region", { name: "代码执行（沙箱）" });
    expect(within(section).getByText("通过")).toBeInTheDocument();
    expect(within(section).getByText("ok 3 tests")).toBeInTheDocument();
    unmount();
    renderDetail(sample({ execution_result: { status: "success", output: "", metadata: {} } }));
    expect(screen.getByText("没有输出")).toBeInTheDocument();
  });

  it("adds nothing for a sample that ran no code", () => {
    renderDetail(sample({ task_id: "gsm8k/1" }));
    expect(screen.queryByRole("region", { name: "代码执行（沙箱）" })).not.toBeInTheDocument();
    renderDetail(sample({ execution_result: "garbled" }));
    expect(screen.queryByRole("region", { name: "代码执行（沙箱）" })).not.toBeInTheDocument();
  });
});
