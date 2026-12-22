import { describe, expect, it } from "vitest";
import { percent, seconds, weekdays } from "./format";

describe("format", () => {
  it("weekdays", () => {
    expect(weekdays([0, 1, 2, 3, 4, 5, 6])).toBe("매일");
    expect(weekdays([5, 1, 2, 3, 4])).toBe("평일");
    expect(weekdays([6, 0])).toBe("주말");
    expect(weekdays([1, 3])).toBe("월·수");
  });
  it("seconds and percent", () => {
    expect(seconds(1840)).toBe("1.8s");
    expect(seconds(49)).toBe("49ms");
    expect(percent(612, 1000)).toBe(61);
    expect(percent(1, 0)).toBe(0);
  });
});
