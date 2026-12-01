// Starter code and help examples of the Python scoring function (api.md §10.3).
import type { Locale } from "../../utils/locale";

export type ScorerExampleCode = { key: "keywords" | "numeric" | "jsonFields"; code: string };

const DEFAULT_ZH = `def score(sample, prediction, extracted, reference):
    """自定义评分函数：对每道题调用一次，返回这道题的得分。

    参数：
      sample      源数据整行（dict）。自定义基准才有，内置基准是 {}
      prediction  模型的原始输出（str）
      extracted   答案抽取之后的文本（str）
      reference   参考答案：字符串；选择题是选项字母；有多个答案时是 list

    返回值（三选一）：
      * 0~1 之间的数，如 1.0、0.5
      * bool：True 记 1，False 记 0
      * dict：{"score": 0~1, "reason": "原因", "extra": {"指标名": 数值}}

    抛出异常 = 这道题不计分，并记录原因。
    """
    return 1.0 if str(extracted).strip() == str(reference).strip() else 0.0
`;

const DEFAULT_EN = `def score(sample, prediction, extracted, reference):
    """Custom scoring function, called once per question; returns its score.

    Arguments:
      sample      the full source row (dict); custom benchmarks only, {} for built-in ones
      prediction  the raw model output (str)
      extracted   the answer after extraction (str)
      reference   the reference answer: a string; the option letter for multiple
                  choice; a list when there are several answers

    Return one of:
      * a number between 0 and 1, e.g. 1.0 or 0.5
      * a bool: True counts as 1, False as 0
      * a dict: {"score": 0..1, "reason": "why", "extra": {"metric_name": number}}

    Raising an exception excludes this question and records the reason.
    """
    return 1.0 if str(extracted).strip() == str(reference).strip() else 0.0
`;

export const defaultScorerCode = (lng: Locale) => (lng === "zh" ? DEFAULT_ZH : DEFAULT_EN);

export const defaultScorerExample = {
  sample: { must: "Paris" },
  prediction: "The answer is: Paris",
  extracted: "Paris",
  reference: "Paris",
};

export function scorerExamples(lng: Locale): ScorerExampleCode[] {
  const zh = lng === "zh";
  return [
    {
      key: "keywords",
      code: `def score(sample, prediction, extracted, reference):
    ${zh ? "# 参考答案写成逗号分隔的关键词；回答里出现的关键词占比就是得分" : "# The reference is a comma separated keyword list; the share found in the answer is the score"}
    keywords = [k.strip() for k in str(reference).split(",") if k.strip()]
    if not keywords:
        return 0.0
    hit = [k for k in keywords if k in prediction]
    return {
        "score": len(hit) / len(keywords),
        "reason": f"${zh ? "命中" : "matched"} {len(hit)}/{len(keywords)}",
    }
`,
    },
    {
      key: "numeric",
      code: `def score(sample, prediction, extracted, reference):
    ${zh ? "# 数值题：相对误差不超过 1% 记 1 分" : "# Numeric questions: within 1% relative error scores 1"}
    try:
        got = float(str(extracted).replace(",", ""))
        want = float(str(reference).replace(",", ""))
    except ValueError:
        return {"score": 0.0, "reason": "${zh ? "无法解析为数字" : "not a number"}"}
    ok = abs(got - want) <= 0.01 * abs(want) + 1e-9
    return {"score": 1.0 if ok else 0.0, "reason": f"{got} vs {want}"}
`,
    },
    {
      key: "jsonFields",
      code: `import json


def score(sample, prediction, extracted, reference):
    ${zh ? "# 结构化输出：逐个比对参考 JSON 里的字段，正确字段占比就是得分" : "# Structured output: compare each field of the reference JSON; the share that matches is the score"}
    try:
        got = json.loads(extracted)
        want = json.loads(reference) if isinstance(reference, str) else reference
    except (ValueError, TypeError):
        return {"score": 0.0, "reason": "${zh ? "不是合法 JSON" : "not valid JSON"}"}
    if not isinstance(got, dict) or not isinstance(want, dict) or not want:
        return 0.0
    right = [k for k in want if got.get(k) == want[k]]
    return {
        "score": len(right) / len(want),
        "reason": f"${zh ? "字段正确" : "fields correct"} {len(right)}/{len(want)}",
    }
`,
    },
  ];
}
