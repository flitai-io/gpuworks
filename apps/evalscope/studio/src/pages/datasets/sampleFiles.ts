// Tiny example files users can download to see the expected shape.
export type SampleFile = { filename: string; mime: string; content: string };

export const SAMPLE_FAQ: SampleFile = {
  filename: "faq.jsonl",
  mime: "application/x-ndjson",
  content:
    [
      { qid: "q1", question: "What is the capital of France?", answer: "Paris", topic: "geo" },
      { qid: "q2", question: "What is 2 + 3?", answer: "5", topic: "math" },
      { qid: "q3", question: "Which is the largest planet in the solar system?", answer: "Jupiter", topic: "geo" },
    ]
      .map((r) => JSON.stringify(r))
      .join("\n") + "\n",
};

export const SAMPLE_MCQ: SampleFile = {
  filename: "mcq.csv",
  mime: "text/csv",
  content:
    "question,A,B,C,D,answer\n" +
    '"What is the capital of France?",Berlin,Paris,Rome,Madrid,B\n' +
    '"What is 2 + 3?",4,5,6,7,B\n' +
    '"Which gas do plants absorb?",Oxygen,Nitrogen,Carbon dioxide,Helium,C\n',
};

export const SAMPLES: SampleFile[] = [SAMPLE_FAQ, SAMPLE_MCQ];

/** `data:` URL so a plain `<a download>` works without Blob URLs. */
export const sampleHref = (s: SampleFile) => `data:${s.mime};charset=utf-8,${encodeURIComponent(s.content)}`;
