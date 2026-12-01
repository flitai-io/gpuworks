import { screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { renderRoute } from "./utils";

describe("app shell", () => {
  it("renders navigation and the 404 page", async () => {
    renderRoute("/nope");
    expect(await screen.findByText("页面不存在")).toBeInTheDocument();
    expect(screen.getByRole("menu", { name: "主导航" })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: /切换到经典界面/ })).toHaveAttribute("href", "/dashboard?lang=zh");
  });
});
