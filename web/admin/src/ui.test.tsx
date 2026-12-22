import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { BarChart } from "./ui";

describe("BarChart", () => {
  it("draws one bar per value with an accessible summary and per-bar titles", () => {
    const values = Array.from({ length: 24 }, (_, h) => (h === 7 ? 10 : h === 18 ? 9 : 1));
    render(<BarChart values={values} barLabel={(i) => `${i}시`} label="요약" ticks={[{ at: 0, text: "0시" }]} />);
    expect(screen.getByRole("img", { name: "요약" })).toBeTruthy();
    const bars = screen.getAllByTestId("bar");
    expect(bars).toHaveLength(24);
    expect(bars[7].textContent).toBe("7시: 10건");
    expect(bars[7].getAttribute("class")).toContain("peak"); // 최댓값의 80% 이상은 강조
    expect(bars[18].getAttribute("class")).toContain("peak");
    expect(bars[0].getAttribute("class")).not.toContain("peak");
  });
});
