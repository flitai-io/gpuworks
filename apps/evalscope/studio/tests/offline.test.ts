import { describe, expect, it } from "vitest";
import { info } from "../src/mocks/fixtures";
import { errorText } from "../src/components/ErrorAlert";
import { offlineImage, offlineMissing, prepareOfflineCommand } from "../src/utils/offline";

describe("offline preparation helpers", () => {
  it("names the running image, else the published name of its version and revision", () => {
    expect(offlineImage(info)).toBe("gpuworks/evalscope:1.14.0-r5");
    expect(offlineImage({ ...info, offline: { ...info.offline, image: "registry.example/evalscope:dev" } })).toBe(
      "registry.example/evalscope:dev",
    );
    expect(offlineImage({ ...info, offline: { ...info.offline, image: null }, image_revision: "r6" })).toBe(
      "gpuworks/evalscope:1.14.0-r6",
    );
    expect(offlineImage({ ...info, offline: { ...info.offline, image: null }, image_revision: null })).toBe(
      "gpuworks/evalscope:<tag>",
    );
    expect(offlineImage(undefined)).toBe("gpuworks/evalscope:<tag>");
  });

  it("builds one docker command for all benchmarks, with a placeholder when none is given", () => {
    expect(prepareOfflineCommand("img:1", ["arc", "sciq"])).toBe(
      'docker run --rm -v "$PWD:/out" img:1 evalscope-studio prepare-offline arc sciq -o /out/evalscope-datasets.tar.gz',
    );
    expect(prepareOfflineCommand("img:1", [])).toContain("prepare-offline <benchmark ...> -o");
  });

  it("reads the missing benchmarks of a spec.dataset_offline issue in every shape", () => {
    const server = {
      missing: [
        { benchmark: "gsm8k", dataset_id: "AI-ModelScope/gsm8k", command: "x" },
        { benchmark: "arc", dataset_id: "allenai/ai2_arc", command: "y" },
        { benchmark: "gsm8k", dataset_id: "AI-ModelScope/gsm8k", command: "x" },
      ],
    };
    expect(offlineMissing(server)).toEqual(["gsm8k", "arc"]);
    expect(offlineMissing({ missing: ["arc", " sciq "] })).toEqual(["arc", "sciq"]);
    expect(offlineMissing({ missing: "arc, sciq" })).toEqual(["arc", "sciq"]);
    expect(offlineMissing({ missing: [null, 3, {}] })).toEqual([]);
    expect(offlineMissing(undefined)).toEqual([]);
  });

  it("renders the server's offline error with benchmark names, not [object Object]", () => {
    const text = errorText({
      code: "spec.dataset_offline",
      message: "Dataset(s) not in the local cache",
      params: { missing: [{ benchmark: "gsm8k", dataset_id: "AI-ModelScope/gsm8k", command: "x" }] },
    });
    expect(text).toBe("以下数据集未缓存且当前无法联网：gsm8k");
  });
});
